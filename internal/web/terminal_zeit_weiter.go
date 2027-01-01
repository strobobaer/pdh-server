package web

// Zeit 1 (7a): Nachfrage „Macht jemand weiter?“ am Terminal.
//
// Gehen und Pause Beginn beenden die laufende Zeit der Person (terminal_zeit.go, zeitBook). Lief sie an einem
// Vorgang im Anlagenbaum dieses Terminals, an dem sonst niemand arbeitet, merkt sich das Terminal eine Nachfrage
// (app_settings, Schlüssel zfrage:<Terminal>:<gehende Person> – je Person eine, eine zweite Person am selben
// Terminal verdrängt keine fremde Nachfrage; geht dieselbe Person noch einmal, ersetzt die neue ihre alte):
//
//	POST /terminal/zeit/weiter   jti, antwort=uebernehmen|niemand, sel=<Art>:<Kennung>, who (nur ohne Karte)
//
// Übernehmen: eine andere Person (Karte oder Auswahl in ohne_karte) beginnt sofort die Arbeit am Vorgang – mit
// den Prüfungen von „Arbeit beginnen“ (zeitStartFor, zeitWorkStartClaim). Der Vorgang wird in derselben
// Transaktion bedingt aus der Nachfrage genommen (genau einmal; scheitert das, beginnt keine Arbeit).
// Niemand: der Vorgang geht auf „wartet“, wenn die gehende Person das darf (zeitMayWait) und in diesem Augenblick
// niemand daran arbeitet (eine Anweisung, zeitAskSettle). Ohne Antwort läuft die Nachfrage nach zeitAskTTL ab wie
// „Nein“ (zeitAskExpireDue: Hintergrundlauf StartZeitAskExpiry und beim Abruf der Seite; nie am Spiegel, nie in der
// Wartungssperre). Jede Antwort wirkt genau einmal: bedingtes DELETE bzw. UPDATE auf den gemerkten Wert.
//
// Sperren: zeitBook Person → Zeilen → app_settings; Übernehmen nur die übernehmende Person (zeitWorkStartClaim) →
// Zeilen → app_settings; „Nein“ und Ablauf ohne Personensperre (Einzelanweisungen). Keine Stelle hält zwei
// Personensperren, app_settings ist immer die letzte Sperre.
//
// Stellen der offenen Fragen an den Anwender (Entwurf 13.6, gebaut nach dem Vorschlag):
//   [F1] zeitAskWork      – auch die Arbeit am Terminal (work_sessions) löst die Nachfrage aus.
//   [F2] zeitAskFor/zeitAskWaits – Nachfrage auch bei der Pause, „Nein“ setzt dort kein „wartet“.
//   [F3] zeitLapseWaits   – keine Antwort zählt wie „Nein“.
//   [F5] zeitRunningVorg  – nur Vorgänge im Anlagenbaum; Projekte und andere Anlagen: keine Nachfrage.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
)

// zeitAskTTL: so lange wartet die Nachfrage auf eine Antwort.
const zeitAskTTL = 5 * time.Minute

// zeitAskTickEvery: Takt des Hintergrundlaufs, der abgelaufene Nachfragen wie „keine Antwort“ behandelt.
const zeitAskTickEvery = 30 * time.Second

// [F1] Auch eine laufende Arbeit am Terminal an einem Vorgang löst die Nachfrage aus (nicht nur die Uhr im PDH).
const zeitAskWork = true

// [F2] Nachfrage bei welcher Buchung? Gehen und Pause Beginn.
func zeitAskFor(kind string) bool { return kind == attGehen || kind == attPauseBegin }

// [F2] Setzt „Nein“ (und der Ablauf) den Vorgang auf „wartet“? Nur beim Gehen; bei der Pause bleibt er in Arbeit.
func zeitAskWaits(kind string) bool { return kind == attGehen }

// [F3] Keine Antwort (Ablauf) zählt wie „Nein“.
const zeitLapseWaits = true

// zeitAskItem: ein Vorgang der Nachfrage – nur, was die gehende Person am Terminal ohnehin sah.
type zeitAskItem struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
	Who   string `json:"-"` // nur bei „arbeitet noch jemand“ (zeitRunningVorg, other): wer – für die Meldung
}

// Label: Art in Klartext (Störung, Ticket …).
func (it zeitAskItem) Label() string { return zeitKindOf(it.Type).Label }

// Sel: Auswahlwert "<Art>:<Kennung>".
func (it zeitAskItem) Sel() string { return it.Type + ":" + it.ID }

// zeitAsk: die gemerkte Nachfrage einer gehenden Person an einem Terminal (JSON in app_settings). Via: Herkunft der
// Buchung „Gehen“ bzw. „Pause Beginn“; Term und TermName: das Terminal (für den Verlauf beim Ablauf im Hintergrund).
type zeitAsk struct {
	Jti      string        `json:"jti"`
	From     string        `json:"from"`
	FromName string        `json:"from_name"`
	Kind     string        `json:"kind"`
	Via      string        `json:"via"`
	Term     string        `json:"term"`
	TermName string        `json:"term_name"`
	Until    time.Time     `json:"until"`
	Items    []zeitAskItem `json:"items"`
}

// zeitAskRow: eine gespeicherte Nachfrage samt Schlüssel und Rohwert (für die bedingten Änderungen). OK=false: der
// Wert ist unlesbar – er wird wie abgelaufen ohne Vorgänge entfernt.
type zeitAskRow struct {
	Key, Raw string
	Ask      zeitAsk
	OK       bool
}

// zeitAskView: das Fenster „Macht jemand weiter?“. Taker = angemeldete Kartenperson (nicht die gehende);
// SelfCard = die Karte der gehenden Person ist noch angemeldet; Pick = Auswahl in ohne_karte ohne die gehende
// Person; CardName = Name der angemeldeten Karte (das Skript lädt die Seite bei einem anderen Namen neu).
type zeitAskView struct {
	Jti, FromName, Kind string
	Items               []zeitAskItem // nur die Vorgänge, die die Person an der Karte sehen darf
	Hidden              int           // F12: Vorgänge, die sie nicht sehen darf (neutrale Zeile, ohne Übernehmen)
	Until               int64
	Taker               *terminalPerson
	Pick                []terminalPerson
	SelfCard            bool
	CardName            string
}

// Waits: setzt „Nein“ den Vorgang auf „wartet“?
func (a zeitAskView) Waits() bool { return zeitAskWaits(a.Kind) }

// HiddenText: die neutrale Zeile für Vorgänge, die die Person an der Karte nicht sehen darf.
func (a zeitAskView) HiddenText() string {
	if a.Hidden == 1 {
		return "Ein Vorgang – für diese Karte nicht sichtbar."
	}
	return fmt.Sprintf("%d Vorgänge – für diese Karte nicht sichtbar.", a.Hidden)
}

// What: „Gehen“ bzw. „Pause“.
func (a zeitAskView) What() string { return zeitAskWhat(a.Kind) }

func zeitAskWhat(kind string) string {
	if kind == attPauseBegin {
		return "Pause"
	}
	return "Gehen"
}

// zeitAskWhen: „beim Gehen“ bzw. „bei der Pause“ (Verlauf).
func zeitAskWhen(kind string) string {
	if kind == attPauseBegin {
		return "bei der Pause"
	}
	return "beim Gehen"
}

// zeitAskKey: Schlüssel der Nachfrage einer gehenden Person an einem Terminal in app_settings (80 Zeichen, die
// Spalte fasst 100). Je Person ein Schlüssel (K2): zwei Gehende am selben Terminal verdrängen einander nicht.
func zeitAskKey(termUID, fromUID string) string { return "zfrage:" + termUID + ":" + fromUID }

// zeitAskLike: LIKE-Muster der Nachfragen eines Terminals ("" = aller Terminals). Kennungen sind UUIDs, enthalten
// also weder % noch _.
func zeitAskLike(termUID string) string {
	if termUID == "" {
		return "zfrage:%"
	}
	return "zfrage:" + termUID + ":%"
}

// zeitAskVorgTypes: Arten, die eine Nachfrage auslösen können (Arten mit Status „wartet“ am Terminal).
const zeitAskVorgTypes = `('fault','ticket','task','maintenance')`

// zeitRunningVorg liest – nach Lock und vor dem Beenden – die laufenden Zeiten und (F1) die laufende Arbeit der
// Person an Vorgängen. ask: Vorgänge im Anlagenbaum, an denen sonst niemand arbeitet; other: Vorgänge, an denen
// noch jemand arbeitet (nur für die Meldung). Uhr und Arbeit am selben Vorgang zählen einmal.
func (h *Handler) zeitRunningVorg(ctx context.Context, tx pgx.Tx, c *zeitCtx, uid string) (ask []zeitAskItem, other []zeitAskItem, err error) {
	q := `SELECT ref_type::text, ref_id::text, started_at FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL AND ref_type::text IN ` + zeitAskVorgTypes
	if zeitAskWork {
		q += ` UNION ALL SELECT ref_type, ref_id::text, started_at FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL AND ref_type IN ` + zeitAskVorgTypes
	}
	rows, err := tx.Query(ctx, q+` ORDER BY 3, 1, 2`, uid)
	if err != nil {
		return nil, nil, err
	}
	type ref struct{ typ, id string }
	var refs []ref
	seen := map[ref]bool{}
	for rows.Next() {
		var x ref
		var at time.Time
		if err := rows.Scan(&x.typ, &x.id, &at); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if !seen[x] {
			seen[x] = true
			refs = append(refs, x)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	fresh := time.Now().Add(-attStaleAfter) // vergessene Zeiten anderer zählen nicht als „arbeitet noch“
	for _, x := range refs {
		it, found, err := h.vorgLoadOne(ctx, c.Tree, x.typ, x.id)
		if err != nil {
			return nil, nil, err
		}
		if !found { // [F5] Vorgang außerhalb des Anlagenbaums (oder nicht mehr offen): keine Nachfrage
			continue
		}
		var who string // wer sonst am Vorgang arbeitet (am längsten dabei) – "" = niemand
		err = tx.QueryRow(ctx, `SELECT user_id::text FROM (
				SELECT user_id, started_at FROM time_entries WHERE ref_type::text = $1 AND ref_id = $2::uuid AND user_id <> $3::uuid AND ended_at IS NULL AND started_at > $4
				UNION ALL
				SELECT user_id, started_at FROM work_sessions WHERE ref_type = $1 AND ref_id = $2::uuid AND user_id <> $3::uuid AND ended_at IS NULL AND started_at > $4) b
			ORDER BY started_at, user_id LIMIT 1`,
			x.typ, x.id, uid, fresh).Scan(&who)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, err
		}
		item := zeitAskItem{Type: it.Type, ID: it.ID, Title: it.Title, Path: it.Path}
		if who != "" {
			item.Who = who
			other = append(other, item)
		} else {
			ask = append(ask, item)
		}
	}
	return ask, other, nil
}

// zeitAskStore merkt die Nachfrage in der Transaktion der Buchung (nach der Personensperre, vor dem Commit) und
// liefert eine dadurch ersetzte ältere Nachfrage DERSELBEN Person an diesem Terminal – sie gilt nach dem Commit als
// nicht beantwortet. Den Schlüssel schreibt nur, wer die Sperre der Person hält; die Zeile wird mit FOR UPDATE
// gelesen: eine gleichzeitige Antwort oder ein Ablauf (bedingt auf den alten Wert) greift danach ins Leere.
func (h *Handler) zeitAskStore(ctx context.Context, tx pgx.Tx, c *zeitCtx, p terminalPerson, kind string, items []zeitAskItem, now time.Time) (*zeitAsk, error) {
	key := zeitAskKey(c.Act.TermUID, p.ID)
	var old string
	var replaced *zeitAsk
	err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1 FOR UPDATE`, key).Scan(&old)
	switch {
	case err == nil:
		if a, ok := zeitAskParse(key, old); ok {
			replaced = &a
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	a := zeitAsk{Jti: uuid.NewString(), From: p.ID, FromName: p.Name, Kind: kind, Via: c.via(), Term: c.Act.TermUID, TermName: c.TermName,
		Until: now.Add(zeitAskTTL), Items: items}
	b, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, key, string(b)); err != nil {
		return nil, err
	}
	return replaced, nil
}

// zeitAskParse liest einen gespeicherten Wert; fehlt das Terminal (ältere Einträge), kommt es aus dem Schlüssel.
func zeitAskParse(key, raw string) (zeitAsk, bool) {
	var a zeitAsk
	if json.Unmarshal([]byte(raw), &a) != nil || a.Jti == "" {
		return zeitAsk{}, false
	}
	if a.Term == "" {
		if parts := strings.Split(key, ":"); len(parts) >= 2 && isUUIDString(parts[1]) {
			a.Term = parts[1]
		}
	}
	if a.TermName == "" {
		a.TermName = "Terminal"
	}
	return a, true
}

// zeitAskRows: die gespeicherten Nachfragen eines Terminals ("" = aller), die älteste (früheste Frist) zuerst.
func (h *Handler) zeitAskRows(ctx context.Context, termUID string) ([]zeitAskRow, error) {
	rows, err := h.db.Query(ctx, `SELECT key, value FROM app_settings WHERE key LIKE $1`, zeitAskLike(termUID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []zeitAskRow
	for rows.Next() {
		var r zeitAskRow
		if err := rows.Scan(&r.Key, &r.Raw); err != nil {
			return nil, err
		}
		r.Ask, r.OK = zeitAskParse(r.Key, r.Raw)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Ask.Until.Equal(out[j].Ask.Until) {
			return out[i].Ask.Until.Before(out[j].Ask.Until)
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

// zeitAskExpireDue: abgelaufene Nachfragen eines Terminals ("" = aller Terminals) wirken wie „keine Antwort“ (F3) –
// genau einmal je Nachfrage (bedingtes DELETE auf den gelesenen Wert, auch bei zwei Servern). Nie am Spiegel und nie
// in der Wartungssperre: dort bleibt die Nachfrage liegen und läuft danach ab. Liefert den wichtigsten Meldungscode.
func (h *Handler) zeitAskExpireDue(ctx context.Context, termUID string) string {
	if h.db == nil || h.Mirror().On || h.MaintLocked() {
		return ""
	}
	rows, err := h.zeitAskRows(ctx, termUID)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("nachfragen lesen")
		return ""
	}
	now := time.Now()
	code := ""
	for _, r := range rows {
		if r.OK && now.Before(r.Ask.Until) {
			continue
		}
		tag, err := h.db.Exec(ctx, `DELETE FROM app_settings WHERE key = $1 AND value = $2`, r.Key, r.Raw)
		if err != nil {
			componentLog("terminal").Warn().Err(err).Msg("nachfrage ablaufen lassen")
			continue
		}
		if tag.RowsAffected() == 1 && !r.OK {
			componentLog("terminal").Warn().Str("key", r.Key).Msg("nachfrage nicht lesbar – ohne Antwort gelöscht")
		}
		if tag.RowsAffected() != 1 || !r.OK { // schon beantwortet, ersetzt oder von einem anderen Lauf abgelaufen
			continue
		}
		code = zeitAskCode(code, h.zeitAskLapse(context.WithoutCancel(ctx), r.Ask))
	}
	return code
}

// zeitAskExpire: Ablauf beim Abruf der Zeit-Seite bzw. vor jeder Buchung – dieselbe Funktion wie der
// Hintergrundlauf, beschränkt auf dieses Terminal und nur in der Gerätesitzung.
func (h *Handler) zeitAskExpire(ctx context.Context, c *zeitCtx) string {
	if c == nil || !c.Device {
		return ""
	}
	return h.zeitAskExpireDue(ctx, c.Act.TermUID)
}

// StartZeitAskExpiry: Hintergrundlauf für abgelaufene Nachfragen „Macht jemand weiter?“ (W1) – unabhängig davon,
// ob ein Terminal die Zeit-Seite zeigt. Nur am aktiven Server (main.go), ruht in der Wartungssperre.
func (h *Handler) StartZeitAskExpiry(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		t := time.NewTicker(zeitAskTickEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h.maintSkip("zeit-nachfrage") {
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), zeitAskTickEvery)
				h.zeitAskExpireDue(runCtx, "")
				cancel()
			}
		}
	}()
}

// zeitAskLapse: Verlauf und Status einer Nachfrage ohne Antwort (abgelaufen oder durch eine neue derselben Person
// ersetzt). Der Schlüssel ist schon gelöscht bzw. ersetzt. Liefert den Meldungscode.
func (h *Handler) zeitAskLapse(ctx context.Context, a zeitAsk) string {
	if len(a.Items) == 0 {
		return ""
	}
	from := h.zeitAskFrom(ctx, a.From)
	head := fmt.Sprintf("Niemand hat übernommen (%s %s)", a.FromName, zeitAskWhen(a.Kind))
	code := ""
	for _, it := range a.Items {
		res := h.zeitAskSettle(ctx, a, it, from, zeitLapseWaits && zeitAskWaits(a.Kind), head, " – "+a.TermName, a.Term, a.Via, a.TermName)
		code = zeitAskCode(code, zeitSettleCode(res, a.Kind, "weiter_abgelaufen"))
	}
	return code
}

// zeitSettle: Ergebnis für einen Vorgang ohne Übernahme.
type zeitSettle int

const (
	zeitSettleSilent zeitSettle = iota // Vorgang nicht mehr offen (erledigt, archiviert, gelöscht): nichts geschrieben (K4)
	zeitSettleWaits                    // auf „wartet“ gesetzt
	zeitSettleBusy                     // Status bleibt: am Vorgang arbeitet inzwischen jemand (W2)
	zeitSettleKeeps                    // Status bleibt: kein Recht, Pause oder der Vorgang stand nicht mehr in Arbeit
)

// zeitSettleCode: Meldungscode zu einem Ergebnis; waitCode ist der Code für „auf wartet gesetzt“.
func zeitSettleCode(res zeitSettle, kind, waitCode string) string {
	switch res {
	case zeitSettleWaits:
		return waitCode
	case zeitSettleBusy:
		return "weiter_arbeitet"
	case zeitSettleKeeps:
		if zeitAskWaits(kind) {
			return "weiter_bleibt"
		}
		return "weiter_pause"
	}
	return ""
}

// zeitAskBusySQL: arbeitet in diesem Augenblick jemand am Vorgang t ($2 Art, $3 Grenze für vergessene Zeiten)?
const zeitAskBusySQL = `(EXISTS (SELECT 1 FROM time_entries te WHERE te.ref_type::text = $2 AND te.ref_id = t.id AND te.ended_at IS NULL AND te.started_at > $3)
	OR EXISTS (SELECT 1 FROM work_sessions ws WHERE ws.ref_type = $2 AND ws.ref_id = t.id AND ws.ended_at IS NULL AND ws.started_at > $3))`

// zeitAskSettle: ein Vorgang einer Nachfrage, den niemand übernommen hat („Nein“ oder Ablauf). Ist er nicht mehr
// offen, geschieht nichts (K4). Sonst setzt – wenn wait und die gehende Person es darf – EINE bedingte Anweisung
// „wartet“: nur aus „In Arbeit“ und nur, wenn in diesem Augenblick niemand daran arbeitet (W2). Andernfalls bleibt
// der Status, der Verlauf nennt den Grund. by/via/place: wer, wie und wo (für den Verlauf).
func (h *Handler) zeitAskSettle(ctx context.Context, a zeitAsk, it zeitAskItem, from *users.User, wait bool, head, tail, by, via, place string) zeitSettle {
	k, ok := vorgKindOf(it.Type)
	if !ok {
		return zeitSettleSilent
	}
	fresh := time.Now().Add(-attStaleAfter) // vergessene Zeiten zählen nicht als „arbeitet“
	state := func() (open, busy bool, err error) {
		err = h.db.QueryRow(ctx, `SELECT t.status::text IN (`+k.Active+`) AND t.archived_at IS NULL, `+zeitAskBusySQL+`
			FROM `+k.Table+` t WHERE t.id = $1::uuid`, it.ID, it.Type, fresh).Scan(&open, &busy)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, nil
		}
		return open, busy, err
	}
	open, busy, err := state()
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("vorgang der nachfrage lesen")
		return zeitSettleSilent
	}
	if !open {
		return zeitSettleSilent
	}
	people := []string{a.From}
	if wait && !busy && h.zeitMayWait(ctx, from, it) {
		until := waitDefault(time.Now()) // niemand wählt hier ein Datum: Wiedervorlage in einer Woche
		tag, err := h.db.Exec(ctx, `UPDATE `+k.Table+` t SET status = 'pending', wait_until = $4::date, updated_at = NOW()
			WHERE t.id = $1::uuid AND t.status::text = 'in_progress' AND t.archived_at IS NULL AND NOT `+zeitAskBusySQL, it.ID, it.Type, fresh, until)
		if err != nil {
			componentLog("terminal").Warn().Err(err).Msg("vorgang warten (nachfrage)")
		}
		if err == nil && tag.RowsAffected() == 1 {
			if ref := waitRef(it.Type); ref != "" {
				if day, moved := duedate.ApplyDefault(ctx, h.db, ref, it.ID); moved {
					until = day
				}
			}
			h.vorgHistory(ctx, historyRef(it.Type), it.ID, "status", "status", "in_progress", "pending", head+" – auf „wartet“ gesetzt, Wiedervorlage "+until.Format("02.01.2006")+tail, by, via, place, people)
			return zeitSettleWaits
		}
		if _, busy, err = state(); err != nil { // nicht gesetzt: hat inzwischen jemand begonnen?
			busy = false
		}
	}
	if busy {
		h.vorgHistory(ctx, historyRef(it.Type), it.ID, "time", "Weiterarbeit", "", "niemand",
			head+" – Status nicht geändert, am Vorgang arbeitet inzwischen jemand"+tail, by, via, place, people)
		return zeitSettleBusy
	}
	h.vorgHistory(ctx, historyRef(it.Type), it.ID, "time", "Weiterarbeit", "", "niemand", head+" – Status nicht geändert"+tail, by, via, place, people)
	return zeitSettleKeeps
}

// zeitAskRank: Gewicht der Antwortcodes – die Seite zeigt den wichtigsten.
var zeitAskRank = map[string]int{"weiter_wartet": 1, "weiter_abgelaufen": 1, "weiter_pause": 2, "weiter_arbeitet": 3, "weiter_bleibt": 4}

func zeitAskCode(cur, next string) string {
	if next == "" {
		return cur
	}
	if cur == "" || zeitAskRank[next] > zeitAskRank[cur] {
		return next
	}
	return cur
}

// zeitAskFrom: die gehende Person (nil, wenn es sie nicht mehr gibt – dann nie „wartet“).
func (h *Handler) zeitAskFrom(ctx context.Context, id string) *users.User {
	if !isUUIDString(id) {
		return nil
	}
	tfaLimit(ctx, id) // am Terminal (twofa.go)
	u, err := h.userByID(ctx, id)
	if err != nil {
		return nil
	}
	return u
}

// zeitMayWait: darf die GEHENDE Person den Vorgang heute auf „wartet“ setzen (Entwurf 13.5, Festlegung 3)? Nie mit
// den Rechten der gerade angemeldeten Karte oder des Terminals. Eine Regel genügt:
//   - wie am Board: Recht work.board_move und Bearbeiten-Recht der Art, beide in der Abteilung des Vorgangs;
//   - zugewiesen, verantwortlich, in der zugewiesenen Gruppe oder (Aufgabe) Mitwirkende (workMoveMine);
//   - am Terminal am Vorgang eingetragen (terminal_vorgang_people).
func (h *Handler) zeitMayWait(ctx context.Context, from *users.User, it zeitAskItem) bool {
	k, ok := vorgKindOf(it.Type)
	if !ok || from == nil || h.db == nil || h.recordLocked(ctx, from.ID, string(from.Role), it.Type, it.ID) {
		return false
	}
	if h.cardPersonCan(ctx, from, permWorkBoardMove, it.Type, it.ID) && h.cardPersonCan(ctx, from, k.EditPerm, it.Type, it.ID) {
		return true
	}
	if wk, ok := workKinds[it.Type]; ok && h.workMoveMine(ctx, wk, it.ID, from.ID) {
		return true
	}
	var on bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM terminal_vorgang_people WHERE ref_type = $1 AND ref_id = $2::uuid AND user_id = $3::uuid)`,
		it.Type, it.ID, from.ID).Scan(&on)
	return err == nil && on
}

// zeitAskOpen: die gültigen Nachfragen dieses Terminals (lesbar, mit Vorgängen, nicht abgelaufen), älteste zuerst.
func (h *Handler) zeitAskOpen(ctx context.Context, termUID string) ([]zeitAskRow, error) {
	rows, err := h.zeitAskRows(ctx, termUID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := rows[:0]
	for _, r := range rows {
		if r.OK && len(r.Ask.Items) > 0 && now.Before(r.Ask.Until) {
			out = append(out, r)
		}
	}
	return out, nil
}

// zeitAskFill: das Fenster „Macht jemand weiter?“ – nur in der Gerätesitzung; bei mehreren offenen Nachfragen
// (zwei Personen gingen nacheinander) zuerst die älteste, nach deren Antwort die nächste.
//
// F12: Name der gehenden Person, Titel und Pfad nur, wenn die Person an der Karte den Vorgang sehen darf (ohne Karte im
// Modus „ohne Karte“: die Rolle des Terminals, wie die Vorgangsliste); sonst eine neutrale Zeile ohne Übernehmen. Die
// gehende Person selbst sieht alles.
func (h *Handler) zeitAskFill(r *http.Request, c *zeitCtx, v *terminalZeitPage, people []terminalPerson) error {
	if !c.Device {
		return nil
	}
	open, err := h.zeitAskOpen(r.Context(), c.Act.TermUID)
	if err != nil || len(open) == 0 {
		return err
	}
	a := open[0].Ask
	av := &zeitAskView{Jti: a.Jti, Kind: a.Kind, Until: a.Until.Unix()}
	self := c.Act.Card != nil && c.Act.Card.ID == a.From
	uid, role := "", ""
	if c.Act.Card != nil {
		uid, role = c.Act.Card.ID, string(c.Act.Card.Role)
	}
	for _, it := range a.Items {
		// Vorgänge an Anlagen im Bau zeigt auch die eigene Nachfrage nur Mitgliedern
		if !h.recordLocked(r.Context(), uid, role, it.Type, it.ID) && (self || h.zeitAskMaySee(r, c, it)) {
			av.Items = append(av.Items, it)
		} else {
			av.Hidden++
		}
	}
	if len(av.Items) > 0 {
		av.FromName = a.FromName
	}
	if c.Act.Card != nil {
		av.CardName = strings.TrimSpace(c.Act.Card.FirstName + " " + c.Act.Card.LastName)
		if c.Act.Card.ID == a.From {
			av.SelfCard = true
		} else {
			av.Taker = &terminalPerson{ID: c.Act.Card.ID, Name: av.CardName}
		}
	} else if c.Act.Modus == vorgModusOhneKarte {
		for _, p := range people {
			if p.ID != a.From {
				av.Pick = append(av.Pick, p)
			}
		}
	}
	v.Ask = av
	return nil
}

// zeitAskMaySee: darf die Person an der Karte (ohne Karte im Modus „ohne Karte“: die Rolle des Terminals) den Vorgang
// sehen? Wie beim Übernehmen: Vorgang offen im Anlagenbaum des Terminals (vorgLoadOne), Recht über vorgCan – das
// Ansichtsrecht der Art oder das Bearbeiten-Recht, das das Übernehmen verlangt (wer übernehmen darf, sieht den
// Vorgang auch). Jeder Fehler heißt nein (verschließend).
func (h *Handler) zeitAskMaySee(r *http.Request, c *zeitCtx, item zeitAskItem) bool {
	k, ok := vorgKindOf(item.Type)
	if !ok || h.db == nil {
		return false
	}
	it, found, err := h.vorgLoadOne(r.Context(), c.Tree, item.Type, item.ID)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("nachfrage: vorgang lesen")
		return false
	}
	return found && (h.vorgCan(r, c.Act, k.ViewPerm, it) || h.vorgCanAny(r, c.Act, vorgWorkPerms(k), it))
}

// actorID: wer handelt – die Kartenperson, sonst der Terminal-Benutzer (wie vorgCtx.actorID).
func (c *zeitCtx) actorID() string {
	if c.Act.Card != nil {
		return c.Act.Card.ID
	}
	return c.Act.TermUID
}

// zeitAskStale: Satz bei falscher, abgelaufener oder schon beantworteter Nachfrage bzw. fremder Auswahl.
const zeitAskStale = "Die Nachfrage ist abgelaufen oder schon beantwortet."

// TerminalZeitWeiter: POST /terminal/zeit/weiter (jti, antwort, sel, who).
func (h *Handler) TerminalZeitWeiter(w http.ResponseWriter, r *http.Request) {
	c, ok := h.zeitGate(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	h.zeitAskExpire(ctx, c)
	antwort := r.FormValue("antwort")
	if antwort != "uebernehmen" && antwort != "niemand" {
		http.Error(w, "Unbekannte Antwort (erlaubt: uebernehmen, niemand)", http.StatusBadRequest)
		return
	}
	open, err := h.zeitAskOpen(ctx, c.Act.TermUID)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("nachfrage lesen")
		http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
		return
	}
	jti := r.FormValue("jti")
	var row *zeitAskRow
	for i := range open {
		if jti != "" && open[i].Ask.Jti == jti {
			row = &open[i]
		}
	}
	if row == nil {
		h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, zeitAskStale})
		return
	}
	a := row.Ask
	if antwort == "niemand" {
		// K1: „Nein“ geht auch ohne Karte – es zieht nur den Ablauf vor, den es ohne Antwort ohnehin gibt; es zählen
		// allein die Rechte der gehenden Person.
		tag, err := h.db.Exec(ctx, `DELETE FROM app_settings WHERE key = $1 AND value = $2`, row.Key, row.Raw)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("nachfrage beantworten")
			http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
			return
		}
		if tag.RowsAffected() != 1 {
			h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, zeitAskStale})
			return
		}
		zeitBack(w, r, h.zeitAskNo(context.WithoutCancel(ctx), c, a), "")
		return
	}
	// Übernehmen: nur ein gemerkter Vorgang, nur eine andere Person, nur mit deren Rechten am Vorgang
	typ, id, _ := strings.Cut(r.FormValue("sel"), ":")
	var item *zeitAskItem
	for i := range a.Items {
		if a.Items[i].Type == typ && a.Items[i].ID == id {
			item = &a.Items[i]
		}
	}
	if item == nil {
		h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, zeitAskStale})
		return
	}
	var taker terminalPerson
	switch {
	case c.Act.Card != nil:
		taker = terminalPerson{ID: c.Act.Card.ID, Name: strings.TrimSpace(c.Act.Card.FirstName + " " + c.Act.Card.LastName)}
	case c.Act.Modus == vorgModusOhneKarte && strings.TrimSpace(r.FormValue("who")) != "":
		people, e := h.zeitWho(ctx, c, []string{r.FormValue("who")})
		if e != nil {
			h.zeitFail(w, r, c, e)
			return
		}
		taker = people[0]
	default:
		h.zeitFail(w, r, c, &zeitErr{http.StatusUnprocessableEntity, "Bitte eine Person wählen oder die Karte vorhalten."})
		return
	}
	if taker.ID == a.From {
		h.zeitFail(w, r, c, &zeitErr{http.StatusUnprocessableEntity,
			"Du hast eben " + zeitAskWhat(a.Kind) + " gebucht – bitte die Karte der Person vorhalten, die weitermacht."})
		return
	}
	st, e := h.zeitStartFor(r, c, item.Type, item.ID)
	if e != nil {
		h.zeitFail(w, r, c, e)
		return
	}
	// W3: Start und Austragen in EINER Transaktion (Sperre nur der übernehmenden Person, dann ihre Zeilen, zuletzt die
	// Zeile der Nachfrage – wie in zeitBook). Wer zuerst austrägt, gewinnt; alle anderen bekommen 409 ohne Start.
	claim := func(ctx context.Context, tx pgx.Tx) *zeitErr {
		n, err := zeitAskTakeTx(ctx, tx, *row, *item)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("nachfrage austragen")
			return &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
		}
		if n != 1 {
			return &zeitErr{http.StatusConflict, zeitAskStale}
		}
		return nil
	}
	got, e := h.zeitWorkStartClaim(ctx, c, taker, *st, time.Now(), claim)
	if e != nil {
		h.zeitFail(w, r, c, e) // nichts begonnen; die Nachfrage ist unverändert (oder schon anders beantwortet)
		return
	}
	h.zeitTakerAssigned(r.WithContext(context.WithoutCancel(ctx)), c, item.Type, item.ID, taker.ID, c.actorID())
	h.vorgHistory(context.WithoutCancel(ctx), historyRef(item.Type), item.ID, "time", "Arbeit", a.FromName, taker.Name,
		fmt.Sprintf("Übernommen von %s (von %s %s) – %s (%s)", taker.Name, a.FromName, zeitAskWhen(a.Kind), c.TermName, vorgViaLabel[c.via()]),
		c.actorID(), c.via(), c.TermName, []string{a.From, taker.ID})
	// F6: „<Name> hat übernommen – die Arbeit läuft.“; G5: endete dabei eigene Zeit oder Arbeit der übernehmenden
	// Person, kommt dieser Hinweis dazu (n2). Den Namen löst die Seite über die Arbeit am übernommenen Vorgang auf.
	also := ""
	if got != "start" {
		also = got
	}
	zeitBackRef(w, r, "weiter_ok", taker.ID, item.Sel(), also)
}

// zeitTakerAssigned: Wer am Terminal weitermacht, wird zusätzlich zuständig und findet den Vorgang danach in den eigenen
// Listen; alle bisherigen bleiben. Nach dem Commit der Übernahme: Die Arbeit läuft auch, wenn das nicht geht (Höchstzahl
// erreicht, Anlage im Bau ohne Aufnahme, Vorgang inzwischen abgeschlossen oder Recht entzogen). Rüstzeiten bleiben außen vor – Beteiligte ändern dort keine Zuständigen.
func (h *Handler) zeitTakerAssigned(r *http.Request, c *zeitCtx, typ, id, taker, actor string) {
	k, ok := completionKinds[typ]
	if !ok || !assignees.Supported(historyRef(typ)) {
		return
	}
	may := func(ctx context.Context) error { // dieselbe Prüfung wie beim Start
		if _, e := h.zeitStartFor(r.WithContext(ctx), c, typ, id); e != nil {
			return errors.New(e.Msg)
		}
		return nil
	}
	if err := h.joinRecord(r.Context(), historyRef(typ), k.Table, id, taker, actor, true, may); err != nil {
		componentLog("terminal").Warn().Err(err).Str("art", typ).Str("vorgang", id).Msg("übernehmende person zuständig machen")
	}
}

// zeitAskNo: Antwort „Nein“ (der Schlüssel ist schon gelöscht) für alle Vorgänge der Nachfrage. Gehen: „wartet“,
// wenn die gehende Person das darf und niemand daran arbeitet; sonst bleibt der Status. Pause (F2): Status bleibt.
// Liefert den Code.
func (h *Handler) zeitAskNo(ctx context.Context, c *zeitCtx, a zeitAsk) string {
	from := h.zeitAskFrom(ctx, a.From)
	head := "Beim Gehen am Terminal: niemand macht weiter"
	if !zeitAskWaits(a.Kind) {
		head = "Bei der Pause am Terminal: niemand macht weiter"
	}
	tail := ": " + a.FromName + " – " + c.TermName
	code := ""
	for _, it := range a.Items {
		res := h.zeitAskSettle(ctx, a, it, from, zeitAskWaits(a.Kind), head, tail, c.actorID(), c.via(), c.TermName)
		code = zeitAskCode(code, zeitSettleCode(res, a.Kind, "weiter_wartet"))
	}
	if code == "" {
		code = "weiter_bleibt"
	}
	return code
}

// zeitAskTakeTx nimmt einen übernommenen Vorgang aus der Nachfrage – in der Transaktion der Übernahme, bedingt auf
// den gelesenen Wert; war es der letzte, verschwindet sie. Liefert die Zahl der geänderten Zeilen (0: inzwischen
// beantwortet, abgelaufen, ersetzt oder von jemand anderem übernommen).
// F13: Die Frist zählt nach den Sperren noch einmal – lief sie ab, während die Übernahme wartete, gilt sie als
// abgelaufen (0); den Ablauf erledigt dann zeitAskExpire.
func zeitAskTakeTx(ctx context.Context, tx pgx.Tx, row zeitAskRow, taken zeitAskItem) (int64, error) {
	a := row.Ask
	if !time.Now().Before(a.Until) {
		return 0, nil
	}
	var rest []zeitAskItem
	for _, it := range a.Items {
		if it != taken {
			rest = append(rest, it)
		}
	}
	if len(rest) == 0 {
		tag, err := tx.Exec(ctx, `DELETE FROM app_settings WHERE key = $1 AND value = $2`, row.Key, row.Raw)
		return tag.RowsAffected(), err
	}
	a.Items = rest
	b, err := json.Marshal(a)
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `UPDATE app_settings SET value = $3, updated_at = NOW() WHERE key = $1 AND value = $2`, row.Key, row.Raw, string(b))
	return tag.RowsAffected(), err
}

// zeitTimesHistory: Verlauf am Vorgang zu jeder Zeit der Zeiterfassung, die Gehen bzw. Pause beendet hat – mit der
// gebuchten Strecke (timeBookedSuffix), ohne Buchung ausdrücklich „ohne Zeitbuchung“. Nach dem Commit, ohne Sperre.
// Projekte und Vorgänge außerhalb des Anlagenbaums bekommen ihn auch (F5: „beim Gehen am Terminal beendet“).
func (h *Handler) zeitTimesHistory(ctx context.Context, c *zeitCtx, p terminalPerson, kind string, times []timecheck.Stopped) {
	if len(times) == 0 || h.db == nil {
		return
	}
	ids := make([]string, 0, len(times))
	for _, t := range times {
		ids = append(ids, t.ID)
	}
	refs := map[string][2]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, ref_type::text, COALESCE(ref_id::text, '') FROM time_entries WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("beendete zeiten lesen")
		return
	}
	for rows.Next() {
		var id, rt, ri string
		if rows.Scan(&id, &rt, &ri) == nil {
			refs[id] = [2]string{rt, ri}
		}
	}
	rows.Close()
	when := zeitAskWhen(kind)
	for _, t := range times {
		ref, ok := refs[t.ID]
		if !ok || ref[1] == "" {
			continue
		}
		if _, known := vorgKindOf(ref[0]); !known && ref[0] != "project" {
			continue
		}
		var msg, val string
		if t.Skipped {
			msg = fmt.Sprintf("Zeit %s am Terminal beendet, ohne Zeitbuchung – die Zeit war schon anders gebucht: %s – %s", when, p.Name, c.TermName)
			val = "ohne Buchung"
		} else {
			end := t.EndedAt
			msg = fmt.Sprintf("Zeit %s am Terminal beendet: %s, %d min – %s", when, p.Name, t.Minutes, c.TermName) +
				timeBookedSuffix(timecheck.Result{StartedAt: t.StartedAt, EndedAt: &end, Minutes: t.Minutes, Shortened: t.Shortened})
			val = fmt.Sprintf("%d min", t.Minutes)
		}
		if t.Stale {
			msg += " – vergessen, nur bis zur Regelarbeitszeit gebucht, Ende bitte im PDH nachtragen"
		}
		h.vorgHistory(ctx, historyRef(ref[0]), ref[1], "time", "Arbeitszeit", "", val, msg, c.Act.TermUID, c.via(), c.TermName, []string{p.ID})
	}
}
