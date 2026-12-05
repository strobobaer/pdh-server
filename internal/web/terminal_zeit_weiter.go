package web

// Zeit 1 (7a): Nachfrage „Macht jemand weiter?“ am Terminal.
//
// Gehen und Pause Beginn beenden die laufende Zeit der Person (terminal_zeit.go, zeitBook). Lief sie an einem
// Vorgang im Anlagenbaum dieses Terminals, an dem sonst niemand arbeitet, merkt sich das Terminal eine Nachfrage
// (app_settings, Schlüssel zfrage:<Terminal>, höchstens eine je Terminal, eine neue ersetzt die alte):
//
//	POST /terminal/zeit/weiter   jti, antwort=uebernehmen|niemand, sel=<Art>:<Kennung>, who (nur ohne Karte)
//
// Übernehmen: eine andere Person (Karte oder Auswahl in ohne_karte) beginnt sofort die Arbeit am Vorgang – mit
// den Prüfungen von „Arbeit beginnen“ (zeitStartFor, zeitWorkStart). Niemand: der Vorgang geht auf „wartet“, wenn
// die gehende Person das darf (zeitMayWait). Ohne Antwort läuft die Nachfrage nach zeitAskTTL ab wie „Nein“
// (zeitAskExpire, beim Abruf der Seite und vor jeder Buchung). Jede Antwort wirkt genau einmal: bedingtes DELETE
// bzw. UPDATE auf den gemerkten Wert. Status und Verlauf werden ohne Personensperre geschrieben; nur die
// Übernahme sperrt – über zeitWorkStart – die übernehmende Person.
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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
)

// zeitAskTTL: so lange wartet die Nachfrage auf eine Antwort.
const zeitAskTTL = 5 * time.Minute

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
}

// Label: Art in Klartext (Störung, Ticket …).
func (it zeitAskItem) Label() string { return zeitKindOf(it.Type).Label }

// Sel: Auswahlwert "<Art>:<Kennung>".
func (it zeitAskItem) Sel() string { return it.Type + ":" + it.ID }

// zeitAsk: die gemerkte Nachfrage eines Terminals (JSON in app_settings). Via: Herkunft der Buchung „Gehen“ bzw.
// „Pause Beginn“ (für den Verlauf beim Ablauf).
type zeitAsk struct {
	Jti      string        `json:"jti"`
	From     string        `json:"from"`
	FromName string        `json:"from_name"`
	Kind     string        `json:"kind"`
	Via      string        `json:"via"`
	Until    time.Time     `json:"until"`
	Items    []zeitAskItem `json:"items"`
}

// zeitAskView: das Fenster „Macht jemand weiter?“. Taker = angemeldete Kartenperson (nicht die gehende);
// SelfCard = die Karte der gehenden Person ist noch angemeldet; Pick = Auswahl in ohne_karte ohne die gehende
// Person; CardName = Name der angemeldeten Karte (das Skript lädt die Seite bei einem anderen Namen neu).
type zeitAskView struct {
	Jti, FromName, Kind string
	Items               []zeitAskItem
	Until               int64
	Taker               *terminalPerson
	Pick                []terminalPerson
	SelfCard            bool
	CardName            string
}

// Waits: setzt „Nein“ den Vorgang auf „wartet“?
func (a zeitAskView) Waits() bool { return zeitAskWaits(a.Kind) }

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

// zeitAskKey: Schlüssel der Nachfrage eines Terminals in app_settings (höchstens 43 Zeichen).
func zeitAskKey(termUID string) string { return "zfrage:" + termUID }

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
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM time_entries WHERE ref_type::text = $1 AND ref_id = $2::uuid AND user_id <> $3::uuid AND ended_at IS NULL AND started_at > $4)
			OR EXISTS (SELECT 1 FROM work_sessions WHERE ref_type = $1 AND ref_id = $2::uuid AND user_id <> $3::uuid AND ended_at IS NULL AND started_at > $4)`,
			x.typ, x.id, uid, fresh).Scan(&busy); err != nil {
			return nil, nil, err
		}
		item := zeitAskItem{Type: it.Type, ID: it.ID, Title: it.Title, Path: it.Path}
		if busy {
			other = append(other, item)
		} else {
			ask = append(ask, item)
		}
	}
	return ask, other, nil
}

// zeitAskStore merkt die Nachfrage in der Transaktion der Buchung (nach der Personensperre, vor dem Commit) und
// liefert eine dadurch ersetzte ältere Nachfrage dieses Terminals – sie gilt nach dem Commit als nicht beantwortet.
// Die Zeile wird mit FOR UPDATE gelesen: ein gleichzeitiger Ablauf oder eine Antwort (bedingt auf den alten Wert)
// greift danach ins Leere.
func (h *Handler) zeitAskStore(ctx context.Context, tx pgx.Tx, c *zeitCtx, p terminalPerson, kind string, items []zeitAskItem, now time.Time) (*zeitAsk, error) {
	key := zeitAskKey(c.Act.TermUID)
	var old string
	var replaced *zeitAsk
	err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1 FOR UPDATE`, key).Scan(&old)
	switch {
	case err == nil:
		var a zeitAsk
		if json.Unmarshal([]byte(old), &a) == nil {
			replaced = &a
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	a := zeitAsk{Jti: uuid.NewString(), From: p.ID, FromName: p.Name, Kind: kind, Via: c.via(), Until: now.Add(zeitAskTTL), Items: items}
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

// zeitAskLoad: die gemerkte Nachfrage (raw = gespeicherter Wert für die bedingten Änderungen).
func (h *Handler) zeitAskLoad(ctx context.Context, termUID string) (a zeitAsk, raw string, found bool, err error) {
	err = h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, zeitAskKey(termUID)).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, "", false, nil
	}
	if err != nil {
		return a, "", false, err
	}
	if json.Unmarshal([]byte(raw), &a) != nil || a.Jti == "" {
		// unlesbar: wie abgelaufen behandeln (ohne Vorgänge), damit die Zeile verschwindet
		return zeitAsk{}, raw, true, nil
	}
	return a, raw, true, nil
}

// zeitAskExpire: eine abgelaufene Nachfrage dieses Terminals wirkt wie „keine Antwort“ (F3) – genau einmal
// (bedingtes DELETE auf den gelesenen Wert, auch bei zwei Servern). Nur in der Gerätesitzung, nie am Spiegel.
// Liefert den Meldungscode ("" ohne Ablauf).
func (h *Handler) zeitAskExpire(ctx context.Context, c *zeitCtx) string {
	if c == nil || !c.Device || h.db == nil || h.Mirror().On {
		return ""
	}
	a, raw, found, err := h.zeitAskLoad(ctx, c.Act.TermUID)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("nachfrage lesen")
		return ""
	}
	if !found || time.Now().Before(a.Until) {
		return ""
	}
	tag, err := h.db.Exec(ctx, `DELETE FROM app_settings WHERE key = $1 AND value = $2`, zeitAskKey(c.Act.TermUID), raw)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("nachfrage ablaufen lassen")
		return ""
	}
	if tag.RowsAffected() != 1 { // schon beantwortet, ersetzt oder von einem anderen Abruf abgelaufen
		return ""
	}
	return h.zeitAskLapse(context.WithoutCancel(ctx), c, a)
}

// zeitAskLapse: Verlauf und Status einer Nachfrage ohne Antwort (abgelaufen oder durch eine neue ersetzt).
// Der Schlüssel ist schon gelöscht bzw. ersetzt. Liefert den Meldungscode.
func (h *Handler) zeitAskLapse(ctx context.Context, c *zeitCtx, a zeitAsk) string {
	if len(a.Items) == 0 {
		return ""
	}
	from := h.zeitAskFrom(ctx, a.From)
	code := ""
	for _, it := range a.Items {
		k, ok := vorgKindOf(it.Type)
		if !ok {
			continue
		}
		head := fmt.Sprintf("Niemand hat übernommen (%s %s)", a.FromName, zeitAskWhen(a.Kind))
		if zeitLapseWaits && zeitAskWaits(a.Kind) && h.zeitMayWait(ctx, nil, c, from, vorgItem{Type: it.Type, ID: it.ID}) {
			changed, err := h.vorgSetWaiting(ctx, k, it.ID, head+" – auf „wartet“ gesetzt – "+c.TermName, c.Act.TermUID, a.Via, c.TermName, []string{a.From})
			if err != nil {
				componentLog("terminal").Warn().Err(err).Msg("vorgang warten (nachfrage abgelaufen)")
			}
			if changed {
				code = zeitAskCode(code, "weiter_abgelaufen")
				continue
			}
		}
		h.vorgHistory(ctx, historyRef(it.Type), it.ID, "time", "Weiterarbeit", "", "niemand", head+" – Status nicht geändert – "+c.TermName,
			c.Act.TermUID, a.Via, c.TermName, []string{a.From})
		if zeitAskWaits(a.Kind) {
			code = zeitAskCode(code, "weiter_bleibt")
		} else {
			code = zeitAskCode(code, "weiter_pause")
		}
	}
	return code
}

// zeitAskRank: Gewicht der Antwortcodes – die Seite zeigt den wichtigsten.
var zeitAskRank = map[string]int{"weiter_wartet": 1, "weiter_abgelaufen": 1, "weiter_pause": 2, "weiter_bleibt": 3}

func zeitAskCode(cur, next string) string {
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
//
// r und c werden nicht gebraucht (r darf nil sein: Ablauf ohne Anfrage).
func (h *Handler) zeitMayWait(ctx context.Context, r *http.Request, c *zeitCtx, from *users.User, it vorgItem) bool {
	k, ok := vorgKindOf(it.Type)
	if !ok || from == nil || h.db == nil {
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

// zeitAskFill: das Fenster „Macht jemand weiter?“ – nur in der Gerätesitzung und solange die Nachfrage gilt.
func (h *Handler) zeitAskFill(ctx context.Context, c *zeitCtx, v *terminalZeitPage, people []terminalPerson) error {
	if !c.Device {
		return nil
	}
	a, _, found, err := h.zeitAskLoad(ctx, c.Act.TermUID)
	if err != nil || !found || len(a.Items) == 0 || !time.Now().Before(a.Until) {
		return err
	}
	av := &zeitAskView{Jti: a.Jti, FromName: a.FromName, Kind: a.Kind, Items: a.Items, Until: a.Until.Unix()}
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
	a, raw, found, err := h.zeitAskLoad(ctx, c.Act.TermUID)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("nachfrage lesen")
		http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
		return
	}
	jti := r.FormValue("jti")
	if !found || jti == "" || a.Jti != jti || len(a.Items) == 0 || !time.Now().Before(a.Until) {
		h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, zeitAskStale})
		return
	}
	key := zeitAskKey(c.Act.TermUID)
	if antwort == "niemand" {
		tag, err := h.db.Exec(ctx, `DELETE FROM app_settings WHERE key = $1 AND value = $2`, key, raw)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("nachfrage beantworten")
			http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
			return
		}
		if tag.RowsAffected() != 1 {
			h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, zeitAskStale})
			return
		}
		zeitBack(w, r, h.zeitAskNo(context.WithoutCancel(ctx), r, c, a), "")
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
	got, e := h.zeitWorkStart(ctx, c, taker, *st, time.Now())
	if e != nil {
		h.zeitFail(w, r, c, e) // die Nachfrage bleibt gemerkt, das Fenster offen
		return
	}
	// die Arbeit läuft: den Vorgang aus der Nachfrage nehmen (bedingt; eine gleichzeitige Antwort gewinnt nicht doppelt)
	bg := context.WithoutCancel(ctx)
	if err := h.zeitAskTake(bg, key, raw, a, *item); err != nil {
		componentLog("terminal").Warn().Err(err).Msg("nachfrage austragen")
	}
	h.vorgHistory(bg, historyRef(item.Type), item.ID, "time", "Arbeit", a.FromName, taker.Name,
		fmt.Sprintf("Übernommen von %s (von %s %s) – %s (%s)", taker.Name, a.FromName, zeitAskWhen(a.Kind), c.TermName, vorgViaLabel[c.via()]),
		c.actorID(), c.via(), c.TermName, []string{a.From, taker.ID})
	code := "weiter_ok"
	if got != "start" { // die eigene laufende Zeit oder Arbeit der übernehmenden Person endete – das ist wichtiger
		code = got
	}
	zeitBack(w, r, code, "")
}

// zeitAskNo: Antwort „Nein“ (der Schlüssel ist schon gelöscht). Gehen: „wartet“, wenn die gehende Person das
// darf und der Vorgang noch in Arbeit ist; sonst bleibt der Status. Pause (F2): Status bleibt. Liefert den Code.
func (h *Handler) zeitAskNo(ctx context.Context, r *http.Request, c *zeitCtx, a zeitAsk) string {
	from := h.zeitAskFrom(ctx, a.From)
	head := "Beim Gehen am Terminal: niemand macht weiter"
	if !zeitAskWaits(a.Kind) {
		head = "Bei der Pause am Terminal: niemand macht weiter"
	}
	tail := ": " + a.FromName + " – " + c.TermName
	code := ""
	for _, it := range a.Items {
		k, ok := vorgKindOf(it.Type)
		if !ok {
			continue
		}
		if zeitAskWaits(a.Kind) && h.zeitMayWait(ctx, r, c, from, vorgItem{Type: it.Type, ID: it.ID}) {
			changed, err := h.vorgSetWaiting(ctx, k, it.ID, head+" – auf „wartet“ gesetzt"+tail, c.actorID(), c.via(), c.TermName, []string{a.From})
			if err != nil {
				componentLog("terminal").Warn().Err(err).Msg("vorgang warten (nachfrage)")
			}
			if changed {
				code = zeitAskCode(code, "weiter_wartet")
				continue
			}
		}
		h.vorgHistory(ctx, historyRef(it.Type), it.ID, "time", "Weiterarbeit", "", "niemand", head+" – Status nicht geändert"+tail,
			c.actorID(), c.via(), c.TermName, []string{a.From})
		if zeitAskWaits(a.Kind) {
			code = zeitAskCode(code, "weiter_bleibt")
		} else {
			code = zeitAskCode(code, "weiter_pause")
		}
	}
	if code == "" {
		code = "weiter_bleibt"
	}
	return code
}

// zeitAskTake nimmt einen übernommenen Vorgang aus der Nachfrage; war es der letzte, verschwindet sie. Bedingt auf
// den gelesenen Wert – hat sich die Nachfrage inzwischen geändert, bleibt sie, wie sie ist.
func (h *Handler) zeitAskTake(ctx context.Context, key, raw string, a zeitAsk, taken zeitAskItem) error {
	var rest []zeitAskItem
	for _, it := range a.Items {
		if it != taken {
			rest = append(rest, it)
		}
	}
	if len(rest) == 0 {
		_, err := h.db.Exec(ctx, `DELETE FROM app_settings WHERE key = $1 AND value = $2`, key, raw)
		return err
	}
	a.Items = rest
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = h.db.Exec(ctx, `UPDATE app_settings SET value = $3, updated_at = NOW() WHERE key = $1 AND value = $2`, key, raw, string(b))
	return err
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
