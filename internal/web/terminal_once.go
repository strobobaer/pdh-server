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

// terminalOnceDBTime: Frist der Datenbankaufrufe – Wartephase zusätzlich zu terminalOnceWait, Festhalten je Aufruf
// (ein blockierter Aufruf hält weder den Bediener noch das Festhalten unbegrenzt auf; Variable für Tests).
var terminalOnceDBTime = 5 * time.Second

// terminalOnceSlot: unter diesem Pfad steht die Kennung – Route und Anlage. Dieselbe Kennung an einer anderen Anlage ist
// „fremd“ (409) und meldet nie „schon erledigt“ für die erste Anlage. Die Person gehört nicht dazu: es zählt, wer beim
// Absenden angemeldet ist.
func terminalOnceSlot(path, infra string) string { return path + "#" + infra }

// terminalOnceMissing: Text, wenn der Assistent ohne gültige Einmal-Kennung sendet (nichts wird angelegt).
const terminalOnceMissing = "Die Seite ist nicht mehr aktuell – bitte neu beginnen."

// terminalOnceRun: do() setzt writing, unmittelbar bevor es etwas speichert. Eine Panik davor gibt die Kennung wieder frei
// („Nochmal“ legt dann an); eine Panik danach lässt sie offen (vielleicht ist schon gespeichert – später „unklar“).
type terminalOnceRun struct{ writing bool }

// terminalOnceRunKey: unter diesem Schlüssel steht der laufende Versuch im Kontext der Anfrage (terminalWizOnce).
type terminalOnceRunKey struct{}

// terminalOnceWriting vermerkt am laufenden Versuch, dass jetzt geschrieben wird. Die gemeinsamen Schreibwege (Rüsten,
// Stillstand) rufen es unmittelbar vor dem ersten schreibenden Datenbankaufruf – Prüfungen und Aufbereitung davor geben
// die Kennung bei einer Panik also frei. Ohne Versuch im Kontext (Formularwege, Easy-Modus, Anlagenseite) tut es nichts.
func terminalOnceWriting(ctx context.Context) {
	if run, ok := ctx.Value(terminalOnceRunKey{}).(*terminalOnceRun); ok && run != nil {
		run.writing = true
	}
}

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

// terminalOnceClaim trägt die Kennung ein oder wartet auf den Ausgang des ersten Versuchs. at ist der Zeitstempel des
// eigenen Eintrags (nur bei onceNew): terminalOnceSettle ändert genau diesen Eintrag, nie den eines späteren Versuchs.
// Alle Datenbankaufrufe zusammen enden spätestens nach terminalOnceWait + terminalOnceDBTime.
func (h *Handler) terminalOnceClaim(ctx context.Context, uid, path, key string) (st terminalOnceState, at time.Time, err error) {
	if h.db == nil {
		return onceNew, time.Time{}, nil
	}
	token := pageOnceToken("terminal", uid, key)
	deadline := time.Now().Add(terminalOnceWait)
	ctx, cancel := context.WithDeadline(ctx, deadline.Add(terminalOnceDBTime))
	defer cancel()
	for {
		err = h.db.QueryRow(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)
			ON CONFLICT (token) DO NOTHING RETURNING created_at`, token, onceUserArg(uid), path).Scan(&at)
		switch {
		case err == nil:
			return onceNew, at, nil
		case !errors.Is(err, pgx.ErrNoRows): // ErrNoRows: die Kennung steht schon da
			return onceNew, time.Time{}, err
		}
		var got string
		var secs float64
		err = h.db.QueryRow(ctx, `SELECT path, EXTRACT(EPOCH FROM (NOW() - created_at))::float8 FROM request_once WHERE token = $1::uuid`, token).Scan(&got, &secs)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// erster Versuch gescheitert und gelöscht: erneut eintragen – aber nur innerhalb der Frist
			if !time.Now().Before(deadline) {
				return onceBusy, time.Time{}, nil
			}
			continue
		case err != nil:
			return onceNew, time.Time{}, err
		}
		if got != path && got != path+terminalOnceOK {
			return onceForeign, time.Time{}, nil // dieselbe Kennung gehört zu einer anderen Route oder Anlage
		}
		age := time.Duration(secs * float64(time.Second))
		if got == path+terminalOnceOK {
			return onceDone, time.Time{}, nil
		}
		if age > terminalOnceStale {
			return onceUnclear, time.Time{}, nil
		}
		if !time.Now().Before(deadline) {
			return onceBusy, time.Time{}, nil
		}
		select {
		case <-ctx.Done():
			return onceNew, time.Time{}, ctx.Err()
		case <-time.After(terminalOncePoll):
		}
	}
}

// terminalOnceSettle hält den Ausgang fest: Erfolg markiert den Eintrag, Misserfolg löscht ihn – beides nur den eigenen
// Eintrag (Pfad und Zeitstempel at aus terminalOnceClaim). Jeder Aufruf hat seine eigene Frist (terminalOnceDBTime) und
// läuft auch weiter, wenn der Aufrufer schon abgebrochen hat.
func (h *Handler) terminalOnceSettle(ctx context.Context, uid, path, key string, at time.Time, ok bool) {
	if h.db == nil {
		return
	}
	base := context.WithoutCancel(ctx)
	token := pageOnceToken("terminal", uid, key)
	exec := func(sql string, args ...any) (int64, error) {
		c, cancel := context.WithTimeout(base, terminalOnceDBTime)
		defer cancel()
		tag, err := h.db.Exec(c, sql, args...)
		return tag.RowsAffected(), err
	}
	if ok {
		n, err := exec(`UPDATE request_once SET path = path || $2 WHERE token = $1::uuid AND path = $3 AND created_at = $4`, token, terminalOnceOK, path, at)
		if err != nil {
			componentLog("terminal").Warn().Err(err).Str("path", path).Msg("Einmal-Kennung: Erfolg konnte nicht vermerkt werden")
		} else if n == 0 {
			componentLog("terminal").Warn().Str("path", path).Msg("Einmal-Kennung: Eintrag zum Vermerken des Erfolgs nicht gefunden")
		}
		return
	}
	var err error
	for try := 0; try < 2; try++ { // ein zweiter Versuch: ein liegen gebliebener offener Eintrag täuscht „unklar“ vor
		if _, err = exec(`DELETE FROM request_once WHERE token = $1::uuid AND path = $2 AND created_at = $3`, token, path, at); err == nil {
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

// terminalWizNoKey: ohne gültige Einmal-Kennung (key leer) antwortet der JSON-Weg mit 400 und true. Die Schreibwege rufen es
// direkt nach dem Lesen des Formulars, vor allen Fachprüfungen: eine Anfrage ohne Kennung endet immer gleich.
func terminalWizNoKey(w http.ResponseWriter, key string) bool {
	if key != "" {
		return false
	}
	terminalWizSend(w, http.StatusBadRequest, terminalWizReply{Step: "pruefen", Error: terminalOnceMissing})
	return true
}

// terminalWizOnce führt do genau einmal je Einmal-Kennung, Route und Anlage (infra) aus und antwortet als JSON. Nur für
// den JSON-Weg des Assistenten: ohne gültige Kennung wird nichts ausgeführt (400).
func (h *Handler) terminalWizOnce(w http.ResponseWriter, r *http.Request, uid, infra, doneMsg string, do func(run *terminalOnceRun) (int, terminalWizReply)) {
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
	if terminalWizNoKey(w, key) { // fehlt oder ungültig: zwei solche Abschlüsse legten sonst beide an
		return
	}
	path := terminalOnceSlot(r.URL.Path, infra)
	st, at, err := h.terminalOnceClaim(r.Context(), uid, path, key)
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
		run := &terminalOnceRun{}
		// der Versuch kommt in den Kontext derselben Anfrage (gleicher Zeiger): die Rückrufe der Routen lesen r.Context() erst
		// beim Schreiben, terminalOnceWriting vermerkt dort die Schreibgrenze
		*r = *r.WithContext(context.WithValue(r.Context(), terminalOnceRunKey{}, run))
		returned := false
		defer func() { // Panik in do(): die Panik geht weiter (kein recover)
			if returned {
				return
			}
			if !run.writing { // vor dem Speichern: nichts angelegt, die Kennung wird frei („Nochmal“ legt an)
				componentLog("terminal").Error().Str("path", path).Msg("Einmal-Kennung: Panik vor dem Speichern – Kennung freigegeben")
				h.terminalOnceSettle(r.Context(), uid, path, key, at, false)
				return
			}
			componentLog("terminal").Error().Str("path", path).Msg("Einmal-Kennung: Panik beim Speichern – Eintrag bleibt offen")
		}()
		status, rep := do(run)
		returned = true
		h.terminalOnceSettle(r.Context(), uid, path, key, at, rep.OK)
		terminalWizSend(w, status, rep)
	}
}
