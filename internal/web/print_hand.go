package web

// Übergabe von Etiketten an DYMO Connect: Der Browser druckt, das PDH führt Buch. Ein bereitgestellter Auftrag gehört immer
// genau einem Fenster; seine Reservierung läuft ab, wenn es sich nicht mehr meldet. Vor jedem Etikett holt es sich die
// Zusage („weiter“): Sie nennt, wie viele gedruckt sind, vermerkt das nächste als begonnen und verlängert die Reservierung.
// Bleibt ein Etikett begonnen, weiß niemand, ob es gedruckt wurde – dann entscheidet die Person am Drucker, nie das PDH.
// Jede Änderung setzt genau den gelesenen Stand voraus: Der Zähler geht nur aufwärts, zwei Fenster kommen sich nie zuvor.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	handWindow = "hand_fenster" // Kennung des Fensters, das fragt
	handHolder = "hand_wer"     // Fenster, auf dessen Stand sich „gedruckt“ bezieht
	handStep   = "hand_was"     // "" = Etiketten holen, sonst handNext oder handFree
	handOpen   = "hand_offen"   // mit handFree: beim nächsten Etikett ist unklar, ob es gedruckt wurde

	handNext = "weiter"
	handFree = "frei"

	printHandAge = 2 * time.Minute // so lange gehört der Auftrag einem Fenster, das sich nicht meldet (Suche nach DYMO Connect und ein Etikett dauern kürzer)
)

const msgPrintElsewhere = "Dieser Auftrag wird gerade in einem anderen Fenster gedruckt."

// printHand: Stand der Übergabe, im Auftrag gespeichert als „n/m/Fenster/offen“.
type printHand struct {
	done, total int
	who         string
	open        bool // Etikett done+1 wurde begonnen
}

func (p printHand) String() string { return fmt.Sprintf("%d/%d/%s/%t", p.done, p.total, p.who, p.open) }

func parsePrintHand(msg string) (p printHand) {
	if f := strings.Split(msg, "/"); len(f) == 4 {
		_, _ = fmt.Sscan(f[0], &p.done)
		_, _ = fmt.Sscan(f[1], &p.total)
		p.who, p.open = f[2], f[3] == "true"
	}
	return p
}

// answer: der Stand für die Seite; busy = ein anderes Fenster druckt gerade.
func (p printHand) answer(busy bool) map[string]any {
	return map[string]any{"state": printStateReady, "message": "", "done": p.done, "total": p.total, "open": p.open, "wer": p.who, "busy": busy}
}

func handParam(r *http.Request, name string) string {
	if t := strings.ToLower(r.PostFormValue(name)); onceTokenRe.MatchString(t) {
		return t
	}
	return ""
}

func writeHand(w http.ResponseWriter, p printHand, out printOut) {
	answer := p.answer(false)
	answer["success"] = true
	for k, v := range out.extra {
		answer[k] = v
	}
	writeJSON(w, http.StatusOK, answer)
}

// handRead: der gespeicherte Stand, ergänzt um das, was das Fenster über gedruckte Etiketten weiß. Seine Angabe gilt nur
// zu dem Stand, den es kennt, und nur für das begonnene Etikett. ok=false: Die Antwort ist schon geschrieben.
func handRead(w http.ResponseWriter, r *http.Request, lang string, e *printEntry) (p printHand, ok bool) {
	p = parsePrintHand(e.msg)
	refuse := func(busy bool, msg string) {
		a := p.answer(busy)
		a["success"], a["error"] = false, msg
		writeJSON(w, http.StatusConflict, a)
	}
	if e.held && p.who != handParam(r, handWindow) {
		refuse(true, tr(lang, msgPrintElsewhere))
		return p, false
	}
	n := clampInt(r.PostFormValue("gedruckt"), -1, -1, p.total)
	switch {
	case handParam(r, handHolder) == p.who && (n == p.done || p.open && n == p.done+1):
		p.done, p.open = n, false
	case p.open || r.PostFormValue(handStep) != "":
		refuse(false, "")
		return p, false
	}
	p.who = handParam(r, handWindow)
	return p, true
}

// printHandMove schreibt den neuen Stand, wenn der gelesene noch gilt; free gibt die Reservierung frei.
func (h *Handler) printHandMove(ctx context.Context, w http.ResponseWriter, job string, e *printEntry, state, msg string, free bool) bool {
	age := 0.0
	if free {
		age = printHandAge.Seconds()
	}
	tag, err := h.db.Exec(ctx, `UPDATE request_once SET path = $2, created_at = NOW() - make_interval(secs => $5) WHERE token = $1::uuid AND path = $3 AND created_at = $4`,
		job, printTicket{target: e.target}.done(state, msg), e.path, e.at, age)
	if err == nil && tag.RowsAffected() == 1 {
		return true
	}
	if err != nil {
		componentLog("druck").Warn().Err(err).Msg("übergabe der etiketten nicht festgehalten")
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{"success": false, "state": printStateWait})
	return false
}

// printHandOut gibt die Etiketten eines bereitgestellten Auftrags noch einmal heraus.
func (h *Handler) printHandOut(ctx context.Context, w http.ResponseWriter, r *http.Request, job string, e *printEntry, labels func() (printOut, error)) {
	lang := h.requestLang(r)
	p, ok := handRead(w, r, lang, e)
	if !ok {
		return
	}
	out, err := labels()
	if err != nil {
		state, msg := printStateErr, tr(lang, err.Error())
		if rej := (printReject{}); errors.As(err, &rej) && rej.State == printStateStale {
			state, msg = printStateStale, tr(lang, "%d von %d Etiketten sind schon gedruckt.", p.done, p.total)+" "+msg
		}
		printFail(w, http.StatusConflict, state, msg)
		return
	}
	if h.printHandMove(ctx, w, job, e, printStateReady, p.String(), false) {
		writeHand(w, p, out)
	}
}

// printHandStep: Rückmeldung des Fensters („weiter“ oder „frei“) mit der Zahl der gedruckten Etiketten. Mit dem letzten
// gilt der Auftrag als gedruckt; used läuft dann genau einmal.
func (h *Handler) printHandStep(w http.ResponseWriter, r *http.Request, to, name string, used func()) {
	lang, job, target, ctx := h.requestLang(r), printJobOf(r), printTarget(r, to), r.Context()
	if job == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, msgPrintNoJob))
		return
	}
	e, err := h.printLook(ctx, job)
	switch {
	case err != nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"success": false, "state": printStateWait})
		return
	case e == nil || !strings.EqualFold(e.owner, getUser(r).ID) || e.target != target || e.state != printStateReady && e.state != printStateOK:
		printFail(w, http.StatusConflict, printStateBad, tr(lang, msgPrintForeign))
		return
	case e.state == printStateOK:
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": printStateOK, "repeat": true, "message": e.msg})
		return
	}
	p, ok := handRead(w, r, lang, e)
	if !ok {
		return
	}
	if p.done == p.total {
		msg := tr(lang, "%d Etikett(en) an „%s“ gesendet", p.total, name)
		if h.printHandMove(ctx, w, job, e, printStateOK, msg, false) {
			used()
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": printStateOK, "message": msg})
		}
		return
	}
	free := r.PostFormValue(handStep) == handFree
	p.open = !free || r.PostFormValue(handOpen) != ""
	if h.printHandMove(ctx, w, job, e, printStateReady, p.String(), free) {
		writeHand(w, p, printOut{})
	}
}
