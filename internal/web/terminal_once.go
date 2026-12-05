package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Einmal-Kennung und JSON-Antwort für die Schreibwege des Terminal-Assistenten.
// Die allgemeine RequestOnceMiddleware antwortet auf ein Doppel mit einer Weiterleitung und weiß
// nicht, ob der erste Versuch noch läuft; hier wartet ein zweiter Aufruf auf den ersten.

type terminalOnceState string

const (
	onceNew     terminalOnceState = "new"
	onceDone    terminalOnceState = "done"
	onceBusy    terminalOnceState = "busy"
	onceUnclear terminalOnceState = "unclear"
)

// terminalOnceWait: so lange wartet ein zweiter Aufruf auf einen noch laufenden ersten (Variable für Tests).
var terminalOnceWait = 10 * time.Second

const (
	// terminalOnceStale: ein offener Eintrag, der älter ist, gilt als unklar.
	terminalOnceStale = 2 * time.Minute
	terminalOncePoll  = 250 * time.Millisecond
	terminalOnceOK    = ":ok"
)

var terminalOnceRe = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

// terminalOnceKey liest die Einmal-Kennung aus dem Formularfeld „once“ (nur Formularkörper).
func terminalOnceKey(r *http.Request) string {
	if r.PostForm == nil {
		if err := r.ParseForm(); err != nil {
			return ""
		}
	}
	v := r.PostForm.Get("once")
	if !terminalOnceRe.MatchString(v) {
		return ""
	}
	return v
}

// terminalOnceClaim trägt die Kennung ein oder wartet auf den Ausgang des ersten Versuchs.
func (h *Handler) terminalOnceClaim(ctx context.Context, uid, path, key string) (terminalOnceState, error) {
	if h.db == nil {
		return onceNew, nil
	}
	token := pageOnceToken("terminal", uid, key)
	deadline := time.Now().Add(terminalOnceWait)
	for {
		tag, err := h.db.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)
			ON CONFLICT (token) DO NOTHING`, token, onceUserArg(uid), path)
		if err != nil {
			return onceNew, err
		}
		if tag.RowsAffected() == 1 {
			return onceNew, nil
		}
		var got string
		var secs float64
		err = h.db.QueryRow(ctx, `SELECT path, EXTRACT(EPOCH FROM (NOW() - created_at))::float8 FROM request_once WHERE token = $1::uuid`, token).Scan(&got, &secs)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // erster Versuch gescheitert und gelöscht: erneut eintragen
		}
		if err != nil {
			return onceNew, err
		}
		age := time.Duration(secs * float64(time.Second))
		if strings.HasSuffix(got, terminalOnceOK) {
			return onceDone, nil
		}
		if age > terminalOnceStale {
			return onceUnclear, nil
		}
		if !time.Now().Before(deadline) {
			return onceBusy, nil
		}
		select {
		case <-ctx.Done():
			return onceNew, ctx.Err()
		case <-time.After(terminalOncePoll):
		}
	}
}

// terminalOnceSettle hält den Ausgang fest: Erfolg markiert den Eintrag, Misserfolg löscht ihn.
func (h *Handler) terminalOnceSettle(ctx context.Context, uid, path, key string, ok bool) {
	if h.db == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	token := pageOnceToken("terminal", uid, key)
	if ok {
		_, _ = h.db.Exec(ctx, `UPDATE request_once SET path = path || $2 WHERE token = $1::uuid`, token, terminalOnceOK)
		return
	}
	_, _ = h.db.Exec(ctx, `DELETE FROM request_once WHERE token = $1::uuid`, token)
}

// terminalWantsJSON: der Aufrufer (Assistent) will JSON statt Weiterleitung.
func terminalWantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

// terminalWizReply ist die Antwort der Schreibwege an den Assistenten.
type terminalWizReply struct {
	OK      bool   `json:"ok"`
	Again   bool   `json:"again,omitempty"`
	Unclear bool   `json:"unclear,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	Reload  bool   `json:"reload,omitempty"`
	Step    string `json:"step,omitempty"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

func terminalWizSend(w http.ResponseWriter, status int, rep terminalWizReply) {
	w.Header().Set("Cache-Control", "no-store")
	terminalJSON(w, status, rep)
}

// terminalWizOnce führt do genau einmal je Einmal-Kennung aus und antwortet als JSON.
func (h *Handler) terminalWizOnce(w http.ResponseWriter, r *http.Request, uid, doneMsg string, do func() (int, terminalWizReply)) {
	key := terminalOnceKey(r)
	if key == "" {
		status, rep := do()
		terminalWizSend(w, status, rep)
		return
	}
	path := r.URL.Path
	st, err := h.terminalOnceClaim(r.Context(), uid, path, key)
	if err != nil {
		terminalWizSend(w, http.StatusServiceUnavailable, terminalWizReply{Step: "pruefen", Error: "Das hat nicht geklappt – bitte nochmal versuchen."})
		return
	}
	switch st {
	case onceDone:
		terminalWizSend(w, http.StatusOK, terminalWizReply{OK: true, Again: true, Message: doneMsg})
	case onceUnclear:
		terminalWizSend(w, http.StatusOK, terminalWizReply{OK: true, Again: true, Unclear: true,
			Message: "Ob das angekommen ist, ist unklar – bitte in der Liste nachsehen."})
	case onceBusy:
		terminalWizSend(w, http.StatusConflict, terminalWizReply{Busy: true, Step: "pruefen",
			Error: "Wird noch gespeichert – bitte gleich nochmal versuchen."})
	default:
		status, rep := do()
		h.terminalOnceSettle(r.Context(), uid, path, key, rep.OK)
		terminalWizSend(w, status, rep)
	}
}
