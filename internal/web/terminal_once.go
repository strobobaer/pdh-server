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
	// onceForeign: dieselbe Kennung wurde schon an einer anderen Route benutzt.
	onceForeign terminalOnceState = "foreign"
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
	k, _ := terminalOnceKeyRead(nil, r)
	return k
}

// Grenzen für Formulare des Terminals: Gesamtgröße (wie das Melden mit Foto, terminal_report.go)
// und Arbeitsspeicher beim Parsen.
const (
	terminalFormMax = easyPhotoMax*recordPhotoMaxSize + (1 << 20)
	terminalFormMem = 8 << 20
)

// terminalOnceKeyRead liest die Kennung und begrenzt vorher den Körper (auch multipart);
// ein Fehler (z. B. zu groß) wird gemeldet, damit der Aufrufer nicht ungeschützt ausführt.
func terminalOnceKeyRead(w http.ResponseWriter, r *http.Request) (string, error) {
	if r.PostForm == nil {
		r.Body = http.MaxBytesReader(w, r.Body, terminalFormMax)
		var err error
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
			err = r.ParseMultipartForm(terminalFormMem)
		} else {
			err = r.ParseForm()
		}
		if err != nil {
			return "", err
		}
	}
	v := r.PostForm.Get("once")
	if !terminalOnceRe.MatchString(v) {
		return "", nil
	}
	return v, nil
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
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// erster Versuch gescheitert und gelöscht: erneut eintragen – aber nur innerhalb der Frist
			if !time.Now().Before(deadline) {
				return onceBusy, nil
			}
			continue
		case err != nil:
			return onceNew, err
		}
		if got != path && got != path+terminalOnceOK {
			return onceForeign, nil // dieselbe Kennung gehört zu einer anderen Route
		}
		age := time.Duration(secs * float64(time.Second))
		if got == path+terminalOnceOK {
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
		tag, err := h.db.Exec(ctx, `UPDATE request_once SET path = path || $2 WHERE token = $1::uuid AND path = $3`, token, terminalOnceOK, path)
		if err != nil {
			componentLog("terminal").Warn().Err(err).Str("path", path).Msg("Einmal-Kennung: Erfolg konnte nicht vermerkt werden")
		} else if tag.RowsAffected() == 0 {
			componentLog("terminal").Warn().Str("path", path).Msg("Einmal-Kennung: Eintrag zum Vermerken des Erfolgs nicht gefunden")
		}
		return
	}
	var err error
	for try := 0; try < 2; try++ { // ein zweiter Versuch: ein liegen gebliebener offener Eintrag täuscht „unklar“ vor
		if _, err = h.db.Exec(ctx, `DELETE FROM request_once WHERE token = $1::uuid`, token); err == nil {
			return
		}
	}
	componentLog("terminal").Warn().Err(err).Str("path", path).Msg("Einmal-Kennung: offener Eintrag konnte nicht gelöscht werden")
}

// terminalPhotosTooBig: der eine Text für zu große Fotos (Schreibwege des Assistenten und Skript terminal-wizard.js, T_BIG).
const terminalPhotosTooBig = "Die Fotos sind zu groß – bitte weniger oder kleinere Fotos senden."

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
	Relogin bool   `json:"relogin,omitempty"` // Kartensitzung abgelaufen: das Skript blendet die Person aus, das Kürzelfeld kommt zurück
	Person  string `json:"person,omitempty"`  // die tatsächlich angemeldete Person (der Kopf zieht nach)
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
	key, kerr := terminalOnceKeyRead(w, r)
	if kerr != nil { // Körper zu groß oder unlesbar: nie ungeschützt ausführen
		status := http.StatusBadRequest
		msg := "Das hat nicht geklappt – bitte nochmal versuchen."
		var tooBig *http.MaxBytesError
		if errors.As(kerr, &tooBig) {
			status, msg = http.StatusRequestEntityTooLarge, terminalPhotosTooBig
		}
		terminalWizSend(w, status, terminalWizReply{Step: "foto", Error: msg})
		return
	}
	if key == "" {
		status, rep := do()
		terminalWizSend(w, status, rep)
		return
	}
	path := r.URL.Path
	st, err := h.terminalOnceClaim(r.Context(), uid, path, key)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Str("path", path).Msg("Einmal-Kennung: Eintrag nicht möglich")
		terminalWizSend(w, http.StatusServiceUnavailable, terminalWizReply{Step: "pruefen", Error: "Das hat nicht geklappt – bitte nochmal versuchen."})
		return
	}
	switch st {
	case onceForeign:
		terminalWizSend(w, http.StatusConflict, terminalWizReply{Step: "pruefen",
			Error: "Diese Meldung gehört zu einem anderen Vorgang – bitte neu beginnen."})
	case onceDone:
		terminalWizSend(w, http.StatusOK, terminalWizReply{OK: true, Again: true, Message: doneMsg})
	case onceUnclear:
		terminalWizSend(w, http.StatusOK, terminalWizReply{OK: true, Again: true, Unclear: true,
			Message: "Ob das angekommen ist, ist unklar – bitte in der Liste nachsehen."})
	case onceBusy:
		terminalWizSend(w, http.StatusConflict, terminalWizReply{Busy: true, Step: "pruefen",
			Error: "Wird noch gespeichert – bitte gleich nochmal versuchen."})
	default:
		returned := false
		defer func() { // Panik in do(): Eintrag bleibt offen (vielleicht ist schon gespeichert), Panik weiterreichen
			if !returned {
				componentLog("terminal").Error().Str("path", path).Msg("Einmal-Kennung: Panik beim Ausführen – Eintrag bleibt offen")
			}
		}()
		status, rep := do()
		returned = true
		h.terminalOnceSettle(r.Context(), uid, path, key, rep.OK)
		terminalWizSend(w, status, rep)
	}
}
