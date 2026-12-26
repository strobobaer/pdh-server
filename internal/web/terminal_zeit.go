package web

// Zeiterfassung am Terminal (0.82.53): Seite „Zeiterfassung“ mit Funktionsschalter zeiterfassung (Grundwert aus).
//
//	GET  /terminal/zeit                 Stand (wer ist da / in Pause / arbeitet woran) und Bedienung
//	                                    ?wer=<id> Person aus der Auswahl (ohne Karte), ?arbeit=1 Fenster „Arbeit beginnen“
//	POST /terminal/zeit/buchen          kind=kommen|gehen|pause_beginn|pause_ende, who=<id> (nur ohne Karte)
//	POST /terminal/zeit/arbeit/start    type=fault|ticket|task|maintenance|plant, id, who[] (nur ohne Karte)
//	POST /terminal/zeit/arbeit/stop     who[] (nur ohne Karte)
//	POST /terminal/zeit/weiter          jti, antwort=uebernehmen|niemand, sel, who – Nachfrage „Macht jemand
//	                                    weiter?“ nach Gehen/Pause Beginn (Zeit 1, 7a; terminal_zeit_weiter.go)
//
// Wer bucht: Mit Karte nur die Kartenperson für sich. Ohne Karte nur in der Betriebsart „Bearbeiten am Terminal“ =
// ohne_karte (dieselbe Einstellung wie bei den Vorgängen) und nur für Personen aus der Personenauswahl des Terminals
// (terminal_pick.go); eine fehlende Person (422), eine Person außerhalb der Auswahl (422) und nur_karte ohne Karte
// (403) werden abgewiesen. Alle Schreibwege verlangen die Gerätesitzung. Buchungen ohne Karte tragen die Herkunft
// „am Terminal gewählt, nicht selbst angemeldet“ (terminal_gewaehlt); ihre Zeiteinträge an Vorgängen sind unbestätigt.
//
// Das Flag „Freier Terminal-Benutzer“ gilt wie bei den übrigen Terminalfunktionen: Es ersetzt die Rechte des
// Terminal-Benutzers am Vorgang (terminalFreePerms, vorgCan) – die Anwesenheit selbst braucht kein Recht, nur
// Funktionsschalter, Gerätesitzung und die Personenauswahl.
//
// Datenschutz: Der öffentliche Bildschirm zeigt nur den Stand (anwesend, in Pause, arbeitet an …) ohne Uhrzeiten
// einzelner Personen. Die eigenen Zeiten sieht nur die Person nach der Kartenanmeldung.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/database"
)

// Buchungsarten.
const (
	attKommen      = "kommen"
	attGehen       = "gehen"
	attPauseBegin  = "pause_beginn"
	attPauseEnde   = "pause_ende"
	zeitViaPDH     = "pdh"
	attStaleAfter  = timecheck.StaleAfter // eine so lange offene Anwesenheit oder Arbeit gilt am Terminal als vergessen
	zeitPickMax    = 50
	zeitPlantsMax  = 100
	zeitWhoMax     = 50
	attKindsPrompt = "kommen, gehen, pause_beginn, pause_ende"
)

var attKinds = []string{attKommen, attGehen, attPauseBegin, attPauseEnde}

var attKindLabel = map[string]string{attKommen: "Kommen", attGehen: "Gehen", attPauseBegin: "Pause Beginn", attPauseEnde: "Pause Ende"}

func attKindOK(k string) bool { _, ok := attKindLabel[k]; return ok }

// attState: Anwesenheitszustand einer Person.
type attState string

const (
	attAbwesend attState = "abwesend"
	attAnwesend attState = "anwesend"
	attPause    attState = "pause"
)

// attNext prüft eine Buchung gegen den Zustand und liefert den neuen Zustand oder eine deutsche Meldung.
func attNext(cur attState, kind string) (attState, string) {
	switch kind {
	case attKommen:
		switch cur {
		case attAbwesend:
			return attAnwesend, ""
		case attAnwesend:
			return cur, "Kommen ist schon gebucht – bitte erst Gehen buchen."
		default:
			return cur, "Kommen ist schon gebucht, gerade ist Pause – bitte erst die Pause beenden."
		}
	case attGehen:
		switch cur {
		case attAnwesend:
			return attAbwesend, ""
		case attPause:
			return cur, "Gehen geht erst nach der Pause – bitte zuerst Pause Ende buchen."
		default:
			return cur, "Gehen ohne Kommen geht nicht – bitte zuerst Kommen buchen."
		}
	case attPauseBegin:
		switch cur {
		case attAnwesend:
			return attPause, ""
		case attPause:
			return cur, "Die Pause läuft schon."
		default:
			return cur, "Eine Pause gibt es nur während der Anwesenheit – bitte zuerst Kommen buchen."
		}
	case attPauseEnde:
		switch cur {
		case attPause:
			return attAnwesend, ""
		case attAnwesend:
			return cur, "Es läuft keine Pause."
		default:
			return cur, "Es läuft keine Pause – du bist nicht angemeldet."
		}
	}
	return cur, "Unbekannte Buchung."
}

// attStateOf: Zustand nach der letzten Buchung; was länger als attStaleAfter offen ist, gilt als vergessen (abwesend).
func attStateOf(kind string, at, now time.Time) attState {
	var s attState
	switch kind {
	case attKommen, attPauseEnde:
		s = attAnwesend
	case attPauseBegin:
		s = attPause
	default:
		return attAbwesend
	}
	if now.Sub(at) > attStaleAfter {
		return attAbwesend
	}
	return s
}

// zeitErr: Meldung für die Person (nicht protokolliert).
type zeitErr struct {
	Code int
	Msg  string
}

func (e *zeitErr) Error() string { return e.Msg }

type pgxQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// attLast: letzte Buchung der Person.
func attLast(ctx context.Context, q pgxQuerier, uid string) (kind string, at time.Time, found bool, err error) {
	err = q.QueryRow(ctx, `SELECT kind, at FROM attendance_events WHERE user_id = $1::uuid ORDER BY at DESC, created_at DESC, id DESC LIMIT 1`, uid).Scan(&kind, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	return kind, at, err == nil, err
}

// attStateNow: aktueller Zustand der Person.
func attStateNow(ctx context.Context, q pgxQuerier, uid string, now time.Time) (attState, error) {
	k, at, found, err := attLast(ctx, q, uid)
	if err != nil || !found {
		return attAbwesend, err
	}
	return attStateOf(k, at, now), nil
}

// zeitStopped: eine beendete Arbeit (für Verlauf und Meldung nach dem Speichern). Minutes = gebuchte Minuten;
// Shortened = auf die freie Lücke gekürzt; NoTime = ohne Buchung beendet, die Zeit war schon anders gebucht.
type zeitStopped struct {
	RefType, RefID, Title, Via, Name string
	Minutes                          int
	Infra                            string
	Forgotten                        bool
	Shortened, NoTime                bool
	EntryID                          string // die neue Zeitbuchung ("" ohne)
	StartedAt                        time.Time
}

// noticeCode: Meldungscode nach einer beendeten Arbeit – base ohne Besonderheit, sonst base_kurz (nur die
// freie Zeit gebucht) bzw. base_ohne (ohne Zeitbuchung). base ist der Stamm (gehen, pause, stop, wechsel).
func (s *zeitStopped) noticeCode(base, plain string) string {
	switch {
	case s == nil:
		return plain
	case s.NoTime:
		return base + "_ohne"
	case s.Shortened:
		return base + "_kurz"
	}
	return plain
}

// zeitTargetKind: Zielart einer Arbeitssitzung ohne Vorgang ("" = Vorgang). plant gehört dazu, seit 0.82.64 auch
// it_asset und other.
func zeitTargetKind(refType string) string {
	switch refType {
	case "plant":
		return timetracking.TargetPlant
	case "it_asset":
		return timetracking.TargetITAsset
	case "other":
		return timetracking.TargetOther
	}
	return ""
}

// workStopTx beendet die laufende Arbeit der Person (falls vorhanden) und schreibt den Zeiteintrag: am Vorgang oder,
// bei Anlage, IT-Asset und Sonstiges, als Zeit ohne Vorgang (ref_type production mit target_kind).
func (h *Handler) workStopTx(ctx context.Context, tx pgx.Tx, uid string, now time.Time) (*zeitStopped, error) {
	var id, via, termUID, assetID, activityID, text string
	s := &zeitStopped{}
	var started time.Time
	var infra *string
	err := tx.QueryRow(ctx, `SELECT w.id::text, w.ref_type, w.ref_id::text, w.title, w.origin_via, w.started_at, COALESCE(w.terminal_user_id::text, ''), w.infrastructure_id::text,
			(SELECT TRIM(u.first_name || ' ' || u.last_name) FROM users u WHERE u.id = w.user_id),
			COALESCE(w.it_asset_id::text, ''), COALESCE(w.activity_id::text, ''), COALESCE(w.description, '')
		FROM work_sessions w WHERE w.user_id = $1::uuid AND w.ended_at IS NULL FOR UPDATE`, uid).
		Scan(&id, &s.RefType, &s.RefID, &s.Title, &via, &started, &termUID, &infra, &s.Name, &assetID, &activityID, &text)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if infra != nil {
		s.Infra = *infra
	}
	s.Via, s.StartedAt = via, started
	if now.Before(started) {
		now = started
	}
	if now.Sub(started) > attStaleAfter {
		// vergessene Arbeit: nicht mit der ganzen Dauer buchen, ohne Zeiteintrag schließen und zur Prüfung kennzeichnen
		s.Forgotten = true
		if _, err := tx.Exec(ctx, `UPDATE work_sessions SET ended_at = started_at, forgotten = true WHERE id = $1::uuid`, id); err != nil {
			return nil, err
		}
		return s, nil
	}
	// Zeit 1: erst die Sitzung beenden (eine laufende Arbeit gilt für timecheck als belegt), dann die Zeit über
	// die Schreibstelle – auf die späteste freie Lücke gekürzt, nichts frei: keine Buchung (time_entry_id NULL).
	if _, err := tx.Exec(ctx, `UPDATE work_sessions SET ended_at = $2 WHERE id = $1::uuid`, id, now); err != nil {
		return nil, err
	}
	ent := timecheck.Entry{UserID: uid, RefType: s.RefType, RefID: s.RefID, StartedAt: started, EndedAt: &now,
		InfrastructureID: s.Infra, OriginVia: via, Pending: via == vorgViaGewaehlt, PendingFrom: termUID}
	tk := zeitTargetKind(s.RefType)
	if tk != "" { // Anlage, IT-Asset, Sonstiges: Zeit ohne Vorgang
		ent.RefType, ent.TargetKind, ent.ITAssetID = string(timetracking.RefProduction), tk, assetID
		ent.Description = h.zeitSessionDescription(ctx, tk, s.RefID, s.Title, text)
	} else {
		ent.Description = "Arbeit am Terminal: " + zeitKindOf(s.RefType).Label + ": " + s.Title
		if n := vorgViaLabel[via]; n != "" {
			ent.Description += " – " + n
		}
	}
	res, err := h.timeWriter().Create(ctx, tx, ent, timecheck.Opts{Mode: timecheck.FitGap, ActorID: uid})
	var rf *database.Refusal
	if errors.As(database.Refused(err), &rf) {
		// FitGap lehnt keine Überschneidung ab; was der Auslöser trotzdem ablehnt (Randfall), darf die Aktion
		// am Terminal nicht verhindern: Arbeit ohne Buchung beenden (Create räumt seinen SAVEPOINT selbst auf)
		componentLog("terminal").Warn().Str("refusal", rf.Msg).Msg("arbeitszeit nicht gebucht")
		res, err = timecheck.Result{Skipped: true}, nil
	}
	if err != nil {
		return nil, err
	}
	if res.Skipped {
		s.NoTime = now.After(started) // 0 Minuten (sofort beendet) ist keine verdrängte Zeit
		return s, nil
	}
	if tk != "" {
		if err := timecheck.SetActivity(ctx, tx, res.ID, activityID); err != nil { // Kostenstelle von der Tätigkeit, sonst von der Anlage
			return nil, err
		}
	}
	s.Minutes, s.Shortened, s.EntryID = res.Minutes, res.Shortened, res.ID
	if _, err := tx.Exec(ctx, `UPDATE work_sessions SET time_entry_id = $2::uuid WHERE id = $1::uuid`, id, res.ID); err != nil {
		return nil, err
	}
	return s, nil
}

// workStopForStart beendet beim Start einer Zeit (timetracking.Service.StartWith, die Person ist schon gesperrt)
// die laufende Arbeit der Person am Terminal – gebucht mit der freien Lücke wie am Terminal. Der Verlauf am
// Vorgang („Arbeitszeit am Terminal erfasst“, Ort PDH, Buchender die Person) entsteht nach dem Commit.
// Stopped.ID ist die Kennung der neuen Zeitbuchung (leer ohne Buchung), nie die der Sitzung.
func (h *Handler) workStopForStart(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (*timecheck.Stopped, func(), error) {
	if err := timecheck.Lock(ctx, tx, userID); err != nil {
		return nil, nil, err
	}
	s, err := h.workStopTx(ctx, tx, userID, at)
	if err != nil || s == nil {
		return nil, nil, err
	}
	st := &timecheck.Stopped{ID: s.EntryID, Title: s.Title, Work: true, StartedAt: s.StartedAt, EndedAt: at,
		Minutes: s.Minutes, Shortened: s.Shortened, Skipped: s.NoTime, Stale: s.Forgotten, Detail: s}
	if st.Title == "" {
		st.Title = zeitKindLabelWhat(s.RefType, s.Title)
	}
	return st, func() { h.zeitStoppedHistory(context.WithoutCancel(ctx), s, userID, userID, "PDH") }, nil
}

// zeitSessionDescription: Beschreibung der Zeitbuchung zu einer Sitzung ohne Vorgang. Anlage: „Anlage: <Pfad>“, mit
// dem vollen Pfad (Rückfall: der gespeicherte Titel); IT-Asset: „IT-Asset: <Name>“; Sonstiges: der Freitext (Titel).
func (h *Handler) zeitSessionDescription(ctx context.Context, kind, refID, title, text string) string {
	switch kind {
	case timetracking.TargetPlant:
		label := h.infraPath(ctx, refID)
		if label == "" {
			label = title
		}
		return zeitDescription(kind, label, text)
	case timetracking.TargetITAsset:
		return zeitDescription(kind, title, text)
	}
	return title
}

func zeitKindOf(refType string) vorgKind {
	k, _ := vorgKindOf(refType)
	return k
}

// zeitStoppedHistory schreibt den Verlauf des Vorgangs zur beendeten Arbeit.
func (h *Handler) zeitStoppedHistory(ctx context.Context, s *zeitStopped, personID, by, place string) {
	if s == nil || zeitTargetKind(s.RefType) != "" {
		return
	}
	if s.Forgotten {
		h.vorgHistory(ctx, historyRef(s.RefType), s.RefID, "time", "Arbeitszeit", "", "vergessen",
			fmt.Sprintf("Arbeit am Terminal war vergessen (länger als %d Stunden offen) und wurde ohne Zeiteintrag beendet – bitte in PDH prüfen: %s – %s", int(attStaleAfter.Hours()), s.Name, place),
			by, s.Via, place, []string{personID})
		return
	}
	if s.NoTime {
		h.vorgHistory(ctx, historyRef(s.RefType), s.RefID, "time", "Arbeitszeit", "", "ohne Buchung",
			fmt.Sprintf("Arbeit am Terminal beendet, ohne Zeitbuchung – die Zeit war schon anders gebucht: %s – %s (%s)", s.Name, place, vorgViaLabel[s.Via]),
			by, s.Via, place, []string{personID})
		return
	}
	msg := fmt.Sprintf("Arbeitszeit am Terminal erfasst: %s, %d min – %s (%s)", s.Name, s.Minutes, place, vorgViaLabel[s.Via])
	if s.Shortened {
		msg += " – nur die freie Zeit gebucht, der Rest war schon gebucht"
	}
	h.vorgHistory(ctx, historyRef(s.RefType), s.RefID, "time", "Arbeitszeit", "", fmt.Sprintf("%d min", s.Minutes), msg, by, s.Via, place, []string{personID})
}

// ---- Gate ----

type zeitCtx struct {
	P        terminalPage
	Act      vorgActor
	Tree     terminalPlantTree
	Device   bool
	TermName string
}

// zeitGate: Seite und Anlage (404), bei POST fremde Seite und Gerätesitzung (403).
func (h *Handler) zeitGate(w http.ResponseWriter, r *http.Request) (*zeitCtx, bool) {
	post := r.Method == http.MethodPost
	if post && terminalForeignPost(w, r) {
		return nil, false
	}
	p, uid, ok := h.terminalSetupGate(w, r, "zeit")
	if !ok {
		return nil, false
	}
	c, err := h.zeitCtxFor(r, p, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("kartensitzung lesen")
		http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
		return nil, false
	}
	if post && !c.Device {
		http.Error(w, "Die Zeiterfassung bedient nur das Terminal selbst.", http.StatusForbidden)
		return nil, false
	}
	if post && !h.vorgPersonOK(w, r, c.Act) { // Assistent: die gezeigte Person muss die handelnde sein
		return nil, false
	}
	return c, true
}

// zeitCtxFor baut den Kontext der Zeiterfassung (Seite, Betriebsart, Kartenperson, Anlagenbaum); auch für den Assistenten.
func (h *Handler) zeitCtxFor(r *http.Request, p terminalPage, uid string) (*zeitCtx, error) {
	c := &zeitCtx{P: p, Device: h.terminalScreen(r)}
	act, err := h.vorgActorFor(r, uid)
	if err != nil {
		return nil, err
	}
	c.Act = act
	c.Tree = h.terminalPlantTree(r, p.InfraID, p.Name)
	var first, last, uname string
	_ = h.db.QueryRow(r.Context(), `SELECT first_name, last_name, username FROM users WHERE id = $1::uuid`, uid).Scan(&first, &last, &uname)
	c.TermName = displayUserName(first, last, uname)
	return c, nil
}

func (c *zeitCtx) via() string { return c.Act.via() }

// canAct: darf an diesem Gerät gebucht werden (Gerätesitzung; Karte oder Betriebsart ohne_karte)?
func (c *zeitCtx) canAct() bool { return c.Device && c.Act.canWrite(true) }

// zeitWho löst die Personen eines Schreibwegs auf. Mit Karte nur die Kartenperson; ohne Karte nur in ohne_karte und
// nur aus der Personenauswahl des Terminals.
func (h *Handler) zeitWho(ctx context.Context, c *zeitCtx, ids []string) ([]terminalPerson, *zeitErr) {
	if c.Act.Card != nil {
		self := terminalPerson{ID: c.Act.Card.ID, Name: strings.TrimSpace(c.Act.Card.FirstName + " " + c.Act.Card.LastName)}
		for _, id := range ids {
			if id = strings.TrimSpace(id); id != "" && id != self.ID {
				return nil, &zeitErr{http.StatusUnprocessableEntity, "Mit Karte bucht jede Person nur für sich."}
			}
		}
		return []terminalPerson{self}, nil
	}
	if c.Act.Modus != vorgModusOhneKarte {
		return nil, &zeitErr{http.StatusForbidden, "Dieses Terminal erfasst Zeiten nur mit Karte – bitte Karte vorhalten."}
	}
	var chosen []string
	seen := map[string]bool{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			chosen = append(chosen, id)
		}
	}
	if len(chosen) == 0 {
		return nil, &zeitErr{http.StatusUnprocessableEntity, "Bitte eine Person wählen oder die Karte vorhalten."}
	}
	if len(chosen) > zeitWhoMax {
		return nil, &zeitErr{http.StatusBadRequest, "Zu viele Personen gewählt."}
	}
	people, err := h.terminalPickPeople(ctx, c.Act.TermUID)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("mitarbeitende lesen")
		return nil, &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	byID := map[string]terminalPerson{}
	for _, p := range people {
		byID[p.ID] = p
	}
	var out []terminalPerson
	for _, id := range chosen {
		p, ok := byID[id]
		if !ok {
			return nil, &zeitErr{http.StatusUnprocessableEntity, "Diese Person steht an diesem Terminal nicht zur Auswahl."}
		}
		out = append(out, p)
	}
	return out, nil
}

// ---- Buchungen ----

// zeitBook bucht eine Anwesenheit; beim Gehen und beim Pausenbeginn enden die laufenden Zeiten der Zeiterfassung
// (vergessene nur bis zur Regelarbeitszeit) und die laufende Arbeit (Zeit nur in der freien Lücke oder gar nicht).
// Lief etwas an einem Vorgang des Anlagenbaums, an dem sonst niemand arbeitet, merkt sich das Terminal die
// Nachfrage „Macht jemand weiter?“ (Zeit 1, 7a). Alles in einer Transaktion nach der Sperre der Person; Status
// und Verlauf erst nach dem Commit, ohne Personensperre. Liefert den Meldungscode (zeitNotices), bei „arbeitet noch“
// die Person und den Vorgang ("<Art>:<Kennung>") dazu (G5: die Seite nennt den Namen über diese Buchung).
func (h *Handler) zeitBook(ctx context.Context, c *zeitCtx, p terminalPerson, kind string, now time.Time) (string, string, string, *zeitErr) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	defer tx.Rollback(ctx)
	if err := timecheck.Lock(ctx, tx, p.ID); err != nil {
		return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	cur, err := attStateNow(ctx, tx, p.ID, now)
	if err != nil {
		return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if _, msg := attNext(cur, kind); msg != "" {
		return "", "", "", &zeitErr{http.StatusConflict, msg}
	}
	var stopped *zeitStopped
	var times []timecheck.Stopped
	var ask, other []zeitAskItem
	var replaced *zeitAsk
	leaving := kind == attGehen || kind == attPauseBegin
	if leaving {
		// 1. laufende Vorgänge lesen (vor dem Beenden), 2. Zeiten beenden, 3. Arbeit beenden
		if ask, other, err = h.zeitRunningVorg(ctx, tx, c, p.ID); err != nil {
			componentLog("terminal").Error().Err(err).Msg("laufende vorgänge lesen")
			return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
		}
		if times, err = h.timeWriter().StopRunning(ctx, tx, p.ID, now); err != nil {
			componentLog("terminal").Error().Err(err).Msg("laufende zeit beenden")
			return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
		}
		if stopped, err = h.workStopTx(ctx, tx, p.ID, now); err != nil {
			componentLog("terminal").Error().Err(err).Msg("arbeit beenden")
			return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
		}
	}
	// 4. Anwesenheit
	if _, err := tx.Exec(ctx, `INSERT INTO attendance_events (user_id, kind, at, terminal_user_id, origin_via, created_by) VALUES ($1::uuid, $2, $3, $4::uuid, $5, $6::uuid)`,
		p.ID, kind, now, c.Act.TermUID, c.via(), c.Act.TermUID); err != nil {
		componentLog("terminal").Error().Err(err).Msg("anwesenheit buchen")
		return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	// 5. Nachfrage merken (ersetzt eine offene Nachfrage dieses Terminals)
	if len(ask) > 0 && zeitAskFor(kind) {
		if replaced, err = h.zeitAskStore(ctx, tx, c, p, kind, ask, now); err != nil {
			componentLog("terminal").Error().Err(err).Msg("nachfrage merken")
			return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if !leaving {
		return kind, "", "", nil
	}
	// nach dem Commit: Verlauf (ohne Personensperre); eine ersetzte Nachfrage gilt als nicht beantwortet
	stem := zeitStem(kind)
	code := kind
	pick := func(cand string) {
		if zeitBookRank[cand] > zeitBookRank[code] {
			code = cand
		}
	}
	if stopped != nil {
		h.zeitStoppedHistory(ctx, stopped, p.ID, c.Act.TermUID, c.TermName)
		pick(stopped.noticeCode(stem, stem+"_arbeit"))
	}
	h.zeitTimesHistory(ctx, c, p, kind, times)
	if len(times) > 0 {
		pick(stem + "_zeit")
	}
	for _, t := range times {
		if t.Stale {
			pick(stem + "_zeit_vergessen")
		}
	}
	if len(other) > 0 {
		pick(stem + "_andere")
	}
	if replaced != nil {
		h.zeitAskLapse(context.WithoutCancel(ctx), *replaced)
	}
	who, ref := "", ""
	if code == stem+"_andere" { // die Meldung nennt, wer noch am Vorgang arbeitet (Entwurf 13.4)
		who, ref = other[0].Who, other[0].Sel()
	}
	return code, who, ref, nil
}

// zeitStem: Stamm der Meldungscodes einer Buchung (gehen, pause).
func zeitStem(kind string) string {
	if kind == attPauseBegin {
		return "pause"
	}
	return "gehen"
}

// zeitBookRank: Gewicht der Meldungscodes beim Gehen und bei der Pause – die Seite zeigt den wichtigsten.
var zeitBookRank = map[string]int{
	"gehen": 0, "gehen_arbeit": 1, "gehen_zeit": 2, "gehen_andere": 3, "gehen_kurz": 4, "gehen_ohne": 5, "gehen_zeit_vergessen": 6,
	"pause_beginn": 0, "pause_arbeit": 1, "pause_zeit": 2, "pause_andere": 3, "pause_kurz": 4, "pause_ohne": 5, "pause_zeit_vergessen": 6,
}

// zeitWorkStart beginnt die Arbeit; laufende Zeiten der Zeiterfassung (vergessene nur bis zur
// Regelarbeitszeit) und eine laufende andere Arbeit der Person werden beendet. Liefert den Meldungscode.
func (h *Handler) zeitWorkStart(ctx context.Context, c *zeitCtx, p terminalPerson, st zeitStart, now time.Time) (string, *zeitErr) {
	return h.zeitWorkStartClaim(ctx, c, p, st, now, nil)
}

// zeitWorkStartClaim wie zeitWorkStart; claim (darf nil sein) läuft in derselben Transaktion nach den Zeilen der
// Person und vor dem Commit – scheitert es, beginnt keine Arbeit (Übernehmen aus „Macht jemand weiter?“: das Item der
// Nachfrage wird genau einmal beansprucht; Sperrreihenfolge Person → Zeilen → app_settings wie in zeitBook).
func (h *Handler) zeitWorkStartClaim(ctx context.Context, c *zeitCtx, p terminalPerson, st zeitStart, now time.Time, claim func(context.Context, pgx.Tx) *zeitErr) (string, *zeitErr) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	defer tx.Rollback(ctx)
	seen, err := timecheck.TargetSeen(ctx, tx, st.RefType, st.RefID) // vor jedem Warten
	if err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if err := timecheck.Lock(ctx, tx, p.ID); err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	cur, err := attStateNow(ctx, tx, p.ID, now)
	if err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if cur == attPause {
		return "", &zeitErr{http.StatusConflict, "In der Pause beginnt keine Arbeit – bitte zuerst Pause Ende buchen."}
	}
	var runRef, runType, runTitle string
	err = tx.QueryRow(ctx, `SELECT ref_type || ':' || ref_id::text, ref_type, title FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, p.ID).Scan(&runRef, &runType, &runTitle)
	if err == nil && (runRef == st.RefType+":"+st.RefID || (st.RefType == "other" && runType == "other" && runTitle == st.Title)) {
		return "", &zeitErr{http.StatusConflict, "Die Arbeit läuft schon."}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	// laufende Zeiten der Zeiterfassung enden jetzt (Zeit 1: eine Person, eine laufende Sache)
	times, err := h.timeWriter().StopRunning(ctx, tx, p.ID, now)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("laufende zeit beenden")
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	stopped, err := h.workStopTx(ctx, tx, p.ID, now)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("arbeit beenden")
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, infrastructure_id, title, terminal_user_id, origin_via, started_at, it_asset_id, activity_id, description)
		VALUES ($1::uuid, $2, $3::uuid, NULLIF($4, '')::uuid, $5, $6::uuid, $7, $8, NULLIF($9, '')::uuid, NULLIF($10, '')::uuid, NULLIF($11, ''))`,
		p.ID, st.RefType, st.RefID, st.Infra, st.Title, c.Act.TermUID, c.via(), now, st.AssetID, st.ActivityID, st.Text); err != nil {
		componentLog("terminal").Error().Err(err).Msg("arbeit beginnen")
		return "", &zeitErr{http.StatusConflict, "Es läuft schon eine Arbeit – bitte zuerst beenden."}
	}
	if err := timecheck.TargetGone(ctx, tx, seen, st.RefType, st.RefID); err != nil {
		var rf *database.Refusal
		if errors.As(err, &rf) {
			return "", &zeitErr{http.StatusConflict, rf.Msg}
		}
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if claim != nil {
		if e := claim(ctx, tx); e != nil {
			return "", e
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	code := "start"
	if stopped != nil {
		h.zeitStoppedHistory(ctx, stopped, p.ID, c.Act.TermUID, c.TermName)
		code = stopped.noticeCode("wechsel", "wechsel")
	}
	for _, t := range times {
		if t.Stale {
			return "start_zeit_vergessen", nil
		}
	}
	if len(times) > 0 && code == "start" {
		code = "start_zeit"
	}
	return code, nil
}

// zeitNoticeRank: Gewicht eines Meldungscodes beim Start für mehrere Personen – die Seite zeigt den wichtigsten.
var zeitNoticeRank = map[string]int{"start": 0, "wechsel": 1, "start_zeit": 2, "wechsel_kurz": 3, "wechsel_ohne": 4, "start_zeit_vergessen": 5}

func (h *Handler) zeitWorkStop(ctx context.Context, c *zeitCtx, p terminalPerson, now time.Time) (string, *zeitErr) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	defer tx.Rollback(ctx)
	if err := timecheck.Lock(ctx, tx, p.ID); err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	stopped, err := h.workStopTx(ctx, tx, p.ID, now)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("arbeit beenden")
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	if stopped == nil {
		return "", &zeitErr{http.StatusConflict, "Es läuft keine Arbeit."}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
	}
	h.zeitStoppedHistory(ctx, stopped, p.ID, c.Act.TermUID, c.TermName)
	return stopped.noticeCode("stop", "stop"), nil
}

// zeitStopRank: Gewicht beim Beenden für mehrere Personen.
var zeitStopRank = map[string]int{"stop": 0, "stop_kurz": 1, "stop_ohne": 2}

// ---- Seite ----

type zeitRow struct{ Label, Time string }

type zeitWorkRow struct{ Name, What string }

type zeitItem struct{ Sel, Label, Title, Path string }

// terminalZeitPage: Daten der Seite /terminal/zeit.
type terminalZeitPage struct {
	Device, CanAct, Card bool
	NeedCard             bool // nur_karte ohne Karte
	Modus, Notice        string
	NoticeBad            bool
	Person, PersonID     string // Kartenperson oder gewählte Person
	Picked               bool   // gewählte Person (ohne Karte)
	State                attState
	StateLabel           string
	Can                  map[string]bool // erlaubte Buchungen der Person
	Running              string          // laufende Arbeit der Person
	Mine                 []zeitRow       // eigene Zeiten heute – nur mit Karte
	MineWork             string          // eigene Arbeitszeit heute – nur mit Karte
	Pick                 []terminalPerson
	Present, Pause       []string
	Working              []zeitWorkRow
	WorkDlg              bool
	WorkPeople           []terminalPerson
	WorkOn               map[string]bool
	Items                []zeitItem
	Ziel                 zeitZielView // Schritt „Arbeit ohne Vorgang“ (Anlage, IT-Asset, Sonstiges) im Fenster
	Ask                  *zeitAskView // Fenster „Macht jemand weiter?“ (Zeit 1, 7a) – nur in der Gerätesitzung
}

func (p terminalZeitPage) CanKommen() bool { return p.Can[attKommen] }

var zeitNotices = map[string]string{
	"kommen": "Kommen gebucht.", "gehen": "Gehen gebucht.", "pause_beginn": "Pause Beginn gebucht.", "pause_ende": "Pause Ende gebucht.",
	"start": "Arbeit begonnen.", "wechsel": "Arbeit begonnen – die vorherige Arbeit wurde beendet.", "stop": "Arbeit beendet.",
	"gehen_arbeit": "Gehen gebucht – die laufende Arbeit wurde beendet.", "pause_arbeit": "Pause Beginn gebucht – die laufende Arbeit wurde beendet.",
	// Zeit 1: Arbeit nur in der freien Lücke (_kurz) oder ohne Buchung (_ohne); Start beendet die laufende Zeit
	"stop_kurz":            "Arbeit beendet – gebucht wurde nur die freie Zeit, der Rest war schon gebucht.",
	"stop_ohne":            "Arbeit beendet – ohne Zeitbuchung, die Zeit war schon anders gebucht.",
	"gehen_kurz":           "Gehen gebucht. Die Arbeit ist beendet – gebucht ist nur die freie Zeit, der Rest war schon gebucht.",
	"gehen_ohne":           "Gehen gebucht. Die Arbeit ist beendet – ohne Zeitbuchung, die Zeit war schon gebucht.",
	"pause_kurz":           "Pause Beginn gebucht. Die Arbeit ist beendet – gebucht ist nur die freie Zeit, der Rest war schon gebucht.",
	"pause_ohne":           "Pause Beginn gebucht. Die Arbeit ist beendet – ohne Zeitbuchung, die Zeit war schon gebucht.",
	"wechsel_kurz":         "Arbeit begonnen. Die vorherige Arbeit ist beendet – gebucht ist nur die freie Zeit, der Rest war schon gebucht.",
	"wechsel_ohne":         "Arbeit begonnen. Die vorherige Arbeit ist beendet – ohne Zeitbuchung, die Zeit war schon gebucht.",
	"start_zeit":           "Arbeit begonnen – die laufende Zeit in der Zeiterfassung wurde beendet.",
	"start_zeit_vergessen": "Arbeit begonnen – die vergessene Zeit in der Zeiterfassung wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.",
	// Zeit 1 (7a): Gehen und Pause beenden die laufende Zeit, Nachfrage „Macht jemand weiter?“
	"gehen_zeit":           "Gehen gebucht – die laufende Zeit wurde beendet.",
	"pause_zeit":           "Pause Beginn gebucht – die laufende Zeit wurde beendet.",
	"gehen_zeit_vergessen": "Gehen gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.",
	"pause_zeit_vergessen": "Pause Beginn gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.",
	"gehen_andere":         "Gehen gebucht – die laufende Zeit wurde beendet. Am Vorgang arbeitet noch jemand – er läuft weiter.",
	"pause_andere":         "Pause Beginn gebucht – die laufende Zeit wurde beendet. Am Vorgang arbeitet noch jemand – er läuft weiter.",
	"weiter_wartet":        "Der Vorgang wartet.",
	"weiter_bleibt":        "Niemand macht weiter – der Status bleibt (keine Berechtigung oder der Vorgang hat sich geändert).",
	"weiter_pause":         "Niemand macht weiter – der Vorgang bleibt in Arbeit.",
	"weiter_arbeitet":      "Niemand macht weiter – am Vorgang arbeitet inzwischen jemand, der Status bleibt.",
	"weiter_ok":            "Übernommen – die Arbeit läuft.",
	"weiter_abgelaufen":    "Niemand hat übernommen – der Vorgang wartet.",
}

// zeitNoticesWho: dieselben Meldungen mit dem Namen der Person (F6, Entwurf 13.2/13.4). In der Adresse stehen nur
// ihre Kennung (nw) und der Vorgang (nr); den Namen nennt die Seite nur über die tatsächliche Buchung (zeitNoticeName)
// – sonst gilt der Satz ohne Namen aus zeitNotices.
var zeitNoticesWho = map[string]string{
	"weiter_ok":    "%s hat übernommen – die Arbeit läuft.",
	"gehen_andere": "Gehen gebucht – die laufende Zeit wurde beendet. Am Vorgang arbeitet noch %s – er läuft weiter.",
	"pause_andere": "Pause Beginn gebucht – die laufende Zeit wurde beendet. Am Vorgang arbeitet noch %s – er läuft weiter.",
}

// zeitNoticesTake (G5): Endet beim Übernehmen zusätzlich eigene Zeit oder Arbeit der übernehmenden Person, hängt die
// Seite diesen Satz an die Meldung der Übernahme (Code in n2; Codes wie zeitWorkStartClaim, ohne „start“).
var zeitNoticesTake = map[string]string{
	"wechsel":              "Die vorherige Arbeit wurde beendet.",
	"wechsel_kurz":         "Die vorherige Arbeit ist beendet – gebucht ist nur die freie Zeit, der Rest war schon gebucht.",
	"wechsel_ohne":         "Die vorherige Arbeit ist beendet – ohne Zeitbuchung, die Zeit war schon gebucht.",
	"start_zeit":           "Die laufende Zeit in der Zeiterfassung wurde beendet.",
	"start_zeit_vergessen": "Die vergessene Zeit in der Zeiterfassung wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.",
}

// zeitNoticeName (G5): Name zur Kennung id einer Meldung – die Kartenperson selbst, sonst die Person der
// tatsächlichen Buchung: Sie arbeitet (laufende Zeit oder Arbeit) am Vorgang ref ("<Art>:<Kennung>"), und die
// anfragende Seite darf den Vorgang sehen (zeitAskMaySee, wie beim Fenster „Macht jemand weiter?“). Die Auswahl des
// Terminals zählt nicht. Sonst – auch bei jedem Fehler – "".
func (h *Handler) zeitNoticeName(r *http.Request, c *zeitCtx, id, ref string) string {
	if !isUUIDString(id) {
		return ""
	}
	if c.Act.Card != nil && strings.EqualFold(c.Act.Card.ID, id) {
		return strings.TrimSpace(c.Act.Card.FirstName + " " + c.Act.Card.LastName)
	}
	typ, rid, _ := strings.Cut(ref, ":")
	if h.db == nil || !isUUIDString(rid) || !h.zeitAskMaySee(r, c, zeitAskItem{Type: typ, ID: rid}) {
		return ""
	}
	var name string
	err := h.db.QueryRow(r.Context(), `SELECT TRIM(u.first_name || ' ' || u.last_name) FROM users u WHERE u.id = $1::uuid AND (
			EXISTS (SELECT 1 FROM time_entries WHERE user_id = u.id AND ref_type::text = $2 AND ref_id = $3::uuid AND ended_at IS NULL)
			OR EXISTS (SELECT 1 FROM work_sessions WHERE user_id = u.id AND ref_type = $2 AND ref_id = $3::uuid AND ended_at IS NULL))`,
		id, typ, rid).Scan(&name)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("terminal").Warn().Err(err).Msg("name für die meldung")
		}
		return ""
	}
	return name
}

func zeitStateLabel(s attState) string {
	return map[attState]string{attAbwesend: "nicht angemeldet", attAnwesend: "anwesend", attPause: "in Pause"}[s]
}

func zeitCan(s attState) map[string]bool {
	m := map[string]bool{}
	for _, k := range attKinds {
		_, msg := attNext(s, k)
		m[k] = msg == ""
	}
	return m
}

// zeitFill füllt Stand und Bedienung.
func (h *Handler) zeitFill(r *http.Request, c *zeitCtx, v *terminalZeitPage) error {
	ctx := r.Context()
	now := time.Now()
	v.Device, v.Modus, v.Card = c.Device, c.Act.Modus, c.Act.Card != nil
	v.CanAct = c.canAct()
	v.NeedCard = c.Device && c.Act.Card == nil && c.Act.Modus != vorgModusOhneKarte
	people, err := h.terminalPickPeople(ctx, c.Act.TermUID)
	if err != nil {
		return err
	}
	// Nachfrage „Macht jemand weiter?“: abgelaufene wirkt wie keine Antwort (auch beim Statusabruf), offene als Fenster
	if code := h.zeitAskExpire(ctx, c); code != "" {
		v.Notice = zeitNotices[code]
	}
	if err := h.zeitAskFill(r, c, v, people); err != nil {
		return err
	}
	names := map[string]string{}
	ids := make([]string, 0, len(people))
	for _, p := range people {
		names[p.ID] = p.Name
		ids = append(ids, p.ID)
	}
	// Stand aller Personen der Auswahl: nur Zustand, keine Uhrzeiten
	rows, err := h.db.Query(ctx, `SELECT DISTINCT ON (user_id) user_id::text, kind, at FROM attendance_events WHERE user_id = ANY($1::uuid[])
		ORDER BY user_id, at DESC, created_at DESC, id DESC`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, k string
		var at time.Time
		if err := rows.Scan(&id, &k, &at); err != nil {
			rows.Close()
			return err
		}
		switch attStateOf(k, at, now) {
		case attAnwesend:
			v.Present = append(v.Present, names[id])
		case attPause:
			v.Pause = append(v.Pause, names[id])
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	sort.Strings(v.Present)
	sort.Strings(v.Pause)
	viewer := h.terminalSightPerson(r)
	var running []zeitRunningRow
	wr, err := h.db.Query(ctx, `SELECT user_id::text, ref_type, ref_id::text, title, COALESCE(infrastructure_id::text, '') FROM work_sessions
		WHERE ended_at IS NULL AND user_id = ANY($1::uuid[]) AND started_at > $2 ORDER BY started_at`, ids, now.Add(-attStaleAfter))
	if err != nil {
		return err
	}
	for wr.Next() {
		var id, rt, ref, title, infra string
		if err := wr.Scan(&id, &rt, &ref, &title, &infra); err != nil {
			wr.Close()
			return err
		}
		running = append(running, zeitRunningRow{user: id, rt: rt, ref: ref, title: title, infra: infra})
	}
	wr.Close()
	if err := wr.Err(); err != nil {
		return err
	}
	// erst nach dem Lesen: die Sperrprüfung fragt selbst die Datenbank
	for _, x := range running {
		v.Working = append(v.Working, zeitWorkRow{Name: names[x.user], What: h.zeitWhatFor(ctx, viewer, c.Tree, x.rt, x.ref, x.title, x.infra)})
	}
	sort.SliceStable(v.Working, func(i, j int) bool { return v.Working[i].Name < v.Working[j].Name })

	// Wer bedient gerade: Kartenperson, sonst die gewählte Person (ohne_karte)
	var who *terminalPerson
	if c.Act.Card != nil {
		who = &terminalPerson{ID: c.Act.Card.ID, Name: strings.TrimSpace(c.Act.Card.FirstName + " " + c.Act.Card.LastName)}
	} else if v.CanAct {
		v.Pick = people
		if sel := strings.TrimSpace(r.URL.Query().Get("wer")); sel != "" {
			for _, p := range people {
				if p.ID == sel {
					pp := p
					who, v.Picked = &pp, true
				}
			}
			if who == nil {
				v.Notice, v.NoticeBad = "Diese Person steht an diesem Terminal nicht zur Auswahl.", true
			}
		}
	}
	if who != nil {
		v.Person, v.PersonID = who.Name, who.ID
		if v.State, err = attStateNow(ctx, h.db, who.ID, now); err != nil {
			return err
		}
		v.StateLabel, v.Can = zeitStateLabel(v.State), zeitCan(v.State)
		var rt, ref, title, infra string
		err := h.db.QueryRow(ctx, `SELECT ref_type, ref_id::text, title, COALESCE(infrastructure_id::text, '') FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, who.ID).Scan(&rt, &ref, &title, &infra)
		if err == nil {
			// Anlagen im Bau nach der Karte; die ohne Karte gewählte Person zählt nicht als Anmeldung
			v.Running = h.zeitWhatFor(ctx, viewer, c.Tree, rt, ref, title, infra)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if c.Act.Card != nil { // eigene Zeiten nur mit Karte
			if err := h.zeitMine(ctx, who.ID, now, v); err != nil {
				return err
			}
		}
		if r.URL.Query().Get("arbeit") == "1" {
			v.WorkDlg = true
			if c.Act.Card != nil {
				v.WorkPeople = []terminalPerson{*who}
			} else {
				v.WorkPeople = people
			}
			v.WorkOn = zeitWorkOn(r, v.WorkPeople, who.ID)
			if err := h.zeitItems(r, c, v); err != nil {
				return err
			}
			if err := h.zeitZielFill(r, c, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// zeitRunningRow: eine laufende Arbeit.
type zeitRunningRow struct{ user, rt, ref, title, infra string }

// zeitWhatFor: zeitWhat, aber Arbeit an Anlagen und Vorgängen im Bau nennt nur „Im Bau“, außer die
// Person an der Karte darf sie sehen (viewer nil = niemand).
func (h *Handler) zeitWhatFor(ctx context.Context, viewer *users.User, t terminalPlantTree, rt, ref, title, infra string) string {
	uid, role := "", ""
	if viewer != nil {
		uid, role = viewer.ID, string(viewer.Role)
	}
	sight := h.constructionSightFor(ctx, uid, role)
	if (infra != "" && sight.Locked(infra)) || h.recordLocked(ctx, uid, role, rt, ref) {
		return constructionNeutralName
	}
	return zeitWhat(t, rt, title, infra)
}

func zeitWhat(t terminalPlantTree, rt, title, infra string) string {
	switch rt {
	case "plant":
		if infra != "" && t.ok(infra) {
			return "Anlage " + terminalPlantLabel(t, infra)
		}
		return "Anlage " + title
	case "it_asset":
		return "IT-Asset " + title
	case "other":
		return "Sonstiges: " + title
	}
	return zeitKindOf(rt).Label + ": " + title
}

// zeitMine: eigene Buchungen und Arbeitszeit des heutigen Tages.
func (h *Handler) zeitMine(ctx context.Context, uid string, now time.Time, v *terminalZeitPage) error {
	day := localDayStart(now)
	rows, err := h.db.Query(ctx, `SELECT kind, at FROM attendance_events WHERE user_id = $1::uuid AND at >= $2 AND at < $3 ORDER BY at, created_at, id`, uid, day, day.AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	for rows.Next() {
		var k string
		var at time.Time
		if err := rows.Scan(&k, &at); err != nil {
			rows.Close()
			return err
		}
		v.Mine = append(v.Mine, zeitRow{Label: attKindLabel[k], Time: at.In(workLocation).Format("15:04")})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var min float64
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(SUM(EXTRACT(EPOCH FROM (COALESCE(ended_at, $3) - started_at))), 0) / 60 FROM work_sessions
		WHERE user_id = $1::uuid AND started_at >= $2 AND started_at < $2 + INTERVAL '1 day'`, uid, day, now).Scan(&min); err != nil {
		return err
	}
	if min >= 1 {
		v.MineWork = workDuration(int(min))
	}
	return nil
}

// zeitItems: Vorgänge der Anlage, an denen die Person arbeiten darf, und die Anlagen des Terminals.
func (h *Handler) zeitItems(r *http.Request, c *zeitCtx, v *terminalZeitPage) error {
	ctx := r.Context()
	kinds := append(append([]vorgKind{}, vorgKinds...), vorgMaintKind)
	for _, k := range kinds {
		visible := false
		switch k.Type {
		case "fault":
			visible = c.P.CanFaults
		case "ticket":
			visible = c.P.CanTickets
		default:
			visible = h.terminalUserCan(r, c.Act.TermUID, k.ViewPerm, c.P.InfraID)
		}
		if !visible {
			continue
		}
		g, err := h.vorgLoad(ctx, c.Tree, k)
		if err != nil {
			return err
		}
		for _, it := range g.Items {
			if h.vorgCan(r, c.Act, k.EditPerm, it) {
				v.Items = append(v.Items, zeitItem{Sel: it.Sel(), Label: k.Label, Title: it.Title, Path: it.Path})
			}
		}
	}
	return nil
}

// TerminalZeitPage: GET /terminal/zeit
func (h *Handler) TerminalZeitPage(w http.ResponseWriter, r *http.Request) {
	c, ok := h.zeitGate(w, r)
	if !ok {
		return
	}
	h.zeitRender(w, r, c, "", false, http.StatusOK)
}

func (h *Handler) zeitRender(w http.ResponseWriter, r *http.Request, c *zeitCtx, notice string, bad bool, status int) {
	p := c.P
	v := terminalZeitPage{}
	if err := h.zeitFill(r, c, &v); err != nil {
		componentLog("terminal").Error().Err(err).Msg("zeiterfassung lesen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	if q := r.URL.Query(); notice == "" {
		code := q.Get("n")
		if n, okN := zeitNotices[code]; okN {
			notice = n
			if f, okW := zeitNoticesWho[code]; okW {
				if name := h.zeitNoticeName(r, c, q.Get("nw"), q.Get("nr")); name != "" {
					notice = fmt.Sprintf(f, name)
				}
			}
			if t, okT := zeitNoticesTake[q.Get("n2")]; okT && code == "weiter_ok" { // G5: beide Hinweise
				notice += " " + t
			}
		}
	}
	if notice != "" {
		v.Notice, v.NoticeBad = notice, bad
	}
	if c.Act.Card != nil {
		p.SetupCard = true
	}
	p.Zeit = v
	if r.URL.Query().Get("fragment") == "status" {
		h.renderTerminalPart(w, p, "zeit-status")
		return
	}
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	h.renderTerminal(w, p)
}

func zeitBack(w http.ResponseWriter, r *http.Request, code, who string) {
	zeitBackRef(w, r, code, who, "", "")
}

// zeitBackRef: wie zeitBack, dazu der Vorgang der Buchung (ref "<Art>:<Kennung>", für den Namen) und ein zweiter
// Hinweis (also, Code aus zeitNoticesTake).
func zeitBackRef(w http.ResponseWriter, r *http.Request, code, who, ref, also string) {
	if vorgWizardReq(r) { // Assistent: Antwort als JSON mit dem Meldetext (ohne Namen – den löst nur die Seite auf)
		msg := zeitNotices[code]
		if t, ok := zeitNoticesTake[also]; ok && code == "weiter_ok" {
			msg += " " + t
		}
		terminalWizSend(w, http.StatusOK, terminalWizReply{OK: true, Message: msg})
		return
	}
	dst := "/terminal/zeit?n=" + url.QueryEscape(code)
	if isUUIDString(who) { // nur die Kennung; den Namen löst die Seite selbst auf (zeitNoticeName)
		dst += "&nw=" + who
		if ref != "" {
			dst += "&nr=" + url.QueryEscape(ref)
		}
	}
	if also != "" {
		dst += "&n2=" + url.QueryEscape(also)
	}
	http.Redirect(w, r, dst, http.StatusSeeOther)
}

// TerminalZeitBuchen: POST /terminal/zeit/buchen (kind, who)
func (h *Handler) TerminalZeitBuchen(w http.ResponseWriter, r *http.Request) {
	c, ok := h.zeitGate(w, r)
	if !ok {
		return
	}
	h.zeitAskExpire(r.Context(), c)
	_ = r.ParseForm()
	kind := r.FormValue("kind")
	if !attKindOK(kind) {
		http.Error(w, "Unbekannte Buchung (erlaubt: "+attKindsPrompt+")", http.StatusBadRequest)
		return
	}
	if len(r.Form["who"]) > 1 {
		http.Error(w, "Anwesenheit bucht man für eine Person.", http.StatusBadRequest)
		return
	}
	people, e := h.zeitWho(r.Context(), c, r.Form["who"])
	if e != nil {
		h.zeitFail(w, r, c, e)
		return
	}
	code, who, ref, e := h.zeitBook(r.Context(), c, people[0], kind, time.Now())
	if e != nil {
		h.zeitFail(w, r, c, e)
		return
	}
	zeitBackRef(w, r, code, who, ref, "")
}

// zeitFail: Meldung als Seite (eine Weiterleitung würde den deutschen Text in die Adresse legen).
func (h *Handler) zeitFail(w http.ResponseWriter, r *http.Request, c *zeitCtx, e *zeitErr) {
	if e.Code >= 500 || e.Code == http.StatusBadRequest {
		http.Error(w, e.Msg, e.Code)
		return
	}
	if vorgWizardReq(r) { // Assistent: Fehler als JSON, die Eingaben bleiben
		terminalWizSend(w, e.Code, terminalWizReply{Error: e.Msg})
		return
	}
	h.zeitRender(w, r, c, e.Msg, true, e.Code)
}

// TerminalZeitArbeitStart: POST /terminal/zeit/arbeit/start (type, id, who[])
func (h *Handler) TerminalZeitArbeitStart(w http.ResponseWriter, r *http.Request) {
	c, ok := h.zeitGate(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	h.zeitAskExpire(ctx, c)
	_ = r.ParseForm()
	people, e := h.zeitWho(ctx, c, r.Form["who"])
	if e != nil {
		h.zeitFail(w, r, c, e)
		return
	}
	typ, id := r.FormValue("type"), strings.TrimSpace(r.FormValue("id"))
	if sel := r.FormValue("sel"); sel != "" { // Auswahl im Fenster: "<Art>:<Kennung>"
		typ, id, _ = strings.Cut(sel, ":")
	}
	st, e2 := h.zeitStartFor(r, c, typ, id)
	if e2 != nil {
		if e2.Code == http.StatusUnprocessableEntity {
			h.zeitFail(w, r, c, e2)
			return
		}
		http.Error(w, e2.Msg, e2.Code)
		return
	}
	now := time.Now()
	var errs []string
	changed, code := false, "start"
	for _, p := range people {
		got, e := h.zeitWorkStart(ctx, c, p, *st, now)
		if e != nil {
			errs = append(errs, p.Name+": "+e.Msg)
			continue
		}
		if zeitNoticeRank[got] > zeitNoticeRank[code] {
			code = got
		}
		changed = true
	}
	if len(errs) > 0 {
		h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, strings.Join(errs, " ")})
		return
	}
	if changed {
		zeitBack(w, r, code, "")
	}
}

// zeitStart: eine zu beginnende Arbeit (geprüft, mit Titel, Anlage und Zusätzen).
type zeitStart struct {
	RefType, RefID, Infra, Title string
	AssetID, ActivityID, Text    string // IT-Asset, Tätigkeit (optional) und Freitext (Sonstiges: Pflicht)
}

// zeitStartFor prüft die gewählte Arbeit gegen Terminalbaum und Rechte. Anlage und IT-Asset außerhalb der Anlage
// dieses Terminals: 403; unbekannt oder ungültig: 400/404; Sonstiges ohne Text: 422.
func (h *Handler) zeitStartFor(r *http.Request, c *zeitCtx, typ, id string) (*zeitStart, *zeitErr) {
	ctx := r.Context()
	st := &zeitStart{RefType: typ, RefID: id}
	text, okText := zeitText(firstFormValue(r, "text", "description", "freitext"))
	if !okText {
		return nil, &zeitErr{http.StatusBadRequest, "Der Text ist zu lang (höchstens 200 Zeichen)."}
	}
	if a := strings.TrimSpace(firstFormValue(r, "activity_id", "activity")); a != "" {
		if !h.activityActive(ctx, a) {
			return nil, &zeitErr{http.StatusBadRequest, "Tätigkeit nicht gefunden oder nicht mehr aktiv."}
		}
		st.ActivityID = a
	}
	switch typ {
	case "plant":
		if !isUUIDString(id) {
			return nil, &zeitErr{http.StatusBadRequest, "Anlage ungültig"}
		}
		if !c.Tree.ok(id) {
			return nil, &zeitErr{http.StatusForbidden, "Diese Anlage gehört nicht zur Anlage dieses Terminals."}
		}
		st.Infra, st.Text = id, text
		st.Title = h.infraPath(ctx, id)
		if st.Title == "" {
			st.Title = terminalPlantLabel(c.Tree, id)
		}
	case "it_asset":
		if !isUUIDString(id) {
			return nil, &zeitErr{http.StatusBadRequest, "IT-Asset ungültig"}
		}
		name, infra, found := h.zeitAssetLookup(ctx, id)
		if !found {
			return nil, &zeitErr{http.StatusNotFound, "IT-Asset nicht gefunden."}
		}
		if infra == "" || !c.Tree.ok(infra) {
			return nil, &zeitErr{http.StatusForbidden, "Dieses IT-Asset gehört nicht zur Anlage dieses Terminals."}
		}
		st.Infra, st.AssetID, st.Title, st.Text = infra, id, name, text
	case "other":
		if text == "" {
			return nil, &zeitErr{http.StatusUnprocessableEntity, "Bitte eintragen, woran gearbeitet wird."}
		}
		st.RefID, st.Title = newRefUUID(), text
	default:
		k, known := vorgKindOf(typ)
		if !known {
			return nil, &zeitErr{http.StatusBadRequest, "Unbekannter Vorgang"}
		}
		it, found, err := h.vorgLoadOne(ctx, c.Tree, k.Type, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("vorgang lesen")
			return nil, &zeitErr{http.StatusInternalServerError, "Daten nicht verfügbar"}
		}
		if !found {
			return nil, &zeitErr{http.StatusNotFound, "Vorgang nicht gefunden oder nicht in der Anlage dieses Terminals"}
		}
		if !h.vorgCan(r, c.Act, k.EditPerm, it) {
			return nil, &zeitErr{http.StatusForbidden, "Keine Berechtigung für diesen Vorgang."}
		}
		st.Infra, st.Title, st.ActivityID, st.Text = it.Infra, it.Title, "", ""
	}
	return st, nil
}

// firstFormValue: der erste nicht leere Wert unter den genannten Feldnamen.
func firstFormValue(r *http.Request, names ...string) string {
	for _, n := range names {
		if v := r.FormValue(n); strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// activityActive: gibt es die Tätigkeit und ist sie aktiv?
func (h *Handler) activityActive(ctx context.Context, id string) bool {
	if h.db == nil || !isUUIDString(id) {
		return false
	}
	var ok bool
	return h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cost_activities WHERE id = $1::uuid AND active AND (cost_center_id IS NULL OR EXISTS (SELECT 1 FROM cost_centers c WHERE c.id = cost_activities.cost_center_id AND c.active)))`, id).Scan(&ok) == nil && ok
}

// TerminalZeitArbeitStop: POST /terminal/zeit/arbeit/stop (who[])
func (h *Handler) TerminalZeitArbeitStop(w http.ResponseWriter, r *http.Request) {
	c, ok := h.zeitGate(w, r)
	if !ok {
		return
	}
	h.zeitAskExpire(r.Context(), c)
	_ = r.ParseForm()
	people, e := h.zeitWho(r.Context(), c, r.Form["who"])
	if e != nil {
		h.zeitFail(w, r, c, e)
		return
	}
	now := time.Now()
	var errs []string
	code := "stop"
	for _, p := range people {
		got, e := h.zeitWorkStop(r.Context(), c, p, now)
		if e != nil {
			errs = append(errs, p.Name+": "+e.Msg)
			continue
		}
		if zeitStopRank[got] > zeitStopRank[code] {
			code = got
		}
	}
	if len(errs) > 0 {
		h.zeitFail(w, r, c, &zeitErr{http.StatusConflict, strings.Join(errs, " ")})
		return
	}
	zeitBack(w, r, code, "")
}
