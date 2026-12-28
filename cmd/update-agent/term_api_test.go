package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeTermProc: Shell-Ersatz für die Tests. Eingaben landen in in, Ausgaben kommen aus out.
type fakeTermProc struct {
	mu       sync.Mutex
	in       bytes.Buffer
	cols     int
	rows     int
	out      chan []byte
	rest     []byte // nur vom Lesenden benutzt
	done     chan struct{}
	stopOnce sync.Once
	stops    int
}

func newFakeTermProc() *fakeTermProc {
	return &fakeTermProc{out: make(chan []byte, 16), done: make(chan struct{})}
}

func (p *fakeTermProc) Read(b []byte) (int, error) {
	if len(p.rest) > 0 { // wie eine Pseudo-Konsole: was nicht passt, kommt beim nächsten Lesen
		n := copy(b, p.rest)
		p.rest = p.rest[n:]
		return n, nil
	}
	select {
	case chunk := <-p.out:
		n := copy(b, chunk)
		p.rest = chunk[n:]
		return n, nil
	case <-p.done:
		return 0, io.EOF
	}
}

func (p *fakeTermProc) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.in.Write(b)
}

func (p *fakeTermProc) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cols, p.rows = cols, rows
	return nil
}

func (p *fakeTermProc) Stop() {
	p.mu.Lock()
	p.stops++
	p.mu.Unlock()
	p.stopOnce.Do(func() { close(p.done) })
}

func (p *fakeTermProc) Done() <-chan struct{} { return p.done }

func (p *fakeTermProc) stopCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stops
}

func (p *fakeTermProc) input() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.in.String()
}

func (p *fakeTermProc) size() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows
}

type termTestEnv struct {
	a     *updateAgent
	srv   *httptest.Server
	mu    sync.Mutex
	procs []*fakeTermProc
	specs []termSpec
	now   time.Time
}

func newTermTestEnv(t *testing.T) *termTestEnv {
	t.Helper()
	e := &termTestEnv{now: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
	a := &updateAgent{token: strings.Repeat("t", 32), mode: "systemd"}
	a.termUser = func(context.Context) (termAccount, error) {
		return termAccount{Name: "michael", UID: "1000", GID: "1000", Home: "/home/michael"}, nil
	}
	a.termStart = func(_ context.Context, s termSpec) (termProc, error) {
		p := newFakeTermProc()
		e.mu.Lock()
		e.procs = append(e.procs, p)
		e.specs = append(e.specs, s)
		e.mu.Unlock()
		return p, nil
	}
	a.termClock = func() time.Time {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.now
	}
	a.termTick = 5 * time.Millisecond
	mux := http.NewServeMux()
	a.termRoutes(mux)
	e.a = a
	e.srv = httptest.NewServer(mux)
	t.Cleanup(func() {
		a.termStopAll("test")
		e.srv.Close()
	})
	return e
}

func (e *termTestEnv) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func (e *termTestEnv) proc(i int) *fakeTermProc {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.procs[i]
}

func (e *termTestEnv) open(t *testing.T, person string) (int, map[string]string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"person": person, "cols": 100, "rows": 30})
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/terminal/open", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]string{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (e *termTestEnv) dial(t *testing.T, id string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/v1/terminal/stream?id=" + id
	return websocket.DefaultDialer.Dial(u, http.Header{"Authorization": {"Bearer " + e.a.token}})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("Zeitüberschreitung: %s", what)
}

func TestTermRoutesNeedToken(t *testing.T) {
	e := newTermTestEnv(t)
	for _, p := range []string{"/v1/terminal/status", "/v1/terminal/stream?id=x"} {
		res, err := http.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s ohne Schlüssel: %d", p, res.StatusCode)
		}
	}
	for _, p := range []string{"/v1/terminal/open", "/v1/terminal/close"} {
		res, err := http.Post(e.srv.URL+p, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s ohne Schlüssel: %d", p, res.StatusCode)
		}
	}
}

func TestTermOpenStreamResizeAndExit(t *testing.T) {
	e := newTermTestEnv(t)
	code, out := e.open(t, "u-1")
	if code != http.StatusCreated || out["id"] == "" || out["user"] != "michael" {
		t.Fatalf("open: %d %v", code, out)
	}
	if s := e.specs[0]; s.Cols != 100 || s.Rows != 30 || s.Account.Name != "michael" || s.ID != out["id"] {
		t.Fatalf("Spezifikation: %+v", s)
	}
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	p := e.proc(0)
	p.out <- []byte("$ ")
	mt, data, err := ws.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || string(data) != "$ " {
		t.Fatalf("Ausgabe: %v %d %q", err, mt, data)
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Eingabe", func() bool { return p.input() == "ls\r" })
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":132,"rows":40}`))
	waitFor(t, "Größe", func() bool { c, r := p.size(); return c == 132 && r == 40 })
	// unsinnige Größen werden ignoriert
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":0,"rows":99999}`))
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":90,"rows":20}`))
	waitFor(t, "Größe 2", func() bool { c, r := p.size(); return c == 90 && r == 20 })
	// Shell endet → Verbindung schließt mit Grund „exit“
	p.Stop()
	_, _, err = ws.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Text != "exit" {
		t.Fatalf("Ende: %v", err)
	}
	waitFor(t, "Sitzung entfernt", func() bool { return e.a.termCount() == 0 })
}

func TestTermLimitsPersonAndTotal(t *testing.T) {
	e := newTermTestEnv(t)
	if code, _ := e.open(t, "u-1"); code != http.StatusCreated {
		t.Fatalf("erste: %d", code)
	}
	if code, out := e.open(t, "u-1"); code != http.StatusConflict || out["error"] != "person" {
		t.Fatalf("zweite derselben Person: %d %v", code, out)
	}
	for _, p := range []string{"u-2", "u-3", "u-4"} {
		if code, _ := e.open(t, p); code != http.StatusCreated {
			t.Fatalf("%s: %d", p, code)
		}
	}
	if code, out := e.open(t, "u-5"); code != http.StatusConflict || out["error"] != "full" {
		t.Fatalf("fünfte: %d %v", code, out)
	}
	if n := len(e.procs); n != 4 {
		t.Fatalf("gestartete Shells: %d", n)
	}
}

func TestTermOpenRejectsBadInput(t *testing.T) {
	e := newTermTestEnv(t)
	for _, p := range []string{"", "u 1", "../x", strings.Repeat("a", 65), "u;rm"} {
		if code, _ := e.open(t, p); code != http.StatusBadRequest {
			t.Errorf("Person %q: %d", p, code)
		}
	}
	if len(e.procs) != 0 {
		t.Fatal("Shell trotz falscher Angaben gestartet")
	}
}

func TestTermUnavailable(t *testing.T) {
	e := newTermTestEnv(t)
	e.a.mode = "docker"
	if code, out := e.open(t, "u-1"); code != http.StatusServiceUnavailable || out["error"] != "unavailable" || out["reason"] == "" {
		t.Fatalf("Docker: %d %v", code, out)
	}
	e.a.mode = "systemd"
	e.a.termUser = func(context.Context) (termAccount, error) { return termAccount{}, errors.New("kein Benutzer") }
	if code, out := e.open(t, "u-1"); code != http.StatusServiceUnavailable || out["error"] != "unavailable" {
		t.Fatalf("ohne Benutzer: %d %v", code, out)
	}
	if len(e.procs) != 0 {
		t.Fatal("Shell gestartet")
	}
}

func TestTermAttachTimeoutIdleAndMax(t *testing.T) {
	e := newTermTestEnv(t)
	// ohne Verbindung endet die Sitzung nach der Wartezeit
	_, out := e.open(t, "u-1")
	e.advance(termAttachWait + time.Second)
	waitFor(t, "ohne Verbindung beendet", func() bool { return e.a.termCount() == 0 })
	if e.proc(0).stopCount() == 0 {
		t.Fatal("Shell nicht beendet")
	}
	if r := e.a.termEndReason(out["id"]); r != "attach" {
		t.Fatalf("Grund: %q", r)
	}

	// Leerlauf
	_, out = e.open(t, "u-2")
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	e.advance(termIdle - time.Minute)
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("x"))
	waitFor(t, "Eingabe", func() bool { return e.proc(1).input() == "x" })
	e.advance(2 * time.Minute) // seit der Eingabe erst 2 min
	time.Sleep(30 * time.Millisecond)
	if e.a.termCount() != 1 {
		t.Fatal("Eingabe setzt den Leerlauf nicht zurück")
	}
	e.advance(termIdle)
	_, _, err = ws.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Text != "idle" {
		t.Fatalf("Leerlauf: %v", err)
	}

	// Höchstdauer trotz Eingaben
	_, out = e.open(t, "u-3")
	ws, _, err = e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	p3 := e.proc(2)
	for i := 0; i < 70 && e.a.termCount() > 0; i++ {
		e.advance(termIdle / 2)
		_ = ws.WriteMessage(websocket.BinaryMessage, []byte("y"))
		n := i + 1
		waitFor(t, "Eingabe", func() bool { return len(p3.input()) >= n || e.a.termCount() == 0 })
	}
	waitFor(t, "Höchstdauer", func() bool { return e.a.termCount() == 0 })
	if r := e.a.termEndReason(out["id"]); r != "max" {
		t.Fatalf("Grund: %q", r)
	}
}

func TestTermStreamOnlyOnceAndUnknown(t *testing.T) {
	e := newTermTestEnv(t)
	_, out := e.open(t, "u-1")
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if _, res, err := e.dial(t, out["id"]); err == nil || res == nil || res.StatusCode != http.StatusConflict {
		t.Fatalf("zweite Verbindung: %v %v", err, res)
	}
	if _, res, err := e.dial(t, "unbekannt"); err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("unbekannt: %v %v", err, res)
	}
}

func TestTermStreamRejectsBrowserOrigin(t *testing.T) {
	e := newTermTestEnv(t)
	_, out := e.open(t, "u-1")
	u := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/v1/terminal/stream?id=" + out["id"]
	h := http.Header{"Authorization": {"Bearer " + e.a.token}, "Origin": {e.srv.URL}}
	if _, res, err := websocket.DefaultDialer.Dial(u, h); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("mit Origin: %v %v", err, res)
	}
}

func TestTermDisconnectEndsShell(t *testing.T) {
	e := newTermTestEnv(t)
	_, out := e.open(t, "u-1")
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	ws.Close()
	waitFor(t, "Abbruch beendet die Shell", func() bool { return e.a.termCount() == 0 })
	if e.proc(0).stopCount() == 0 {
		t.Fatal("Shell läuft weiter")
	}
}

func TestTermCloseRoute(t *testing.T) {
	e := newTermTestEnv(t)
	_, out := e.open(t, "u-1")
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/terminal/close", strings.NewReader(`{"id":"`+out["id"]+`"}`))
	req.Header.Set("Authorization", "Bearer "+e.a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("close: %d", res.StatusCode)
	}
	_, _, err = ws.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Text != "closed" {
		t.Fatalf("Ende: %v", err)
	}
}

func TestTermOutputChunked(t *testing.T) {
	e := newTermTestEnv(t)
	_, out := e.open(t, "u-1")
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	big := bytes.Repeat([]byte("a"), 3*termChunk)
	e.proc(0).out <- big
	total := 0
	for total < len(big) {
		_, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > termChunk {
			t.Fatalf("Stück zu groß: %d", len(data))
		}
		total += len(data)
	}
}

func TestTermInputMessageLimit(t *testing.T) {
	e := newTermTestEnv(t)
	_, out := e.open(t, "u-1")
	ws, _, err := e.dial(t, out["id"])
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.WriteMessage(websocket.BinaryMessage, bytes.Repeat([]byte("x"), termReadLimit+1))
	waitFor(t, "zu große Eingabe beendet", func() bool { return e.a.termCount() == 0 })
	if strings.Contains(e.proc(0).input(), "x") {
		t.Fatal("zu große Eingabe weitergereicht")
	}
}

func TestTermStatus(t *testing.T) {
	e := newTermTestEnv(t)
	e.open(t, "u-1")
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/v1/terminal/status", nil)
	req.Header.Set("Authorization", "Bearer "+e.a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var st termStatus
	_ = json.NewDecoder(res.Body).Decode(&st)
	if !st.Available || st.User != "michael" || st.Open != 1 || st.Max != termMaxSessions {
		t.Fatalf("Status: %+v", st)
	}
}

// ── Benutzer der Shell ────────────────────────────────────────

func TestTermAccountFromUnit(t *testing.T) {
	lookup := func(name string) (*user.User, error) {
		switch name {
		case "michael":
			return &user.User{Username: "michael", Uid: "1000", Gid: "1000", HomeDir: "/home/michael"}, nil
		case "toor":
			return &user.User{Username: "toor", Uid: "0", Gid: "0", HomeDir: "/root"}, nil
		}
		return nil, errors.New("unbekannt")
	}
	byID := func(id string) (*user.User, error) {
		if id == "1000" {
			return lookup("michael")
		}
		return nil, errors.New("unbekannt")
	}
	cases := []struct {
		out  string
		want string
		ok   bool
	}{
		{"User=michael\nGroup=michael\n", "michael", true},
		{"User=1000\nGroup=\n", "michael", true},
		{"User=\nGroup=\n", "", false},           // läuft als root
		{"User=root\n", "", false},               // nie root
		{"User=toor\n", "", false},               // Kennung 0 unter anderem Namen
		{"User=-michael\n", "", false},           // sähe aus wie eine Option
		{"User=mi chael\n", "", false},           // kein gültiger Name
		{"User=nobody-weiss\n", "", false},       // unbekannt
		{"User=michael\nUser=root\n", "", false}, // widersprüchlich: letzte Zeile zählt → root
	}
	for _, c := range cases {
		acc, err := termAccountOf(c.out, lookup, byID)
		if c.ok != (err == nil) || acc.Name != c.want {
			t.Errorf("%q: %+v %v", c.out, acc, err)
		}
		if err == nil && (acc.UID == "0" || acc.Name == "root") {
			t.Errorf("%q: root", c.out)
		}
	}
}

func TestTermSystemdArgs(t *testing.T) {
	s := termSpec{ID: "0123456789abcdef0123456789abcdef", Account: termAccount{Name: "michael", UID: "1000", GID: "1000", Home: "/home/michael"}, Cols: 80, Rows: 24}
	args := termSystemdArgs(s, "de_DE.UTF-8")
	joined := strings.Join(args, "\x00")
	for _, want := range []string{"--pty", "--quiet", "--collect", "--unit=pdh-hostterm-0123456789abcdef0123456789abcdef",
		"User=michael", "WorkingDirectory=~", "RuntimeMaxSec=28800", "SendSIGHUP=yes",
		"--setenv=TERM=xterm-256color", "--setenv=LANG=de_DE.UTF-8", "TasksMax=1024", "--setenv=HISTFILE=/dev/null"} {
		if !strings.Contains("\x00"+joined+"\x00", "\x00"+want+"\x00") {
			t.Errorf("fehlt %q in %q", want, args)
		}
	}
	if args[len(args)-2] != "/bin/bash" || args[len(args)-1] != "--login" {
		t.Errorf("Befehl: %q", args[len(args)-2:])
	}
	// Ein Benutzer, der wie eine Option aussieht oder Steuerzeichen enthält, wird nie weitergereicht.
	bad := s
	bad.Account.Name = "x\nUser=root"
	if termSystemdArgs(bad, "C.UTF-8") != nil {
		t.Error("ungültiger Name weitergereicht")
	}
	bad = s
	bad.ID = "../../x"
	if termSystemdArgs(bad, "C.UTF-8") != nil {
		t.Error("ungültige Kennung weitergereicht")
	}
}

// W3: Wer die Shell öffnet, steht mit Kennung und Namen im Journal des Agenten; der Name kann keine Zeilen einschieben.
func TestTermOpenLogsPerson(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newTermTestEnv(t)
	body, _ := json.Marshal(map[string]any{"person": "0195f3a2-1111-7aaa-8bbb-123456789abc", "name": "Ada Lovelace\nterminal: gefälscht", "cols": 80, "rows": 24})
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/terminal/open", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("öffnen: %d", res.StatusCode)
	}
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if !strings.Contains(out, "für person 0195f3a2-1111-7aaa-8bbb-123456789abc (Ada Lovelace terminal: gefälscht)") {
		t.Fatalf("Journal ohne Person: %q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("Name schiebt Zeilen ein: %q", out)
	}
	if got := termLogName(strings.Repeat("x", 200)); len([]rune(got)) != 81 {
		t.Errorf("Name nicht gekürzt: %d", len([]rune(got)))
	}
	if termLogName("\x1b\x07") != "ohne Namen" {
		t.Error("nur Steuerzeichen")
	}
}

func TestTermLangFromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "locale")
	_ = os.WriteFile(p, []byte("# Kommentar\nLANG=\"de_DE.UTF-8\"\nLC_ALL=x\n"), 0o644)
	if got := termLangFrom(p); got != "de_DE.UTF-8" {
		t.Errorf("LANG: %q", got)
	}
	_ = os.WriteFile(p, []byte("LANG=de_DE.UTF-8; rm -rf /\n"), 0o644)
	if got := termLangFrom(p); got != "C.UTF-8" {
		t.Errorf("unsicherer Wert: %q", got)
	}
	if got := termLangFrom(filepath.Join(dir, "fehlt")); got != "C.UTF-8" {
		t.Errorf("ohne Datei: %q", got)
	}
}

// TestTermOnlyPlaceStartingAsOtherUser: Wächter – im Update-Agenten und im Webprogramm startet nur
// term_proc_linux.go Prozesse als anderer Benutzer (systemd-run mit User=). Kein zweiter Weg.
func TestTermOnlyPlaceStartingAsOtherUser(t *testing.T) {
	root := filepath.Join("..", "..")
	markers := []string{"syscall.Credential", "Credential{", "\"--pty\"", "\"User=\" +", "--uid=", "Setuid("}
	allowed := map[string]bool{
		"cmd/update-agent/term_proc_linux.go": true,
		"cmd/update-agent/term_api.go":        true, // termSystemdArgs (nur Argumente, startet nichts)
	}
	scanned := 0
	for _, dir := range []string{"cmd/update-agent", "internal", "pkg"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			b, _ := os.ReadFile(p)
			scanned++
			src := strings.ReplaceAll(string(b), "webauthn.Credential{", "") // Passkey, kein Prozess
			for _, m := range markers {
				if strings.Contains(src, m) && !allowed[rel] {
					t.Errorf("%s enthält %q – Prozesse als anderer Benutzer startet nur term_proc_linux.go", rel, m)
				}
			}
			return nil
		})
	}
	if scanned < 100 {
		t.Fatalf("nur %d Dateien geprüft", scanned)
	}
}
