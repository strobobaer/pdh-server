package main

// Terminal zum Linux-Host (Entwurf docs/superpowers/specs/2026-12-17-host-terminal-design.md):
// Der Agent startet je Sitzung eine Shell (bash --login) als Dienstbenutzer des PDH – den Benutzer
// der Einheit „pdh“ (systemctl show pdh -p User), nie root und nie aus Angaben des Aufrufers – in
// einer Pseudo-Konsole und reicht Ein- und Ausgabe über einen WebSocket an das PDH weiter.
//
//   POST /v1/terminal/open    {person, cols, rows} → 201 {id, user} | 409 {error: person|full} | 503 {error: unavailable, reason}
//   GET  /v1/terminal/stream?id=…  WebSocket (nur vom PDH, ohne Origin): Binär = Ein-/Ausgabe,
//                             Text = Steuerung {"type":"resize","cols","rows"}; Ende mit Close-Frame, Text = Grund
//   POST /v1/terminal/close   {id} → 204
//   GET  /v1/terminal/status  → Verfügbarkeit, Benutzer, offene Sitzungen
//
// Grenzen: höchstens termMaxSessions gleichzeitig, eine je Person, termIdle ohne Eingabe, termMaxLife
// je Sitzung, ohne Verbindung nach termAttachWait beendet. Bricht die Verbindung ab, endet die Shell
// (kein Wiederverbinden). Getippte Zeichen werden nie gespeichert oder protokolliert.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

const (
	termMaxSessions = 4                // höchstens so viele Shells gleichzeitig auf diesem Server
	termIdle        = 15 * time.Minute // ohne Eingabe endet die Sitzung
	termMaxLife     = 8 * time.Hour    // Höchstdauer je Sitzung (auch als RuntimeMaxSec der Einheit)
	termTasksMax    = 1024             // höchstens so viele Prozesse/Threads je Sitzung (TasksMax der Einheit)
	termAttachWait  = 10 * time.Second // so lange wartet eine geöffnete Shell auf ihre Verbindung
	termKillGrace   = 10 * time.Second // nach SIGHUP so lange, dann hart beenden
	termReadLimit   = 64 << 10         // größte Nachricht vom PDH (Eingabe, Einfügen)
	termChunk       = 32 << 10         // größtes Stück Ausgabe je Nachricht
	termWriteWait   = 30 * time.Second // hängt das PDH beim Lesen länger, endet die Sitzung
	termUnitPrefix  = "pdh-hostterm-"
)

// termAccount: Benutzer, als der die Shell läuft.
type termAccount struct {
	Name, UID, GID, Home string
}

// termSpec: was der Starter bekommt – alles vom Agenten selbst bestimmt.
type termSpec struct {
	ID         string
	Account    termAccount
	Cols, Rows int
}

// termProc: eine laufende Shell in ihrer Pseudo-Konsole.
type termProc interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Stop()                 // beendet die Shell (SIGHUP, nach termKillGrace hart); mehrfach aufrufbar
	Done() <-chan struct{} // geschlossen, wenn die Shell beendet ist
}

type termSession struct {
	id, person, user string
	started          time.Time
	proc             termProc
	lastInput        atomic.Int64 // Unix-Nanosekunden der letzten Eingabe (Start zählt als Eingabe)
	attached         atomic.Bool
	endOnce          sync.Once
	ended            chan struct{}
	reason           string // gesetzt vor close(ended)
}

type termRuntime struct {
	mu       sync.Mutex
	sessions map[string]*termSession
	reasons  map[string]string // Grund des Endes der letzten Sitzungen (begrenzt)
	order    []string
}

// termStatus: Antwort von GET /v1/terminal/status.
type termStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	User      string `json:"user,omitempty"`
	Open      int    `json:"open"`
	Max       int    `json:"max"`
	IdleMin   int    `json:"idle_min"`
	MaxHours  int    `json:"max_hours"`
}

const termDockerMsg = "Im Docker-Betrieb gibt es kein Terminal zum Host – nur auf einem Linux-Server mit Update-Agent."

var (
	termPersonRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	termNameRe   = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
	termIDRe     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	termLangRe   = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,40}$`)
)

func (a *updateAgent) termNow() time.Time {
	if a.termClock != nil {
		return a.termClock()
	}
	return time.Now()
}

// termAccountOf: Dienstbenutzer aus „systemctl show pdh -p User -p Group“. Nie root (auch nicht unter
// anderem Namen mit Kennung 0), nie ein Name, der wie eine Option aussieht oder Sonderzeichen enthält.
func termAccountOf(out string, lookup func(string) (*user.User, error), lookupID func(string) (*user.User, error)) (termAccount, error) {
	name, _ := parseUnitOwner(out)
	if name == "" {
		return termAccount{}, errors.New("Der Dienst pdh läuft ohne eigenen Benutzer (als root) – ein Terminal öffnet das PDH dann nicht.")
	}
	var u *user.User
	var err error
	if _, nerr := strconv.ParseUint(name, 10, 32); nerr == nil {
		u, err = lookupID(name)
	} else {
		if !termNameRe.MatchString(name) {
			return termAccount{}, errors.New("Der Benutzer der Einheit pdh hat einen ungültigen Namen.")
		}
		u, err = lookup(name)
	}
	if err != nil || u == nil {
		return termAccount{}, errors.New("Der Benutzer der Einheit pdh ist auf diesem Server unbekannt.")
	}
	if u.Uid == "0" || u.Username == "root" || u.Uid == "" || !termNameRe.MatchString(u.Username) {
		return termAccount{}, errors.New("Das Terminal läuft nie als root.")
	}
	return termAccount{Name: u.Username, UID: u.Uid, GID: u.Gid, Home: u.HomeDir}, nil
}

// termAccountFor: Benutzer der Einheit pdh auf diesem Server.
func (a *updateAgent) termAccountFor(ctx context.Context) (termAccount, error) {
	if a.termUser != nil {
		return a.termUser(ctx)
	}
	show := a.mountUnitShow
	if show == nil {
		show = func(ctx context.Context) (string, error) {
			return a.run(ctx, "systemctl", "show", "pdh", "-p", "User", "-p", "Group")
		}
	}
	out, err := show(ctx)
	if err != nil {
		return termAccount{}, errors.New("Der Benutzer des Dienstes pdh ließ sich nicht lesen.")
	}
	return termAccountOf(out, user.Lookup, user.LookupId)
}

// termLangFrom: LANG aus /etc/default/locale bzw. /etc/locale.conf, sonst C.UTF-8. Nur harmlose Zeichen.
func termLangFrom(paths ...string) string {
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok || k != "LANG" {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if termLangRe.MatchString(v) {
				return v
			}
			return "C.UTF-8"
		}
	}
	return "C.UTF-8"
}

// termSystemdArgs: Argumente für systemd-run. Die Shell läuft als eigene Einheit außerhalb der
// Sandbox des Agenten (NoNewPrivileges, ProtectSystem), damit sudo wie am Host eingerichtet wirkt.
// Umgebung neu: systemd gibt nur HOME, USER, LOGNAME, SHELL, PATH, dazu TERM und LANG von hier.
// nil = ungültige Angaben (nie weitergereicht).
func termSystemdArgs(s termSpec, lang string) []string {
	if !termIDRe.MatchString(s.ID) || !termNameRe.MatchString(s.Account.Name) || s.Account.Name == "root" || s.Account.UID == "0" || !termLangRe.MatchString(lang) {
		return nil
	}
	return []string{
		"--quiet", "--pty", "--collect",
		"--unit=" + termUnitPrefix + s.ID,
		"--description=PDH-Terminal",
		"-p", "User=" + s.Account.Name,
		"-p", "WorkingDirectory=~",
		"-p", "RuntimeMaxSec=" + strconv.Itoa(int(termMaxLife/time.Second)),
		"-p", "SendSIGHUP=yes",
		"-p", "TasksMax=" + strconv.Itoa(termTasksMax), // Schutz vor Prozess-Bomben (K8)
		"--setenv=TERM=xterm-256color",
		"--setenv=LANG=" + lang,
		"--setenv=HISTFILE=/dev/null", // kein Befehlsverlauf in ~/.bash_history des Dienstbenutzers (K5)
		"/bin/bash", "--login",
	}
}

// termLogName: Anzeigename fürs Journal – nur druckbare Zeichen, höchstens 80, keine Zeilenumbrüche (kein
// Untermischen falscher Zeilen ins Journal).
func termLogName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= 80 {
			b.WriteString("…")
			break
		}
		if !unicode.IsPrint(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	if out := strings.TrimSpace(b.String()); out != "" {
		return out
	}
	return "ohne Namen"
}

func termNewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (a *updateAgent) termCount() int {
	a.term.mu.Lock()
	defer a.term.mu.Unlock()
	return len(a.term.sessions)
}

// termEndReason: Grund, aus dem eine der letzten Sitzungen endete ("" = unbekannt oder läuft).
func (a *updateAgent) termEndReason(id string) string {
	a.term.mu.Lock()
	defer a.term.mu.Unlock()
	return a.term.reasons[id]
}

// end beendet die Sitzung genau einmal.
func (a *updateAgent) termEnd(s *termSession, reason string) {
	s.endOnce.Do(func() {
		s.reason = reason
		s.proc.Stop()
		a.term.mu.Lock()
		delete(a.term.sessions, s.id)
		if a.term.reasons == nil {
			a.term.reasons = map[string]string{}
		}
		a.term.reasons[s.id] = reason
		a.term.order = append(a.term.order, s.id)
		if len(a.term.order) > 64 {
			delete(a.term.reasons, a.term.order[0])
			a.term.order = a.term.order[1:]
		}
		a.term.mu.Unlock()
		close(s.ended)
		log.Printf("terminal: sitzung %s (benutzer %s) beendet: %s, dauer %s", s.id, s.user, reason, a.termNow().Sub(s.started).Round(time.Second))
	})
}

// termStopAll beendet alle Sitzungen (Tests, Herunterfahren).
func (a *updateAgent) termStopAll(reason string) {
	a.term.mu.Lock()
	list := make([]*termSession, 0, len(a.term.sessions))
	for _, s := range a.term.sessions {
		list = append(list, s)
	}
	a.term.mu.Unlock()
	for _, s := range list {
		a.termEnd(s, reason)
	}
}

// termWatch: Zeitlimits und Ende der Shell.
func (a *updateAgent) termWatch(s *termSession) {
	tick := a.termTick
	if tick <= 0 {
		tick = 5 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-s.ended:
			return
		case <-s.proc.Done():
			a.termEnd(s, "exit")
			return
		case <-t.C:
			now := a.termNow()
			switch {
			case !s.attached.Load() && now.Sub(s.started) > termAttachWait:
				a.termEnd(s, "attach")
			case now.Sub(s.started) > termMaxLife:
				a.termEnd(s, "max")
			case now.Sub(time.Unix(0, s.lastInput.Load())) > termIdle:
				a.termEnd(s, "idle")
			}
		}
	}
}

// ── Routen ──────────────────────────────────────────────────

func (a *updateAgent) termUnavailable(ctx context.Context) (termAccount, string) {
	if a.mode != "systemd" {
		return termAccount{}, termDockerMsg
	}
	if a.termStart == nil && !termSupported {
		return termAccount{}, "Das Terminal gibt es nur auf einem Linux-Host."
	}
	acc, err := a.termAccountFor(ctx)
	if err != nil {
		return termAccount{}, err.Error()
	}
	return acc, ""
}

// GET /v1/terminal/status
func (a *updateAgent) termStatusHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	acc, why := a.termUnavailable(ctx)
	writeUpdateJSON(w, http.StatusOK, termStatus{Available: why == "", Reason: why, User: acc.Name, Open: a.termCount(),
		Max: termMaxSessions, IdleMin: int(termIdle / time.Minute), MaxHours: int(termMaxLife / time.Hour)})
}

// POST /v1/terminal/open
func (a *updateAgent) termOpenHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Person string `json:"person"`
		Name   string `json:"name"` // Anzeigename der Person, nur fürs Journal (W3)
		Cols   int    `json:"cols"`
		Rows   int    `json:"rows"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil || !termPersonRe.MatchString(in.Person) {
		writeUpdateJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if in.Cols < 2 || in.Cols > 1000 {
		in.Cols = 80
	}
	if in.Rows < 1 || in.Rows > 500 {
		in.Rows = 24
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	acc, why := a.termUnavailable(ctx)
	if why != "" {
		writeUpdateJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "reason": why})
		return
	}
	start := a.termStart
	if start == nil {
		start = a.termStartSystemd
	}
	a.term.mu.Lock()
	if a.term.sessions == nil {
		a.term.sessions = map[string]*termSession{}
	}
	for _, s := range a.term.sessions {
		if s.person == in.Person {
			a.term.mu.Unlock()
			writeUpdateJSON(w, http.StatusConflict, map[string]string{"error": "person"})
			return
		}
	}
	if len(a.term.sessions) >= termMaxSessions {
		a.term.mu.Unlock()
		writeUpdateJSON(w, http.StatusConflict, map[string]string{"error": "full"})
		return
	}
	spec := termSpec{ID: termNewID(), Account: acc, Cols: in.Cols, Rows: in.Rows}
	// Unter der Sperre starten: so zählen Begrenzungen auch bei gleichzeitigen Anfragen (Start dauert Millisekunden).
	proc, err := start(context.WithoutCancel(ctx), spec)
	if err != nil {
		a.term.mu.Unlock()
		log.Printf("terminal: start fehlgeschlagen: %v", err)
		writeUpdateJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable", "reason": "Die Shell ließ sich nicht starten."})
		return
	}
	now := a.termNow()
	s := &termSession{id: spec.ID, person: in.Person, user: acc.Name, started: now, proc: proc, ended: make(chan struct{})}
	s.lastInput.Store(now.UnixNano())
	a.term.sessions[s.id] = s
	a.term.mu.Unlock()
	// Wer die Shell geöffnet hat, steht auch im Journal des Agenten (W3) – unabhängig vom Protokoll in der Datenbank.
	log.Printf("terminal: sitzung %s geöffnet als %s für person %s (%s)", s.id, acc.Name, in.Person, termLogName(in.Name))
	go a.termWatch(s)
	writeUpdateJSON(w, http.StatusCreated, map[string]string{"id": s.id, "user": acc.Name})
}

// POST /v1/terminal/close
func (a *updateAgent) termCloseHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in)
	a.term.mu.Lock()
	s := a.term.sessions[in.ID]
	a.term.mu.Unlock()
	if s != nil {
		a.termEnd(s, "closed")
	}
	w.WriteHeader(http.StatusNoContent)
}

var termUpgrader = websocket.Upgrader{
	ReadBufferSize:  4 << 10,
	WriteBufferSize: termChunk + 64,
	// Nur das PDH selbst (Programm, kein Browser) verbindet sich: eine Anfrage mit Origin kommt aus einer Webseite.
	CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" },
}

type termControl struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// GET /v1/terminal/stream?id=…
func (a *updateAgent) termStreamHandler(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	a.term.mu.Lock()
	s := a.term.sessions[id]
	a.term.mu.Unlock()
	if s == nil {
		http.Error(w, "unbekannte Sitzung", http.StatusNotFound)
		return
	}
	if r.Header.Get("Origin") != "" {
		http.Error(w, "nur für das PDH", http.StatusForbidden)
		return
	}
	if !s.attached.CompareAndSwap(false, true) {
		http.Error(w, "Sitzung ist schon verbunden", http.StatusConflict)
		return
	}
	ws, err := termUpgrader.Upgrade(w, r, nil)
	if err != nil {
		a.termEnd(s, "attach")
		return
	}
	defer ws.Close()
	_ = ws.NetConn().SetDeadline(time.Time{}) // Zeitlimits des HTTP-Servers gelten nicht für den Datenstrom
	ws.SetReadLimit(termReadLimit)

	// Ausgabe der Shell → PDH (in Stücken, ein Schreiber)
	go func() {
		buf := make([]byte, termChunk)
		for {
			n, err := s.proc.Read(buf)
			if n > 0 {
				_ = ws.SetWriteDeadline(time.Now().Add(termWriteWait))
				if werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					a.termEnd(s, "disconnect")
					return
				}
			}
			if err != nil {
				a.termEnd(s, "exit")
				return
			}
		}
	}()
	// Eingaben PDH → Shell
	go func() {
		for {
			mt, data, err := ws.ReadMessage()
			if err != nil {
				a.termEnd(s, "disconnect")
				return
			}
			switch mt {
			case websocket.BinaryMessage:
				s.lastInput.Store(a.termNow().UnixNano())
				if _, err := s.proc.Write(data); err != nil {
					a.termEnd(s, "exit")
					return
				}
			case websocket.TextMessage:
				var c termControl
				if json.Unmarshal(data, &c) == nil && c.Type == "resize" && c.Cols >= 2 && c.Cols <= 1000 && c.Rows >= 1 && c.Rows <= 500 {
					_ = s.proc.Resize(c.Cols, c.Rows)
				}
			}
		}
	}()
	<-s.ended
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4000, s.reason), time.Now().Add(time.Second))
}

// termRoutes trägt die Routen ein (hinter a.authorized).
func (a *updateAgent) termRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/terminal/status", a.authorized(http.HandlerFunc(a.termStatusHandler)))
	mux.Handle("POST /v1/terminal/open", a.authorized(http.HandlerFunc(a.termOpenHandler)))
	mux.Handle("POST /v1/terminal/close", a.authorized(http.HandlerFunc(a.termCloseHandler)))
	mux.Handle("GET /v1/terminal/stream", a.authorized(http.HandlerFunc(a.termStreamHandler)))
}

// termCleanup beendet beim Start des Agenten Shells, die ein früherer Agent hinterlassen hat
// (die Einheiten laufen außerhalb seines Prozesses). Ohne Verbindung hätten sie keinen Besitzer.
func (a *updateAgent) termCleanup(ctx context.Context) {
	if a.mode != "systemd" || !termSupported {
		return
	}
	if out, err := a.run(ctx, "systemctl", "stop", "--no-block", termUnitPrefix+"*.service"); err != nil {
		log.Printf("terminal: alte Sitzungen nicht beendet: %v %s", err, out)
	}
}
