package web

// Druckaufträge (Druckvorschau): Ein Weg, der druckt oder eine PDF erzeugt, läuft zuerst als Vorschau und wirkt erst nach
// der Bestätigung. Den Zustand trägt printRun im Kontext der Anfrage; was erst beim Drucken gilt (Verwendungsvermerk,
// Original ausgegeben), hängt an printDone. Gesendet wird genau einmal: Jeder Auftrag hat eine Kennung, angemeldet in
// request_once unter „druck:<Zustand>:<Ziel>“. Dieselbe Kennung sendet nie ein zweites Mal, sie nennt das Ergebnis.

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// printChoice: ein Auswahlfeld der Vorschau (Vorlage, Format); die Wahl steht als Param in der Adresse.
type printChoice struct {
	Param, Label, Value string
	Options             []KindOption
}

// printDeposit: Zusatzknopf „ablegen“ (Labor, nachträgliches Inventurprotokoll); Action nimmt ein POST mit „job“.
type printDeposit struct{ Action, Label string }

// printLink: zusätzlicher Link der Vorschau (dieselben Protokolle einzeln als ZIP).
type printLink struct{ URL, Label string }

type printRun struct {
	confirmed bool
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
	case run.confirmed:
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
	printJobPrefix = "druck:"
	printStateNew  = "neu"
	printStateRun  = "lauf"
	printStateOK   = "ok"
	printStateErr  = "fehler"
	printStateBad  = "fremd" // Kennung gehört zu etwas anderem
)

const (
	msgPrintNoJob   = "Bitte zuerst die Vorschau öffnen und dort drucken."
	msgPrintRunning = "Dieser Druckauftrag wurde schon abgeschickt. Bitte am Drucker nachsehen, bevor du noch einmal druckst."
	msgPrintForeign = "Dieser Druckauftrag gehört zu einem anderen Ausdruck. Bitte die Vorschau neu öffnen."
	msgPrintNoDB    = "Der Druckauftrag konnte gerade nicht angemeldet werden. Es wurde nichts gedruckt."
)

func newPrintJob() string { return uuid.NewString() }

func printJobOf(r *http.Request) string {
	if t := strings.ToLower(strings.TrimSpace(r.FormValue("job"))); onceTokenRe.MatchString(t) {
		return t
	}
	return ""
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
	var owner, path string
	err = h.db.QueryRow(ctx, `SELECT COALESCE(user_id::text, ''), path FROM request_once WHERE token = $1::uuid`, job).Scan(&owner, &path)
	if errors.Is(err, pgx.ErrNoRows) { // gerade wieder freigegeben: der erste Versuch ist gescheitert, bevor etwas gesendet wurde
		return printStateBad, "", nil
	}
	if err != nil {
		return "", "", err
	}
	head, msg, _ := strings.Cut(path, "\n")
	rest, ok := strings.CutPrefix(head, printJobPrefix)
	state, was, _ := strings.Cut(rest, ":")
	if !ok || !strings.EqualFold(owner, userID) || was != target {
		return printStateBad, "", nil
	}
	return state, msg, nil
}

// printSettle hält das Ergebnis fest; printStateNew gibt die Kennung wieder frei (es wurde nichts gesendet).
func (h *Handler) printSettle(job, target, state, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if state == printStateNew {
		_, err = h.db.Exec(ctx, `DELETE FROM request_once WHERE token = $1::uuid`, job)
	} else {
		_, err = h.db.Exec(ctx, `UPDATE request_once SET path = $2 WHERE token = $1::uuid`, job, printJobPrefix+state+":"+target+"\n"+msg)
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

// printOnce führt run für die Kennung der Anfrage genau einmal aus und antwortet als JSON. run liefert die Meldung und
// weitere Antwortfelder; ein Fehler, der kein printReject ist, gilt als „vielleicht teilweise gesendet“.
func (h *Handler) printOnce(w http.ResponseWriter, r *http.Request, target string, run func(ctx context.Context) (string, map[string]any, error)) {
	lang := h.requestLang(r)
	w.Header().Set("Cache-Control", "no-store")
	job := printJobOf(r)
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	target = r.URL.Path + "|" + target
	// Ab hier zu Ende führen, auch wenn der Browser die Verbindung abbricht: sonst bliebe unklar, was gedruckt wurde.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	state, msg, err := h.printClaim(ctx, job, getUser(r).ID, target)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		writeGlobalBoardError(w, http.StatusServiceUnavailable, tr(lang, msgPrintNoDB))
		return
	}
	switch state {
	case printStateNew:
	case printStateOK:
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "repeat": true, "message": msg})
		return
	case printStateErr:
		writeGlobalBoardError(w, http.StatusBadGateway, msg)
		return
	case printStateRun:
		writeGlobalBoardError(w, http.StatusConflict, tr(lang, msgPrintRunning))
		return
	default:
		writeGlobalBoardError(w, http.StatusConflict, tr(lang, msgPrintForeign))
		return
	}
	settled := false
	defer func() {
		if !settled { // Absturz mitten im Auftrag: Zustand „lauf“ bleibt stehen, nie noch einmal senden
			componentLog("druck").Error().Str("ziel", target).Msg("druckauftrag abgebrochen")
		}
	}()
	msg, extra, err := run(ctx)
	settled = true
	var rej printReject
	switch {
	case errors.As(err, &rej):
		h.printSettle(job, target, printStateNew, "")
		writeGlobalBoardError(w, rej.Status, tr(lang, rej.Msg))
	case err != nil:
		msg = err.Error() + " " + tr(lang, "Bitte am Drucker nachsehen, bevor du es noch einmal versuchst.")
		h.printSettle(job, target, printStateErr, msg)
		writeGlobalBoardError(w, http.StatusBadGateway, msg)
	default:
		h.printSettle(job, target, printStateOK, msg)
		out := map[string]any{"success": true, "message": msg}
		for k, v := range extra {
			out[k] = v
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// printFile liefert eine Datei zum Speichern. Eine wiederholte Kennung bekommt sie noch einmal, aber ohne neuen Vermerk.
func (h *Handler) printFile(w http.ResponseWriter, r *http.Request, name string, make func() ([]byte, error), done func()) {
	lang, job, target := h.requestLang(r), printJobOf(r), r.URL.Path+"|"+printTargetFile
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	state, _, err := h.printClaim(r.Context(), job, getUser(r).ID, target)
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("druckauftrag anmelden")
		writeGlobalBoardError(w, http.StatusServiceUnavailable, tr(lang, msgPrintNoDB))
		return
	}
	if state == printStateBad {
		writeGlobalBoardError(w, http.StatusConflict, tr(lang, msgPrintForeign))
		return
	}
	data, err := make()
	if err != nil {
		componentLog("druck").Error().Err(err).Msg("pdf zum speichern")
		if state == printStateNew {
			h.printSettle(job, target, printStateNew, "")
		}
		writeGlobalBoardError(w, http.StatusInternalServerError, tr(lang, "Der Ausdruck konnte nicht erzeugt werden."))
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
