package web

// Schreibwege der Vorgänge für den Assistenten (terminal_wizard_vorg.go): dieselben Wege wie die Vorgangsleiste
// (terminal_vorgaenge.go, terminal_leiste.go) – mit Accept: application/json antworten sie mit Schritt und Text statt mit einer
// Weiterleitung, genau einmal je Einmal-Kennung und Vorgang (terminalWizOnce), und prüfen die am Bildschirm gezeigte Person
// (tw_person). Ohne Accept bleibt alles wie bisher (Weiterleitung mit ?n=<Kennzeichen>).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

// vorgOnceYes: der Weg läuft immer unter einer Einmal-Kennung.
func vorgOnceYes(*http.Request) bool { return true }

// vorgCodes: Kennzeichen der Weiterleitung → Antwort an den Assistenten (Status, Schritt, Erfolg).
var vorgCodes = map[string]struct {
	Status int
	Step   string
	OK     bool
}{
	"start":    {http.StatusOK, "", true},
	"warten":   {http.StatusOK, "", true},
	"beendet":  {http.StatusOK, "", true},
	"ergaenzt": {http.StatusOK, "", true},
	"person":   {http.StatusUnprocessableEntity, "personen", false},
	"text":     {http.StatusUnprocessableEntity, "text", false},
	"who":      {http.StatusUnprocessableEntity, "wer", false},
	"gone":     {http.StatusConflict, "vorgang", false},
	"err":      {http.StatusInternalServerError, "", false},
}

// vorgReplyCode antwortet dem Assistenten für ein Kennzeichen von vorgBack.
func vorgReplyCode(w http.ResponseWriter, code string) {
	c, ok := vorgCodes[code]
	if !ok {
		c.Status = http.StatusInternalServerError
	}
	rep := terminalWizReply{OK: c.OK, Step: c.Step, Reload: code == "gone"}
	if c.OK {
		rep.Message = vorgNotices[code]
	} else if rep.Error = vorgNotices[code]; rep.Error == "" {
		rep.Error = vorgNotices["err"]
	}
	terminalWizSend(w, c.Status, rep)
}

// vorgFail: Fehlertext – für den Assistenten als JSON (Schritt „vorgang“ bei „nicht gefunden“, damit er die Liste neu lädt),
// sonst wie bisher als Text.
func vorgFail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if !terminalWantsJSON(r) {
		http.Error(w, msg, status)
		return
	}
	rep := terminalWizReply{Error: msg}
	switch status {
	case http.StatusNotFound:
		rep.Step, rep.Reload = "vorgang", true
	case http.StatusUnprocessableEntity:
		rep.Step = "wer"
	}
	terminalWizSend(w, status, rep)
}

// vorgPersonOK: im JSON-Weg muss die am Bildschirm gezeigte Person (tw_person) die handelnde sein (Kartensitzung nicht
// inzwischen abgelaufen oder gewechselt) – sonst würde still im Namen einer anderen Person (oder des Terminals) gebucht.
// Ohne Accept: immer wahr (die Formularwege kennen das Feld nicht).
func (h *Handler) vorgPersonOK(w http.ResponseWriter, r *http.Request, act vorgActor) bool {
	if !terminalWantsJSON(r) {
		return true
	}
	a := setupActor{Card: act.Card != nil}
	if act.Card != nil {
		a.Name = strings.TrimSpace(act.Card.FirstName + " " + act.Card.LastName)
	}
	if h.terminalWizPersonOK(r, a) {
		return true
	}
	status, rep := terminalWizPersonRefusal(a)
	terminalWizSend(w, status, rep)
	return false
}

// vorgBuf fängt die Antwort eines Kerns auf, damit terminalWizOnce sie festhalten und senden kann.
type vorgBuf struct {
	h      http.Header
	status int
	body   bytes.Buffer
}

func (b *vorgBuf) Header() http.Header {
	if b.h == nil {
		b.h = http.Header{}
	}
	return b.h
}
func (b *vorgBuf) WriteHeader(s int)           { b.status = s }
func (b *vorgBuf) Write(p []byte) (int, error) { return b.body.Write(p) }

// reply liest die aufgefangene Antwort als terminalWizReply; was keine Antwort des Assistenten ist (Text), wird ein Fehler.
func (b *vorgBuf) reply() (int, terminalWizReply) {
	st := b.status
	if st == 0 {
		st = http.StatusOK
	}
	var rep terminalWizReply
	if json.Unmarshal(b.body.Bytes(), &rep) != nil {
		rep = terminalWizReply{Error: strings.TrimSpace(b.body.String())}
	}
	if !rep.OK && rep.Error == "" {
		rep.Error = vorgNotices["err"]
	}
	return st, rep
}

// vorgJSON führt core aus. Ohne Accept: application/json unverändert. Mit: unter der Einmal-Kennung (nur wenn once(r) wahr),
// Antwort als JSON. Der Kern schreibt über vorgBack/vorgFail; bei Erfolg des Fertigmeldens (Token) steht die Antwort des
// Kerns schon im Körper, once ist dann falsch – siehe terminalVorgBeendenCore.
func (h *Handler) vorgJSON(w http.ResponseWriter, r *http.Request, once func(*http.Request) bool, core http.HandlerFunc) {
	if !terminalWantsJSON(r) {
		core(w, r)
		return
	}
	if _, err := terminalOnceKeyRead(w, r); err != nil && r.PostForm == nil { // Körper zu groß oder unlesbar: terminalWizOnce meldet es
		h.terminalWizOnce(w, r, h.terminalUserID(r), "", "", nil)
		return
	}
	if !once(r) {
		core(w, r)
		return
	}
	h.terminalWizOnce(w, r, h.terminalUserID(r), r.PostForm.Get("id"), "Schon gespeichert.", func(run *terminalOnceRun) (int, terminalWizReply) {
		b := &vorgBuf{}
		core(b, r)
		return b.reply()
	})
}
