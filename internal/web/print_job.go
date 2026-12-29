package web

// Druckaufträge (Druckvorschau): Ein Weg, der druckt oder eine PDF erzeugt, läuft zuerst als Vorschau und wirkt erst nach
// der Bestätigung. Den Zustand trägt printRun im Kontext der Anfrage; was erst beim Drucken gilt (Verwendungsvermerk,
// Original ausgegeben), hängt an printDone. Gesendet wird genau einmal: Jeder Auftrag hat eine Kennung, angemeldet in
// request_once unter „druck:<Zustand>:<Ziel>“; das Ziel nennt Weg, Drucker und die Prüfsumme der Auswahl. Dieselbe
// Kennung sendet nie ein zweites Mal und nie etwas anderes, sie nennt das Ergebnis. Bei DYMO druckt der Browser: Der
// Auftrag ist dann nur bereitgestellt („bereit“, n von m) und gilt erst mit der Rückmeldung als gedruckt.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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
type printDeposit struct{ Action, Label, Stand string }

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
	printStateReady = "bereit" // an den Browser übergeben, der es an DYMO Connect weitergibt; Text „n/m“
	printStateOK    = "ok"
	printStateErr   = "fehler"
	// nur in Antworten
	printStateBad   = "fremd"    // Kennung gehört zu etwas anderem
	printStateLost  = "unklar"   // „lauf“, aber der Server arbeitet nicht mehr daran (Neustart mitten im Auftrag)
	printStateFree  = "frei"     // abgelehnt, es wurde nichts gesendet
	printStateStale = "veraltet" // die gezeigte Vorschau gilt nicht mehr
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
			case "job", "ziel", "gedruckt", "_once", printRawParam, printStandParam, printBackParam:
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

type printEntry struct{ owner, state, target, msg string }

// printLook liest den Stand einer Kennung; nil = nicht angemeldet.
func (h *Handler) printLook(ctx context.Context, job string) (*printEntry, error) {
	var owner, path string
	var old bool
	err := h.db.QueryRow(ctx, `SELECT COALESCE(user_id::text, ''), path, created_at < NOW() - make_interval(secs => $2) FROM request_once WHERE token = $1::uuid`,
		job, printLostAge.Seconds()).Scan(&owner, &path, &old)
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
	if state == printStateRun && old {
		state = printStateLost
	}
	return &printEntry{owner: owner, state: state, target: target, msg: msg}, nil
}

// printClaim meldet die Kennung an. Zustand neu: jetzt ausführen; sonst der Stand des ersten Auftrags samt Text.
func (h *Handler) printClaim(ctx context.Context, job, userID, target string) (state, msg string, err error) {
	if h.db == nil {
		return "", "", errors.New("keine Datenbank")
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, NULLIF($2, '')::uuid, $3) ON CONFLICT (token) DO NOTHING`,
		job, userID, printJobPrefix+printStateRun+":"+target)
	if err != nil {
		return "", "", err
	}
	if tag.RowsAffected() == 1 {
		return printStateNew, "", nil
	}
	e, err := h.printLook(ctx, job)
	if err != nil {
		return "", "", err
	}
	if e == nil { // gerade wieder freigegeben: der erste Versuch ist gescheitert, bevor etwas gesendet wurde
		return printStateRun, "", nil
	}
	if !strings.EqualFold(e.owner, userID) || e.target != target {
		return printStateBad, "", nil
	}
	return e.state, e.msg, nil
}

// printHanded: „n/m“ eines bereitgestellten Auftrags.
func printHanded(msg string) (done, total int) {
	a, b, _ := strings.Cut(msg, "/")
	done, _ = strconv.Atoi(a)
	total, _ = strconv.Atoi(b)
	return done, total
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
		out["done"], out["total"] = printHanded(e.msg)
		out["message"] = ""
	case printStateRun:
		out["message"] = tr(lang, msgPrintRunning)
	case printStateLost:
		out["message"] = tr(lang, msgPrintLost)
	case printStateBad:
		out["message"] = tr(lang, msgPrintForeign)
	}
	writeJSON(w, http.StatusOK, out)
}

// printFail: Ablehnung oder Fehler samt Zustand – daran erkennt die Seite, ob etwas gesendet sein kann.
func printFail(w http.ResponseWriter, status int, state, msg string) {
	writeJSON(w, status, map[string]any{"success": false, "state": state, "error": msg})
}

type printExec interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// printSettleIn hält das Ergebnis in derselben Transaktion fest wie die Ablage selbst.
func printSettleIn(ctx context.Context, q printExec, job, target, state, msg string) error {
	tag, err := q.Exec(ctx, `UPDATE request_once SET path = $2 WHERE token = $1::uuid`, job, printJobPrefix+state+":"+target+"\n"+msg)
	if err == nil && tag.RowsAffected() != 1 {
		err = errors.New("kennung des druckauftrags fehlt")
	}
	return err
}

// printDepositClaim meldet eine Ablage aus der Vorschau an. Das Ergebnis steht in derselben Transaktion wie die Ablage:
// Ein „lauf“, an dem niemand mehr arbeitet, wurde also nicht abgelegt und wird übernommen.
func (h *Handler) printDepositClaim(ctx context.Context, r *http.Request) (job, target, state string, err error) {
	job, target = printJobOf(r), printTarget(r, "ablage")
	state, _, err = h.printClaim(ctx, job, getUser(r).ID, target)
	if err != nil || state != printStateLost {
		return job, target, state, err
	}
	tag, err := h.db.Exec(ctx, `UPDATE request_once SET created_at = NOW() WHERE token = $1::uuid AND path = $2 AND created_at < NOW() - make_interval(secs => $3)`,
		job, printJobPrefix+printStateRun+":"+target, printLostAge.Seconds())
	if err != nil {
		return job, target, "", err
	}
	if state = printStateRun; tag.RowsAffected() == 1 {
		state = printStateNew
	}
	return job, target, state, nil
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
func (h *Handler) printSettle(job, target, state, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if state == printStateNew {
		_, err = h.db.Exec(ctx, `DELETE FROM request_once WHERE token = $1::uuid`, job)
	} else {
		err = printSettleIn(ctx, h.db, job, target, state, msg)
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
	state, msg, err := h.printClaim(ctx, job, getUser(r).ID, target)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		printFail(w, http.StatusServiceUnavailable, printStateFree, tr(lang, msgPrintNoDB))
		return
	}
	switch state {
	case printStateNew:
	case printStateReady:
		out, err := run(ctx, true)
		if err != nil {
			printFail(w, http.StatusConflict, printStateErr, tr(lang, err.Error()))
			return
		}
		done, total := printHanded(msg)
		writeHanded(w, out, done, total)
		return
	case printStateOK:
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": printStateOK, "repeat": true, "message": msg})
		return
	case printStateErr:
		printFail(w, http.StatusBadGateway, printStateErr, msg)
		return
	case printStateRun:
		printFail(w, http.StatusConflict, printStateRun, tr(lang, msgPrintRunning))
		return
	case printStateLost:
		printFail(w, http.StatusConflict, printStateLost, tr(lang, msgPrintLost))
		return
	default:
		printFail(w, http.StatusConflict, printStateBad, tr(lang, msgPrintForeign))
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
		h.printSettle(job, target, printStateNew, "")
		printFail(w, rej.Status, printStateFree, tr(lang, rej.Msg))
	case err != nil:
		msg = err.Error() + " " + tr(lang, "Bitte am Drucker nachsehen, bevor du es noch einmal versuchst.")
		h.printSettle(job, target, printStateErr, msg)
		printFail(w, http.StatusBadGateway, printStateErr, msg)
	case out.hand > 0:
		h.printSettle(job, target, printStateReady, fmt.Sprintf("0/%d", out.hand))
		writeHanded(w, out, 0, out.hand)
	default:
		h.printSettle(job, target, printStateOK, out.msg)
		answer := map[string]any{"success": true, "state": printStateOK, "message": out.msg}
		for k, v := range out.extra {
			answer[k] = v
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

// writeHanded: bereitgestellte Etiketten samt Stand (n von m schon gedruckt).
func writeHanded(w http.ResponseWriter, out printOut, done, total int) {
	answer := map[string]any{"success": true, "state": printStateReady, "message": out.msg, "done": done, "total": total}
	for k, v := range out.extra {
		answer[k] = v
	}
	writeJSON(w, http.StatusOK, answer)
}

// printHandover: Rückmeldung des Browsers, wie viele Etiketten DYMO Connect angenommen hat („gedruckt“). Erst mit dem
// letzten gilt der Auftrag als gedruckt; used läuft dann genau einmal.
func (h *Handler) printHandover(w http.ResponseWriter, r *http.Request, to string, used func(total int) string) {
	lang, job, target, ctx := h.requestLang(r), printJobOf(r), printTarget(r, to), r.Context()
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	e, err := h.printLook(ctx, job)
	if err != nil {
		printFail(w, http.StatusServiceUnavailable, printStateReady, tr(lang, "Der Stand konnte gerade nicht gelesen werden."))
		return
	}
	if e == nil || !strings.EqualFold(e.owner, getUser(r).ID) || e.target != target || !slices.Contains([]string{printStateReady, printStateOK}, e.state) {
		printFail(w, http.StatusConflict, printStateBad, tr(lang, msgPrintForeign))
		return
	}
	if e.state == printStateOK {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": printStateOK, "repeat": true, "message": e.msg})
		return
	}
	done, total := printHanded(e.msg)
	n := min(max(clampInt(r.PostFormValue("gedruckt"), 0, 0, total), done), total)
	msg, state := fmt.Sprintf("%d/%d", n, total), printStateReady
	if n == total {
		state, msg = printStateOK, tr(lang, "%d Etikett(en) gedruckt", total)
	}
	tag, err := h.db.Exec(ctx, `UPDATE request_once SET path = $2 WHERE token = $1::uuid AND starts_with(path, $3)`,
		job, printJobPrefix+state+":"+target+"\n"+msg, printJobPrefix+printStateReady+":")
	if err != nil {
		componentLog("druck").Warn().Err(err).Msg("übergabe der etiketten nicht festgehalten")
		printFail(w, http.StatusServiceUnavailable, printStateReady, tr(lang, "Der Stand konnte gerade nicht gespeichert werden."))
		return
	}
	if state == printStateOK && tag.RowsAffected() == 1 {
		if m := used(total); m != "" {
			msg = m
			h.printSettle(job, target, printStateOK, m)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": state, "done": n, "total": total, "message": msg})
}

// printFile liefert eine Datei zum Speichern. Eine wiederholte Kennung bekommt sie noch einmal, aber ohne neuen Vermerk.
func (h *Handler) printFile(w http.ResponseWriter, r *http.Request, name string, make func() ([]byte, error), done func()) {
	lang, job, target := h.requestLang(r), printJobOf(r), printTarget(r, printTargetFile)
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	state, _, err := h.printClaim(r.Context(), job, getUser(r).ID, target)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		printFail(w, http.StatusServiceUnavailable, printStateFree, tr(lang, msgPrintNoDB))
		return
	}
	if state == printStateBad {
		printFail(w, http.StatusConflict, printStateBad, tr(lang, msgPrintForeign))
		return
	}
	data, err := make()
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("pdf zum speichern")
		if state == printStateNew {
			h.printSettle(job, target, printStateNew, "")
		}
		printFail(w, http.StatusInternalServerError, printStateFree, tr(lang, "Der Ausdruck konnte nicht erzeugt werden."))
		return
	}
	if state == printStateNew {
		done()
		h.printSettle(job, target, printStateOK, "")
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
