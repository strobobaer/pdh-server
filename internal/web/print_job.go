package web

// Druckaufträge (Druckvorschau): Ein Weg, der druckt oder eine PDF erzeugt, läuft zuerst als Vorschau und wirkt erst nach
// der Bestätigung. Den Zustand trägt printRun im Kontext der Anfrage; was erst beim Drucken gilt (Verwendungsvermerk,
// Original ausgegeben), hängt an printDone. Gesendet wird genau einmal: Jeder Auftrag hat eine Kennung, angemeldet in
// request_once unter „druck:<Zustand>:<Ziel>“; das Ziel nennt Weg, Drucker und die Prüfsumme der Auswahl. Dieselbe
// Kennung sendet nie ein zweites Mal und nie etwas anderes, sie nennt das Ergebnis. Bei DYMO druckt der Browser: Der
// Auftrag ist dann nur bereitgestellt („bereit“, n von m) und gilt erst mit der Rückmeldung als gedruckt (print_hand.go).

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// printChoice: ein Auswahlfeld der Vorschau (Vorlage, Format); die Wahl steht als Param in der Adresse.
type printChoice struct {
	Param, Label, Value string
	Options             []KindOption
}

// printDeposit: Zusatzknopf „ablegen“ (Labor, nachträgliches Inventurprotokoll); Action nimmt ein POST mit „job“ und
// „stand“ (Prüfsumme der gezeigten Daten, "" = wird nicht verglichen).
type printDeposit struct {
	Action, Label, Stand string
	Confirm              string // Häkchen, das vor dem Ablegen gesetzt sein muss (depositAgain)
}

const depositAgain = "trotzdem"

// printLink: zusätzlicher Link der Vorschau (dieselben Protokolle einzeln als ZIP).
type printLink struct{ URL, Label string }

type printRun struct {
	confirmed bool
	office    bool // Word oder Excel verlangt: Kommt wirklich eine solche Datei heraus, gilt sie als ausgegeben
	viewOnly  bool // nur ansehen: ohne das Recht zum Drucken keine Knöpfe
	single    bool // nur ein Exemplar (Original eines Inventurprotokolls)
	note      string
	choices   []printChoice
	deposit   *printDeposit
	extra     *printLink
	done      []func()
}

type printRunKey struct{}

func printRunOf(r *http.Request) *printRun {
	run, _ := r.Context().Value(printRunKey{}).(*printRun)
	return run
}

func withPrintRun(r *http.Request, run *printRun) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), printRunKey{}, run))
}

// printPreviewing: Die Anfrage ist nur eine Vorschau – nichts ändern, nichts ablegen, nichts vermerken.
func printPreviewing(r *http.Request) bool {
	run := printRunOf(r)
	return run != nil && !run.confirmed
}

// printDone: f gilt erst, wenn wirklich gedruckt oder gespeichert wurde. In der Vorschau entfällt f.
func printDone(r *http.Request, f func()) {
	switch run := printRunOf(r); {
	case run == nil:
		f()
	case run.confirmed || run.office:
		run.done = append(run.done, f)
	}
}

// printChoose meldet ein Auswahlfeld für die Vorschau an.
func printChoose(r *http.Request, c printChoice) {
	if run := printRunOf(r); run != nil && len(c.Options) > 1 {
		run.choices = append(run.choices, c)
	}
}

func (run *printRun) finish() {
	for _, f := range run.done {
		f()
	}
	run.done = nil
}

// ── Kennung ──────────────────────────────────────────────────

const (
	printJobPrefix  = "druck:"
	printStateNew   = "neu"
	printStateRun   = "lauf"
	printStateReady = "bereit" // an den Browser übergeben, der es an DYMO Connect weitergibt; Text: printHand
	printStateOK    = "ok"
	printStateErr   = "fehler"
	printStateDrop  = "verworfen" // von der Person verworfen, bevor er ankam: Ein verspäteter Auftrag druckt nicht mehr
	// nur in Antworten
	printStateBad   = "fremd"    // Kennung gehört zu etwas anderem
	printStateLost  = "unklar"   // „lauf“, aber der Server arbeitet nicht mehr daran (Neustart mitten im Auftrag)
	printStateFree  = "frei"     // abgelehnt, es wurde nichts gesendet
	printStateStale = "veraltet" // die gezeigte Vorschau gilt nicht mehr
	printStateWait  = "warten"   // gerade nicht zu sagen: noch einmal nachfragen
)

const (
	printRunLimit = 90 * time.Second
	printLostAge  = 3 * time.Minute // länger läuft kein Auftrag und keine Ablage
	depositLimit  = 2 * time.Minute
)

const (
	msgPrintNoJob   = "Bitte zuerst die Vorschau öffnen und dort drucken."
	msgPrintRunning = "Dieser Druckauftrag wurde schon abgeschickt. Bitte am Drucker nachsehen, bevor du noch einmal druckst."
	msgPrintForeign = "Dieser Druckauftrag gehört zu einem anderen Ausdruck. Bitte die Vorschau neu öffnen."
	msgPrintLost    = "Es ist unklar, ob dieser Auftrag gedruckt wurde. Bitte am Drucker nachsehen."
	msgPrintDropped = "Dieser Auftrag wurde verworfen. Es wurde nichts gedruckt."
	msgPrintNoDB    = "Der Druckauftrag konnte gerade nicht angemeldet werden. Es wurde nichts gedruckt."

	msgDepositDone    = "Das Protokoll ist schon abgelegt."
	msgDepositRunning = "Das Protokoll wird gerade abgelegt. Bitte gleich noch einmal in die Liste sehen."
	msgDepositStale   = "Die Daten haben sich seit der Vorschau geändert. Bitte das Protokoll neu ansehen und dann ablegen."
)

func newPrintJob() string { return uuid.NewString() }

func printJobOf(r *http.Request) string {
	if t := strings.ToLower(strings.TrimSpace(r.FormValue("job"))); onceTokenRe.MatchString(t) {
		return t
	}
	return ""
}

// printTarget: woran die Kennung hängt – Weg, Drucker und die Prüfsumme der ganzen Auswahl. Eine Wiederholung mit anderer
// Vorlage, Anzahl oder anderen Datensätzen passt nicht dazu und wird abgelehnt.
func printTarget(r *http.Request, to string) string {
	_ = r.ParseForm()
	v := url.Values{}
	add := func(kind string, from url.Values) {
		for k, list := range from {
			switch k {
			case "job", "ziel", "gedruckt", handWindow, handSeen, handStep, handOpen, "_once", printRawParam, printStandParam, printBackParam:
				continue
			}
			for _, x := range list {
				if x != "" {
					v.Add(kind+k, x)
				}
			}
		}
	}
	add("q:", r.URL.Query())
	add("f:", r.PostForm)
	sum := sha256.Sum256([]byte(v.Encode()))
	return r.URL.Path + "|" + to + "|" + hex.EncodeToString(sum[:12])
}

type printEntry struct {
	owner, state, target, msg string
	path                      string // Zeile, wie sie gelesen wurde (mit at: nur diesen Stand ändern)
	at                        time.Time
	held                      bool // DYMO: Die Reservierung des Fensters gilt noch
}

// printLook liest den Stand einer Kennung; nil = nicht angemeldet.
func (h *Handler) printLook(ctx context.Context, job string) (*printEntry, error) {
	var owner, path string
	var at time.Time
	var secs float64
	err := h.db.QueryRow(ctx, `SELECT COALESCE(user_id::text, ''), path, created_at, EXTRACT(EPOCH FROM (NOW() - created_at))::float8 FROM request_once WHERE token = $1::uuid`,
		job).Scan(&owner, &path, &at, &secs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	head, msg, _ := strings.Cut(path, "\n")
	rest, ok := strings.CutPrefix(head, printJobPrefix)
	if !ok {
		return &printEntry{owner: owner, state: printStateBad}, nil
	}
	state, target, _ := strings.Cut(rest, ":")
	if state == printStateRun && secs > printLostAge.Seconds() {
		state = printStateLost
	}
	if _, ok := parsePrintHand(msg); state == printStateReady && !ok {
		state = printStateLost
	}
	return &printEntry{owner: owner, state: state, target: target, msg: msg, path: path, at: at, held: secs < printHandAge.Seconds()}, nil
}

// printTicket: eine angemeldete Kennung. path ist genau diese Anmeldung (mit eigener Nummer): Ergebnis und Freigabe gelten
// nur für sie – wer inzwischen abgelöst wurde, ändert nichts mehr.
type printTicket struct{ job, target, path string }

func newPrintTicket(job, target string) printTicket {
	return printTicket{job, target, printJobPrefix + printStateRun + ":" + target + "\n" + newPrintJob()}
}

// done: Zeile nach dem Abschluss.
func (t printTicket) done(state, msg string) string {
	return printJobPrefix + state + ":" + t.target + "\n" + msg
}

// printClaim meldet die Kennung an. Zustand neu: jetzt ausführen; sonst der Stand des ersten Auftrags samt Text.
func (h *Handler) printClaim(ctx context.Context, job, userID, target string) (*printEntry, printTicket, error) {
	t := newPrintTicket(job, target)
	if h.db == nil {
		return nil, t, errors.New("keine Datenbank")
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, NULLIF($2, '')::uuid, $3) ON CONFLICT (token) DO NOTHING`, job, userID, t.path)
	if err != nil {
		return nil, t, err
	}
	if tag.RowsAffected() == 1 {
		return &printEntry{state: printStateNew}, t, nil
	}
	e, err := h.printLook(ctx, job)
	switch {
	case err != nil:
		return nil, t, err
	case e == nil: // gerade wieder freigegeben: der erste Versuch ist gescheitert, bevor etwas gesendet wurde
		e = &printEntry{state: printStateRun}
	case strings.EqualFold(e.owner, userID) && e.state == printStateDrop:
		e = &printEntry{state: printStateBad, msg: msgPrintDropped}
	case !strings.EqualFold(e.owner, userID) || e.target != target:
		e = &printEntry{state: printStateBad}
	}
	return e, t, nil
}

// PrintStateWeb: GET /druck/stand?job=… – was aus dem eigenen Druckauftrag geworden ist. Danach fragt die Vorschau, wenn
// keine Antwort kam; gesendet wird dabei nie etwas.
func (h *Handler) PrintStateWeb(w http.ResponseWriter, r *http.Request) {
	lang, job := h.requestLang(r), printJobOf(r)
	w.Header().Set("Cache-Control", "no-store")
	if job == "" || h.db == nil {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	e, err := h.printLook(r.Context(), job)
	switch {
	case err != nil:
		componentLog("druck").Error().Err(err).Msg("stand des druckauftrags")
		writeGlobalBoardError(w, http.StatusServiceUnavailable, tr(lang, "Der Stand konnte gerade nicht gelesen werden."))
		return
	case e == nil:
		e = &printEntry{state: printStateNew}
	case !strings.EqualFold(e.owner, getUser(r).ID):
		e = &printEntry{state: printStateBad}
	}
	out := map[string]any{"state": e.state, "message": e.msg}
	switch e.state {
	case printStateReady:
		p, _ := parsePrintHand(e.msg)
		out = p.answer(e.held && !strings.EqualFold(p.who, r.FormValue(handWindow)))
	case printStateDrop:
		out["message"] = tr(lang, msgPrintDropped)
	case printStateRun:
		out["message"] = tr(lang, msgPrintRunning)
	case printStateLost:
		out["message"] = tr(lang, msgPrintLost)
	case printStateBad:
		out["message"] = tr(lang, msgPrintForeign)
	}
	writeJSON(w, http.StatusOK, out)
}

// PrintDropWeb: POST /druck/verwerfen – meldet eine Kennung, die nicht angekommen ist, als verbraucht an und nennt den Stand.
// Ist der Auftrag doch schon da, bleibt er, wie er ist; ein verspäteter wird abgelehnt (printClaim).
func (h *Handler) PrintDropWeb(w http.ResponseWriter, r *http.Request) {
	if job := printJobOf(r); job != "" && h.db != nil {
		if _, err := h.db.Exec(r.Context(), `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, NULLIF($2, '')::uuid, $3) ON CONFLICT (token) DO NOTHING`,
			job, getUser(r).ID, printTicket{}.done(printStateDrop, "")); err != nil {
			componentLog("druck").Error().Err(err).Msg("druckauftrag verwerfen")
			printFail(w, http.StatusServiceUnavailable, printStateWait, tr(h.requestLang(r), "Der Stand konnte gerade nicht gelesen werden."))
			return
		}
	}
	h.PrintStateWeb(w, r)
}

// printFail: Ablehnung oder Fehler samt Zustand – daran erkennt die Seite, ob etwas gesendet sein kann.
func printFail(w http.ResponseWriter, status int, state, msg string) {
	writeJSON(w, status, map[string]any{"success": false, "state": state, "error": msg})
}

type printExec interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// printSettleIn hält das Ergebnis in derselben Transaktion fest wie die Ablage selbst.
func printSettleIn(ctx context.Context, q printExec, t printTicket, state, msg string) error {
	tag, err := q.Exec(ctx, `UPDATE request_once SET path = $2 WHERE token = $1::uuid AND path = $3`, t.job, t.done(state, msg), t.path)
	if err == nil && tag.RowsAffected() != 1 {
		err = errors.New("kennung des druckauftrags fehlt oder gehört einem anderen versuch")
	}
	return err
}

// printDepositClaim meldet eine Ablage aus der Vorschau an. Das Ergebnis steht in derselben Transaktion wie die Ablage
// (printDepositIn): Ein „lauf“, an dem niemand mehr arbeitet, wurde also nicht abgelegt und wird übernommen.
func (h *Handler) printDepositClaim(ctx context.Context, r *http.Request) (t printTicket, state string, err error) {
	e, t, err := h.printClaim(ctx, printJobOf(r), getUser(r).ID, printTarget(r, "ablage"))
	if err != nil || e.state != printStateLost {
		if e != nil {
			state = e.state
		}
		return t, state, err
	}
	tag, err := h.db.Exec(ctx, `UPDATE request_once SET path = $2, created_at = NOW() WHERE token = $1::uuid AND path = $3 AND created_at = $4`, t.job, t.path, e.path, e.at)
	if err != nil {
		return t, "", err
	}
	if tag.RowsAffected() == 1 {
		return t, printStateNew, nil
	}
	return t, printStateRun, nil
}

// printDepositIn vermerkt die Ablage in ihrer Transaktion; der Text ist die eigene Anmeldung (printDeposited).
func printDepositIn(ctx context.Context, q printExec, t printTicket) error {
	return printSettleIn(ctx, q, t, printStateOK, t.path)
}

// printDeposited: Hat die eigene Ablage gegolten, obwohl der Commit einen Fehler gemeldet hat? Gefragt wird über eine
// andere Verbindung; die Zeilensperre wartet, bis die alte Transaktion wirklich zu Ende ist. sure=false: nicht zu klären.
func (h *Handler) printDeposited(t printTicket) (done, sure bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var path string
	err := h.db.QueryRow(ctx, `SELECT path FROM request_once WHERE token = $1::uuid FOR UPDATE`, t.job).Scan(&path)
	return err == nil && path == t.done(printStateOK, t.path), err == nil || errors.Is(err, pgx.ErrNoRows)
}

// depositAnswer: Meldung zu einer Ablage, die nicht (noch einmal) läuft; ok = sie ist schon fertig.
func depositAnswer(state string) (msg string, ok bool) {
	switch state {
	case printStateOK:
		return msgDepositDone, true
	case printStateRun:
		return msgDepositRunning, false
	}
	return msgPrintForeign, false
}

// printSettle hält das Ergebnis fest; printStateNew gibt die Kennung wieder frei (es wurde nichts gesendet).
func (h *Handler) printSettle(t printTicket, state, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if state == printStateNew {
		_, err = h.db.Exec(ctx, `DELETE FROM request_once WHERE token = $1::uuid AND path = $2`, t.job, t.path)
	} else {
		err = printSettleIn(ctx, h.db, t, state, msg)
	}
	if err != nil {
		componentLog("druck").Warn().Err(err).Msg("ergebnis des druckauftrags nicht festgehalten")
	}
}

// ── Senden an einen Drucker des PDH ──────────────────────────

// printReject: abgelehnt, bevor etwas gesendet wurde – dieselbe Kennung darf es noch einmal versuchen.
type printReject struct {
	Status int
	Msg    string
	State  string // "" = frei
}

func (e printReject) Error() string { return e.Msg }

// printOut: Ergebnis eines Auftrags. hand > 0: Der Browser druckt so viele Etiketten selbst (DYMO); der Auftrag ist damit
// nur bereitgestellt.
type printOut struct {
	msg   string
	extra map[string]any
	hand  int
}

// printOnce führt run für die Kennung der Anfrage genau einmal aus und antwortet als JSON; ein Fehler, der kein
// printReject ist, gilt als „vielleicht teilweise gesendet“. Nur ein bereitgestellter Auftrag läuft bei einer Wiederholung
// noch einmal (again): Er liefert dem Browser dieselben Etiketten, gesendet hat der Server dabei nichts.
func (h *Handler) printOnce(w http.ResponseWriter, r *http.Request, target string, run func(ctx context.Context, again bool) (printOut, error)) {
	lang := h.requestLang(r)
	w.Header().Set("Cache-Control", "no-store")
	job := printJobOf(r)
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	target = printTarget(r, target)
	// Ab hier zu Ende führen, auch wenn der Browser die Verbindung abbricht: sonst bliebe unklar, was gedruckt wurde.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), printRunLimit)
	defer cancel()
	e, ticket, err := h.printClaim(ctx, job, getUser(r).ID, target)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		printFail(w, http.StatusServiceUnavailable, printStateFree, tr(lang, msgPrintNoDB))
		return
	}
	switch e.state {
	case printStateNew:
	case printStateReady:
		h.printHandOut(ctx, w, r, job, e, func() (printOut, error) { return run(ctx, true) })
		return
	case printStateOK:
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": printStateOK, "repeat": true, "message": e.msg})
		return
	case printStateErr:
		printFail(w, http.StatusBadGateway, printStateErr, e.msg)
		return
	case printStateRun:
		printFail(w, http.StatusConflict, printStateRun, tr(lang, msgPrintRunning))
		return
	case printStateLost:
		printFail(w, http.StatusConflict, printStateLost, tr(lang, msgPrintLost))
		return
	default:
		printFail(w, http.StatusConflict, printStateBad, tr(lang, cmp.Or(e.msg, msgPrintForeign)))
		return
	}
	settled := false
	defer func() {
		if !settled { // Absturz mitten im Auftrag: Zustand „lauf“ bleibt stehen, nie noch einmal senden
			componentLog("druck").Error().Str("ziel", target).Msg("druckauftrag abgebrochen")
		}
	}()
	out, err := run(ctx, false)
	settled = true
	var rej printReject
	switch {
	case errors.As(err, &rej):
		h.printSettle(ticket, printStateNew, "")
		printFail(w, rej.Status, cmp.Or(rej.State, printStateFree), tr(lang, rej.Msg))
	case err != nil:
		msg := err.Error() + " " + tr(lang, "Bitte am Drucker nachsehen, bevor du es noch einmal versuchst.")
		h.printSettle(ticket, printStateErr, msg)
		printFail(w, http.StatusBadGateway, printStateErr, msg)
	case out.hand > 0:
		hand := printHand{total: out.hand, who: handParam(r, handWindow)}
		h.printSettle(ticket, printStateReady, hand.String())
		writeHand(w, hand, out)
	default:
		h.printSettle(ticket, printStateOK, out.msg)
		answer := map[string]any{"success": true, "state": printStateOK, "message": out.msg}
		for k, v := range out.extra {
			answer[k] = v
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

// printFile liefert eine Datei zum Speichern. Eine wiederholte Kennung bekommt sie noch einmal, aber ohne neuen Vermerk.
func (h *Handler) printFile(w http.ResponseWriter, r *http.Request, name string, make func() ([]byte, error), done func()) {
	lang, job, target := h.requestLang(r), printJobOf(r), printTarget(r, printTargetFile)
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	e, ticket, err := h.printClaim(r.Context(), job, getUser(r).ID, target)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		printFail(w, http.StatusServiceUnavailable, printStateFree, tr(lang, msgPrintNoDB))
		return
	}
	if e.state == printStateBad {
		printFail(w, http.StatusConflict, printStateBad, tr(lang, cmp.Or(e.msg, msgPrintForeign)))
		return
	}
	data, err := make()
	if err != nil {
		status, msg := http.StatusInternalServerError, "Der Ausdruck konnte nicht erzeugt werden."
		if rej := (printReject{}); errors.As(err, &rej) {
			status, msg = rej.Status, rej.Msg
		} else {
			componentLog("druck").Error().Err(err).Msg("pdf zum speichern")
		}
		if e.state == printStateNew {
			h.printSettle(ticket, printStateNew, "")
		}
		printFail(w, status, printStateFree, tr(lang, msg))
		return
	}
	if e.state == printStateNew {
		done()
		h.printSettle(ticket, printStateOK, "")
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// printTouch: „zuletzt gedruckt“ am Drucker.
func (h *Handler) printTouch(ctx context.Context, printerID string) {
	_, _ = h.db.Exec(ctx, `UPDATE printers SET last_print_at = NOW() WHERE id::text = $1`, printerID)
}
