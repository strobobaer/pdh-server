package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ── Hilfen ────────────────────────────────────────────────────────────────

// cfdSc: ein Agent im Zustand „Paket 2026.11.2, Dienst läuft“ mit Uhr, die der Test vorstellt.
type cfdSc struct {
	t    *testing.T
	a    *updateAgent
	f    *cfdFake
	clk  *jobClock
	gh   *cfdGH
	usr  string
	late func() // läuft nach dem Anlegen des Auftrags (der Tunnel soll beim Start noch verbunden sein)
}

func newCfdSc(t *testing.T) *cfdSc {
	t.Helper()
	a, f, gh := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	clk := &jobClock{t: a.now()}
	a.clock = clk.now
	f.out["systemctl try-restart cloudflared"] = ""
	return &cfdSc{t: t, a: a, f: f, gh: gh, clk: clk, usr: a.cfdUsrBin}
}

func (s *cfdSc) path(v string) string {
	p, _ := s.a.cfdCachePath(cfdCacheName(v, "amd64", "deb"))
	return p
}

// key: Schlüssel des Einheitsaufrufs für die Datei der Version v.
func (s *cfdSc) key(v string, unhold, hold bool) string {
	return "unit " + strings.Join(cfdDebArgv(s.path(v), unhold, hold), " ")
}

func (s *cfdSc) setVersion(v string) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.version = v
	s.f.out[s.usr+" --version"] = cfdVer(v)
}

// onUnit: Antwort der Einheit; version != "" stellt die installierte Version um (wie dpkg).
func (s *cfdSc) onUnit(key, version, out string, err error) {
	s.f.mu.Lock()
	s.f.out[key] = out
	if err != nil {
		s.f.err[key] = err
	} else {
		delete(s.f.err, key)
	}
	s.f.mu.Unlock()
	if version != "" {
		s.f.mu.Lock()
		s.f.on[key] = func() { s.setVersion(version) }
		s.f.mu.Unlock()
	}
}

func (s *cfdSc) tunnel(version, conns string, status int) {
	_, port := cfdTunnelServer(s.t, status, conns, version)
	s.a.cfdPorts = []int{port}
}

func (s *cfdSc) show(nrestarts int) {
	s.f.mu.Lock()
	s.f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"] =
		"LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=812\nNRestarts=" + strconv.Itoa(nrestarts) + "\n"
	s.f.mu.Unlock()
}

// start legt den Auftrag an und führt „laden“ aus; danach steht er im Schritt „einspielen“.
func (s *cfdSc) start(v string, force bool) cfdJob {
	s.t.Helper()
	req := cfdUpdateReq(v)
	req.Force = force
	if _, err := s.a.startCfdJob(s.t.Context(), req); err != nil {
		s.t.Fatalf("Start: %v", err)
	}
	s.a.cfdStep(s.t.Context())
	if s.late != nil {
		s.late()
	}
	j, _ := s.a.cfdSnapshot()
	if j.Step != cfdStepInstall {
		s.t.Fatalf("nach „laden“: %+v", j)
	}
	return j
}

// run führt Schritte aus (je dt später), bis der Auftrag beendet ist oder max Schritte gelaufen sind.
func (s *cfdSc) run(max int, dt time.Duration) cfdJob {
	s.t.Helper()
	for i := 0; i < max; i++ {
		if s.a.cfdStep(s.t.Context()) {
			break
		}
		s.clk.add(dt)
	}
	j, _ := s.a.cfdSnapshot()
	return j
}

func (s *cfdSc) units() []string {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	var u []string
	for _, c := range s.f.calls {
		if strings.HasPrefix(c, "unit ") {
			u = append(u, c)
		}
	}
	return u
}

func (s *cfdSc) called(prefix string) int {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	n := 0
	for _, c := range s.f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (s *cfdSc) repo() {
	s.f.out["apt-cache policy cloudflared"] = "cloudflared:\n  Installed: 2026.11.2\n *** 2026.11.2 500\n        500 https://pkg.cloudflare.com/cloudflared any/main amd64 Packages\n"
}

const cfdLockOut = "dpkg: error: dpkg frontend lock was locked by another process with pid 1234"

// ── Reine Funktionen ──────────────────────────────────────────────────────

func TestCfdDpkgLocked(t *testing.T) {
	for _, s := range []string{cfdLockOut, "E: Could not get lock /var/lib/dpkg/lock-frontend", "Unable to acquire the dpkg frontend lock"} {
		if !cfdDpkgLocked(s) {
			t.Errorf("nicht erkannt: %s", s)
		}
	}
	if cfdDpkgLocked("dpkg: error processing archive x.deb (--install): trying to overwrite") {
		t.Error("anderer Fehler als belegt erkannt")
	}
	if !cfdHoldFailed("x\nPDH-CFD: hold-fehlgeschlagen\n") || cfdHoldFailed("ok") {
		t.Error("cfdHoldFailed")
	}
}

func TestCfdDebArgvRejectsForeignPath(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	good, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "deb"))
	if got := cfdDebArgv(good, true, false); len(got) != 7 || got[0] != "/bin/sh" || got[1] != "-c" || got[2] != cfdDebScript || got[3] != "pdh-cfd" || got[4] != good || got[5] != "1" || got[6] != "0" {
		t.Errorf("%q", got)
	}
	notf, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "notfall"))
	dir := filepath.Dir(good)
	for _, p := range []string{"/tmp/x.deb", notf, dir + string(filepath.Separator) + ".." + string(filepath.Separator) + "cloudflared-2026.12.0-amd64.deb", "; rm -rf /",
		filepath.Join(dir, "x; rm -rf /.deb"), "", filepath.Join(dir, "cloudflared-2026.12.0-amd64.deb") + "x"} {
		if got := cfdDebArgv(p, false, false); got != nil {
			t.Errorf("%q angenommen: %q", p, got)
		}
	}
}

func TestCfdEmergencyArgvRejectsForeignPath(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	good, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "notfall"))
	if got := cfdEmergencyArgv(good, "/usr/bin/cloudflared"); len(got) != 5 || got[0] != "install" || got[3] != good || got[4] != "/usr/bin/cloudflared" {
		t.Errorf("%q", got)
	}
	deb, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "deb"))
	dir := filepath.Dir(good)
	for _, p := range []string{"/tmp/x.notfall", deb, dir + string(filepath.Separator) + ".." + string(filepath.Separator) + "cloudflared-2026.12.0-amd64.notfall", "cloudflared-x.notfall"} {
		if got := cfdEmergencyArgv(p, "/usr/bin/cloudflared"); got != nil {
			t.Errorf("%q angenommen", p)
		}
	}
}

func TestCfdConsoleCmd(t *testing.T) {
	const r = " && sudo systemctl restart cloudflared"
	deb := cfdFile{Path: "/c/cloudflared-2026.11.2-amd64.deb"}
	if got := cfdConsoleCmd(cfdArtPackage, deb, "/usr/bin/cloudflared", "/usr/local/bin"); got != "sudo dpkg -i /c/cloudflared-2026.11.2-amd64.deb"+r {
		t.Error(got)
	}
	em := cfdFile{Path: "/c/cloudflared-2026.11.2-amd64.notfall", Emergency: true}
	if got := cfdConsoleCmd(cfdArtRepo, em, "/usr/bin/cloudflared", "/usr/local/bin"); got != "sudo install -m 0755 /c/cloudflared-2026.11.2-amd64.notfall /usr/bin/cloudflared"+r {
		t.Error(got)
	}
	bin := cfdFile{Path: "/c/cloudflared-2026.11.2-amd64.bin"}
	if got := cfdConsoleCmd(cfdArtBinary, bin, "/usr/bin/cloudflared", "/usr/local/bin"); got != "sudo install -m 0755 /c/cloudflared-2026.11.2-amd64.bin /usr/local/bin/cloudflared"+r {
		t.Error(got)
	}
}

// TestCfdDebScript: der feste Text und – wo eine Shell da ist – die Zweige mit Attrappen für apt-mark und dpkg.
func TestCfdDebScript(t *testing.T) {
	for _, must := range []string{"apt-mark showhold cloudflared", "apt-mark hold cloudflared", "apt-mark unhold cloudflared", "PDH-CFD: hold-fehlgeschlagen", "PDH-CFD: unhold-fehlgeschlagen", `dpkg -i "$1"`, `[ "$was" = 1 ]`} {
		if !strings.Contains(cfdDebScript, must) {
			t.Errorf("fehlt: %s", must)
		}
	}
	if strings.Contains(cfdDebScript, "set -e") {
		t.Error("set -e")
	}
	sh, err := exec.LookPath("sh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("keine POSIX-Shell")
	}
	run := func(held, dpkgFails, unholdFails bool, unhold, hold string) (string, int) {
		dir := t.TempDir()
		logf := filepath.Join(dir, "log")
		w := func(name, body string) {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		showhold := ""
		if held {
			showhold = "echo cloudflared"
		}
		unholdRC := "0"
		if unholdFails {
			unholdRC = "1"
		}
		w("apt-mark", `case "$1" in showhold) `+showhold+`;; unhold) echo unhold >>"`+logf+`"; exit `+unholdRC+`;; hold) echo hold >>"`+logf+`";; esac`)
		rc := "0"
		if dpkgFails {
			rc = "1"
		}
		w("dpkg", `echo dpkg >>"`+logf+`"; exit `+rc)
		cmd := exec.Command(sh, "-c", cfdDebScript, "pdh-cfd", "/x.deb", unhold, hold)
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, _ := cmd.CombinedOutput()
		code := cmd.ProcessState.ExitCode()
		b, _ := os.ReadFile(logf)
		return strings.Join(strings.Fields(string(b)), ",") + "|" + string(out), code
	}
	if got, rc := run(true, false, false, "1", "0"); got != "unhold,dpkg|" || rc != 0 {
		t.Errorf("aufheben, einspielen: %q %d", got, rc)
	}
	if got, rc := run(true, true, false, "1", "0"); got != "unhold,dpkg,hold|" || rc != 1 {
		t.Errorf("dpkg scheitert, Festhalten wird wiederhergestellt: %q %d", got, rc)
	}
	if got, rc := run(false, true, false, "1", "0"); got != "dpkg|" || rc != 1 {
		t.Errorf("nicht festgehalten: %q %d", got, rc)
	}
	if got, rc := run(true, false, false, "0", "0"); got != "dpkg|" || rc != 0 {
		t.Errorf("ohne Aufheben: %q %d", got, rc)
	}
	if got, rc := run(false, false, false, "0", "1"); got != "dpkg,hold|" || rc != 0 {
		t.Errorf("danach festhalten: %q %d", got, rc)
	}
	if got, rc := run(true, false, true, "1", "0"); !strings.Contains(got, "PDH-CFD: unhold-fehlgeschlagen") || strings.Contains(got, "dpkg") || rc != 3 {
		t.Errorf("Aufheben scheitert: %q %d", got, rc)
	}
}

func TestCfdSwapBinary(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	p, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "bin"))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("neues Programm"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(a.cfdBinDir, "cloudflared")
	if err := os.WriteFile(dst, []byte("altes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.cfdSwapBinary(cfdFile{Version: "2026.12.0", Path: p}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "neues Programm" {
		t.Errorf("%q", b)
	}
	if _, err := os.Stat(filepath.Join(a.cfdBinDir, ".cloudflared.pdh-neu")); err == nil {
		t.Error("Zwischendatei bleibt liegen")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o755 {
			t.Errorf("Rechte %v", fi.Mode())
		}
	}
	// fremde Quelle
	foreign := filepath.Join(t.TempDir(), "cloudflared-2026.12.0-amd64.bin")
	_ = os.WriteFile(foreign, []byte("x"), 0o600)
	if err := a.cfdSwapBinary(cfdFile{Path: foreign}); err == nil {
		t.Error("Datei außerhalb des Zwischenspeichers angenommen")
	}
}

// ── Einspielen, Neustart, Prüfung ─────────────────────────────────────────

func TestCfdUpdateSuccess(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.tunnel("2026.12.0", "4", 200)
	s.start("2026.12.0", false)
	j := s.run(20, 6*time.Second)
	if j.Outcome != cfdOutOK || j.Result != "cloudflared 2026.11.2 → 2026.12.0, Tunnel verbunden (4 Verbindungen)" {
		t.Fatalf("%+v", j)
	}
	if u := s.units(); len(u) != 1 || u[0] != s.key("2026.12.0", false, false) {
		t.Errorf("Einheiten: %q", u)
	}
	for _, c := range s.f.calls {
		if strings.HasPrefix(c, "systemctl restart") || strings.HasPrefix(c, "systemctl start") || strings.Contains(c, "enable") {
			t.Errorf("verbotener Aufruf: %s", c)
		}
	}
	if s.called("systemctl try-restart cloudflared") != 1 {
		t.Error("try-restart genau einmal")
	}
	_, st := s.a.cfdSnapshot()
	if st.Current.Version != "2026.12.0" || st.Previous.Version != "2026.11.2" || st.LastRun == nil || !st.LastRun.OK {
		t.Errorf("%+v", st)
	}
	if h := s.a.lockHolder(); h != "" {
		t.Errorf("Sperre %q", h)
	}
}

func TestCfdManualHoldOnlyAfterConfirm(t *testing.T) {
	s := newCfdSc(t)
	s.f.status = "hold ok installed"
	_, err := s.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	var nc *cfdNeedConfirm
	if !errors.As(err, &nc) {
		t.Fatalf("ohne Force: %v", err)
	}
	s.onUnit(s.key("2026.12.0", true, false), "2026.12.0", "", nil)
	s.tunnel("2026.12.0", "4", 200)
	j := s.start("2026.12.0", true)
	if !j.ManualHold {
		t.Error("ManualHold")
	}
	if j = s.run(20, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	if u := s.units(); len(u) != 1 || u[0] != s.key("2026.12.0", true, false) {
		t.Errorf("Einheiten: %q", u)
	}

	// vom PDH festgehalten: ohne Rückfrage, Festhalten wird aufgehoben
	s2 := newCfdSc(t)
	s2.f.status = "hold ok installed"
	s2.a.cfdStateUpdate(func(st *cfdState) { st.Held = true })
	s2.onUnit(s2.key("2026.12.0", true, false), "2026.12.0", "", nil)
	s2.tunnel("2026.12.0", "4", 200)
	if j := s2.start("2026.12.0", false); j.ManualHold {
		t.Error("ManualHold ohne Rückfrage")
	}
	if j := s2.run(20, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	if _, st := s2.a.cfdSnapshot(); st.Held {
		t.Error("Held bleibt")
	}
}

func TestCfdServiceStoppedNotStarted(t *testing.T) {
	s := newCfdSc(t)
	cfdSetSvc(s.f, "inactive")
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.start("2026.12.0", false)
	j := s.run(10, 6*time.Second)
	if j.Outcome != cfdOutOK || !strings.Contains(j.Result, "der Dienst war aus und bleibt aus") {
		t.Fatalf("%+v", j)
	}
	if s.called("systemctl try-restart") != 0 || s.called("systemctl start") != 0 {
		t.Error("Dienst wurde angefasst")
	}
}

func TestCfdNoConnectionRollsBack(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = "tunnel start --token eyJhbGciOiJIUzI1NiJ9abcdefghijklmnop\nverbindung fehlt\n"
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	s.f.on[s.key("2026.11.2", false, false)] = func() {
		s.setVersion("2026.11.2")
		_, port := cfdTunnelServer(t, 200, "4", "2026.11.2")
		s.a.cfdPorts = []int{port}
	}
	s.start("2026.12.0", false)
	j := s.run(60, 6*time.Second)
	if j.Outcome != cfdOutBack || j.Result != "2026.12.0 gescheitert: Tunnel ohne Verbindung nach 2 min – zurück auf 2026.11.2" {
		t.Fatalf("%+v", j)
	}
	if strings.Contains(j.Journal, "eyJhbGci") || !strings.Contains(j.Journal, "verbindung fehlt") {
		t.Errorf("Journal: %q", j.Journal)
	}
	_, st := s.a.cfdSnapshot()
	if len(st.Failed) != 1 || st.Failed[0].Version != "2026.12.0" || st.Current.Version != "2026.11.2" {
		t.Errorf("%+v", st)
	}
	if h := s.a.lockHolder(); h != "" {
		t.Errorf("Sperre %q", h)
	}
}

func TestCfdCheckRunningMismatch(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	// der Dienst läuft weiter mit der alten Version (verbunden), auch nach dem „Neustart“
	s.start("2026.12.0", false)
	j := s.run(60, 6*time.Second)
	if j.Outcome != cfdOutBack || !strings.Contains(j.Result, "Der Dienst läuft noch mit 2026.11.2 statt 2026.12.0") {
		t.Fatalf("%+v", j)
	}
}

func TestCfdCheckRunningUnknown(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			_, _ = w.Write([]byte(`{"status":"x","readyConnections":3}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	s.a.cfdPorts = []int{port}
	s.start("2026.12.0", false)
	j := s.run(20, 6*time.Second)
	if j.Outcome != cfdOutOK || j.Result != "cloudflared 2026.11.2 → 2026.12.0, Tunnel verbunden (3 Verbindungen; laufende Version nicht lesbar)" {
		t.Fatalf("%+v", j)
	}
}

func TestCfdCrashLoopRollsBackEarly(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	s.start("2026.12.0", false)
	for i := 0; i < 5; i++ { // bis zum Schritt „pruefen“
		if j, _ := s.a.cfdSnapshot(); j.Step == cfdStepCheck {
			break
		}
		s.a.cfdStep(t.Context())
	}
	if j, _ := s.a.cfdSnapshot(); j.Step != cfdStepCheck {
		t.Fatalf("%+v", j)
	}
	s.clk.add(10 * time.Second)
	s.show(1) // der Dienst ist neu gestartet
	s.a.cfdStep(t.Context())
	j, _ := s.a.cfdSnapshot()
	if j.Step != cfdStepRbCheck && j.Outcome == "" && j.Step != cfdStepRbRestart {
		t.Fatalf("kein sofortiger Rückfall: %+v", j)
	}
	if j.Reason != "Der Dienst ist nach dem Neustart abgestürzt" {
		t.Errorf("Grund %q", j.Reason)
	}
}

func TestCfdCheckServiceOnly(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	var ready atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ready.Add(1)
		w.WriteHeader(503)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	s.a.cfdPorts = []int{port}
	s.show(5) // der Dienst war schon in der Neustart-Schleife
	j := s.start("2026.12.0", true)
	if !j.ServiceOnly || j.ConnsBefore != -1 {
		t.Fatalf("%+v", j)
	}
	ready.Store(0)
	for i := 0; i < 40; i++ {
		if s.a.cfdStep(t.Context()) {
			break
		}
		j, _ = s.a.cfdSnapshot()
		if j.Step == cfdStepCheck && s.clk.now().Sub(j.StepAt) == 55*time.Second && j.Outcome == "" {
			break
		}
		s.clk.add(5 * time.Second)
	}
	j, _ = s.a.cfdSnapshot()
	if j.Outcome != "" || j.Step != cfdStepCheck {
		t.Fatalf("zu früh: %+v", j)
	}
	s.clk.add(5 * time.Second)
	s.a.cfdStep(t.Context())
	j, _ = s.a.cfdSnapshot()
	if j.Outcome != cfdOutOK || !strings.Contains(j.Result, "Dienst läuft (Verbindung nicht geprüft)") {
		t.Fatalf("nach 60 s: %+v", j)
	}
	if ready.Load() != 0 {
		t.Errorf("/ready wurde %d-mal gefragt", ready.Load())
	}
}

// ConnsBefore -1 heißt „keine Verbindungsprüfung“, auch ohne ServiceOnly.
func TestCfdConnsBeforeMinusOneNoConnectionCheck(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	s.start("2026.12.0", false)
	j, _ := s.a.cfdSnapshot()
	j.ConnsBefore = -1
	if err := s.a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	j = s.run(40, 6*time.Second)
	if j.Outcome != cfdOutOK || !strings.Contains(j.Result, "Verbindung nicht geprüft") {
		t.Fatalf("%+v", j)
	}
}

func TestCfdServiceOnlyRollbackBranch(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	s.a.cfdPorts = []int{port}
	s.start("2026.12.0", true) // ServiceOnly
	j := s.run(60, 5*time.Second)
	if j.Outcome != cfdOutBack {
		t.Fatalf("/ready nicht lesbar darf im Rückfall nicht „gestoert“ heißen: %+v", j)
	}
}

// ── Paketverwaltung belegt ────────────────────────────────────────────────

func TestCfdDpkgLockRetry(t *testing.T) {
	// dauernd belegt: mehr Wiederholungen als Versuche, Tries bleibt klein, Ende erst bei 5 min
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "", cfdLockOut, errors.New("exit status 2"))
	s.start("2026.12.0", false)
	maxTries := 0
	for i := 0; i < 60; i++ {
		if s.a.cfdStep(t.Context()) {
			break
		}
		if j, _ := s.a.cfdSnapshot(); j.Tries > maxTries {
			maxTries = j.Tries
		}
		s.clk.add(10 * time.Second)
	}
	j, st := s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || j.Result != "Paketverwaltung belegt – später erneut" || len(st.Failed) != 0 {
		t.Fatalf("%+v", j)
	}
	if n := len(s.units()); n < 30 || maxTries > 1 {
		t.Errorf("%d Einheiten, Tries bis %d", n, maxTries)
	}
	for _, u := range s.units() {
		if strings.Contains(u, " "+s.path("2026.11.2")+" ") {
			t.Error("Rückfall trotz unveränderter Pakete")
		}
	}
	if h := s.a.lockHolder(); h != "" {
		t.Errorf("Sperre %q", h)
	}

	// vier Minuten belegt, dann Erfolg
	s2 := newCfdSc(t)
	key := s2.key("2026.12.0", false, false)
	until := s2.clk.now().Add(4 * time.Minute)
	s2.f.out[key] = ""
	s2.f.on[key] = func() {
		s2.f.mu.Lock()
		defer s2.f.mu.Unlock()
		if s2.clk.now().Before(until) {
			s2.f.out[key], s2.f.err[key] = cfdLockOut, errors.New("exit status 2")
			return
		}
		delete(s2.f.err, key)
		s2.f.out[key] = ""
		s2.f.version = "2026.12.0"
		s2.f.out[s2.usr+" --version"] = cfdVer("2026.12.0")
	}
	s2.tunnel("2026.12.0", "2", 200)
	s2.start("2026.12.0", false)
	for i := 0; i < 60; i++ {
		s2.a.cfdStep(t.Context())
		if j, _ := s2.a.cfdSnapshot(); j.Step == cfdStepRestart {
			if j.Tries != 1 {
				t.Errorf("Tries %d", j.Tries)
			}
			break
		}
		s2.clk.add(10 * time.Second)
	}
	if j, _ := s2.a.cfdSnapshot(); j.Step != cfdStepRestart {
		t.Fatalf("%+v", j)
	}
	if j := s2.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}

	// nicht erkannter Fehler, nichts verändert: ohne Rückfall
	s3 := newCfdSc(t)
	s3.onUnit(s3.key("2026.12.0", false, false), "", "dpkg: error processing archive", errors.New("exit status 1"))
	s3.start("2026.12.0", false)
	j = s3.run(10, 6*time.Second)
	if j.Outcome != cfdOutFailed || j.Result != "Einspielen fehlgeschlagen – nichts geändert" {
		t.Fatalf("%+v", j)
	}
	if _, st := s3.a.cfdSnapshot(); len(st.Failed) != 0 {
		t.Errorf("Failed %+v", st.Failed)
	}
	if len(s3.units()) != 1 {
		t.Errorf("%q", s3.units())
	}
}

func TestCfdRollbackDpkgLockRetry(t *testing.T) {
	mk := func(lockFor time.Duration) *cfdSc {
		s := newCfdSc(t)
		s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
		key := s.key("2026.11.2", false, false)
		until := s.clk.now().Add(lockFor)
		s.f.out[key] = ""
		s.f.on[key] = func() {
			s.f.mu.Lock()
			defer s.f.mu.Unlock()
			if s.clk.now().Before(until) {
				s.f.out[key], s.f.err[key] = cfdLockOut, errors.New("exit status 2")
				return
			}
			delete(s.f.err, key)
			s.f.out[key] = ""
			s.f.version = "2026.11.2"
			s.f.out[s.usr+" --version"] = cfdVer("2026.11.2")
		}
		s.tunnel("2026.11.2", "2", 200)
		return s
	}
	// 90 s belegt, dann Erfolg
	s := mk(90 * time.Second)
	s.start("2026.12.0", false)
	maxRb := 0
	for i := 0; i < 80; i++ {
		if s.a.cfdStep(t.Context()) {
			break
		}
		if j, _ := s.a.cfdSnapshot(); j.RbTries > maxRb {
			maxRb = j.RbTries
		}
		s.clk.add(10 * time.Second)
	}
	j, _ := s.a.cfdSnapshot()
	if j.Outcome != cfdOutBack || maxRb > 1 {
		t.Fatalf("%+v RbTries bis %d", j, maxRb)
	}
	if n := s.called("unit /bin/sh -c " + cfdDebScript + " pdh-cfd " + s.path("2026.11.2")); n < 4 {
		t.Errorf("nur %d Wiederholungen", n)
	}
	// dauernd belegt: nach 2 min gestört
	s2 := mk(time.Hour)
	s2.start("2026.12.0", false)
	for i := 0; i < 80; i++ {
		if s2.a.cfdStep(t.Context()) {
			break
		}
		s2.clk.add(10 * time.Second)
	}
	j, _ = s2.a.cfdSnapshot()
	if j.Outcome != cfdOutBroken || !strings.HasPrefix(j.ConsoleCmd, "sudo dpkg -i "+s2.path("2026.11.2")) {
		t.Fatalf("%+v", j)
	}
	if _, st := s2.a.cfdSnapshot(); len(st.Failed) != 1 {
		t.Errorf("Failed %+v", st.Failed)
	}
}

func TestCfdRollbackLockClockStartsFresh(t *testing.T) {
	s := newCfdSc(t)
	updKey := s.key("2026.12.0", false, false)
	s.f.out[updKey] = cfdLockOut
	s.f.err[updKey] = errors.New("exit status 2")
	s.start("2026.12.0", false)
	// vier Minuten Sperre im Schritt „einspielen“, dann ändert sich die Welt: Einspielen verändert, scheitert
	for i := 0; i < 24; i++ {
		s.a.cfdStep(t.Context())
		s.clk.add(10 * time.Second)
	}
	if j, _ := s.a.cfdSnapshot(); j.LockSince.IsZero() || j.Step != cfdStepInstall {
		t.Fatalf("%+v", j)
	}
	s.onUnit(updKey, "2026.12.0", "x", errors.New("exit status 1"))
	rbKey := s.key("2026.11.2", false, false)
	s.f.out[rbKey] = cfdLockOut
	s.f.err[rbKey] = errors.New("exit status 2")
	s.run(3, 10*time.Second)
	j, _ := s.a.cfdSnapshot()
	if j.Step != cfdStepRbInstall || j.Outcome != "" {
		t.Fatalf("Rückfall darf nicht sofort aufgeben: %+v", j)
	}
}

// ── Fehler beim Einspielen ────────────────────────────────────────────────

func TestCfdInstallErrorRollsBackWithDpkg(t *testing.T) {
	for _, art := range []string{cfdArtRepo, cfdArtPackage} {
		s := newCfdSc(t)
		held := art == cfdArtRepo
		if held {
			s.repo()
			s.f.status = "hold ok installed"
			s.a.cfdStateUpdate(func(st *cfdState) { st.Held = true })
		}
		s.onUnit(s.key("2026.12.0", held, false), "", "x", errors.New("exit status 1"))
		s.f.on[s.key("2026.12.0", held, false)] = func() { s.f.mu.Lock(); s.f.status = "install ok half-installed"; s.f.mu.Unlock() }
		s.onUnit(s.key("2026.11.2", held, held), "2026.11.2", "", nil)
		s.f.on[s.key("2026.11.2", held, held)] = func() {
			s.setVersion("2026.11.2")
			s.f.mu.Lock()
			s.f.status = "install ok installed"
			if held {
				s.f.status = "hold ok installed"
			}
			s.f.mu.Unlock()
		}
		s.tunnel("2026.11.2", "3", 200)
		s.start("2026.12.0", false)
		j := s.run(40, 6*time.Second)
		if j.Outcome != cfdOutBack || !strings.HasPrefix(j.Result, "2026.12.0 gescheitert: Einspielen fehlgeschlagen") {
			t.Fatalf("%s: %+v", art, j)
		}
		if _, st := s.a.cfdSnapshot(); st.Held != held {
			t.Errorf("%s: Held %v", art, st.Held)
		}
		if u := s.units(); len(u) != 2 || u[1] != s.key("2026.11.2", held, held) {
			t.Errorf("%s: %q", art, u)
		}
	}
}

func TestCfdLockAfterUnholdRestoresHold(t *testing.T) {
	s := newCfdSc(t)
	s.repo()
	s.f.status = "hold ok installed"
	s.a.cfdStateUpdate(func(st *cfdState) { st.Held = true })
	key := s.key("2026.12.0", true, false)
	s.f.out[key], s.f.err[key] = cfdLockOut, errors.New("exit status 2")
	// das Skript stellt nach dem Scheitern von dpkg das Festhalten wieder her
	s.f.on[key] = func() { s.f.mu.Lock(); s.f.status = "hold ok installed"; s.f.mu.Unlock() }
	s.start("2026.12.0", false)
	s.run(5, 10*time.Second)
	if _, st := s.a.cfdSnapshot(); !st.Held {
		t.Error("Held verloren")
	}
	if j, _ := s.a.cfdSnapshot(); j.Outcome != "" || j.Step != cfdStepInstall {
		t.Errorf("%+v", j)
	}
}

func TestCfdRepoHoldAfterRollback(t *testing.T) {
	s := newCfdSc(t)
	s.repo()
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	rb := s.key("2026.11.2", false, true)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.f.on[rb] = func() { s.setVersion("2026.11.2"); s.f.mu.Lock(); s.f.status = "hold ok installed"; s.f.mu.Unlock() }
	s.late = func() { s.tunnel("2026.12.0", "0", 503) } // Update scheitert an der Prüfung
	s.f.on[s.key("2026.11.2", false, true)] = func() {
		s.setVersion("2026.11.2")
		s.f.mu.Lock()
		s.f.status = "hold ok installed"
		s.f.mu.Unlock()
		_, port := cfdTunnelServer(t, 200, "4", "2026.11.2")
		s.a.cfdPorts = []int{port}
	}
	s.start("2026.12.0", false)
	j := s.run(60, 6*time.Second)
	if j.Outcome != cfdOutBack {
		t.Fatalf("%+v", j)
	}
	if _, st := s.a.cfdSnapshot(); !st.Held {
		t.Error("nach dem Rückfall muss das Festhalten stehen")
	}
	if inst := s.a.cfdDetect(t.Context()); inst.Art != cfdArtRepo || !inst.Held {
		t.Errorf("%+v", inst)
	}

	// neuer Auftrag danach: ohne Rückfrage, hebt das Festhalten auf
	s.onUnit(s.key("2026.12.0", true, false), "2026.12.0", "", nil)
	s.tunnel("2026.12.0", "4", 200)
	s.setVersion("2026.11.2")
	req := cfdUpdateReq("2026.12.0")
	req.Force = true // die Version ist schon einmal gescheitert; die Rückfrage zum Festhalten entfällt
	if _, err := s.a.startCfdJob(t.Context(), req); err != nil {
		t.Fatalf("neuer Auftrag: %v", err)
	}
	s.a.cfdStep(t.Context())
	j = s.run(30, 6*time.Second)
	if j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	u := s.units()
	if u[len(u)-1] != s.key("2026.12.0", true, false) {
		t.Errorf("%q", u)
	}
}

func TestCfdRollbackHoldFails(t *testing.T) {
	s := newCfdSc(t)
	s.repo()
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	rb := s.key("2026.11.2", false, true)
	s.f.out[rb] = "PDH-CFD: hold-fehlgeschlagen\n"
	s.f.on[rb] = func() {
		s.setVersion("2026.11.2")
		_, port := cfdTunnelServer(t, 200, "4", "2026.11.2")
		s.a.cfdPorts = []int{port}
	}
	s.start("2026.12.0", false)
	j := s.run(60, 6*time.Second)
	if j.Outcome != cfdOutBack || !strings.HasSuffix(j.Result, "(festhalten nicht möglich)") {
		t.Fatalf("%+v", j)
	}
	if _, st := s.a.cfdSnapshot(); st.Held {
		t.Error("Held trotz Fehler")
	}
}

func TestCfdRollbackPersistFail(t *testing.T) {
	s := newCfdSc(t)
	var fail atomic.Bool
	s.a.stateWrite = func(path string, v any) error {
		if fail.Load() && path == cfdJobFile() {
			return errors.New("Platte voll")
		}
		return writeStateJSON(path, v)
	}
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
	s.f.on[s.key("2026.12.0", false, false)] = func() { s.setVersion("2026.12.0"); fail.Store(true) }
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	s.tunnel("2026.11.2", "3", 200)
	s.start("2026.12.0", false)
	j := s.run(30, 6*time.Second)
	if j.Outcome != cfdOutBack {
		t.Fatalf("%+v", j)
	}
	if n := s.called(s.key("2026.11.2", false, false)); n != 1 {
		t.Errorf("Rückfall-Einheit %d-mal", n)
	}
}

func TestCfdRollbackFailuresNeverFailedOutcome(t *testing.T) {
	cases := map[string]func(s *cfdSc){
		"Einheit scheitert": func(s *cfdSc) {
			s.onUnit(s.key("2026.11.2", false, false), "", "x", errors.New("exit status 1"))
		},
		"Datei weg": func(s *cfdSc) {
			s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
			s.f.on[s.key("2026.12.0", false, false)] = func() {
				s.setVersion("2026.12.0")
				_ = os.WriteFile(s.path("2026.11.2"), []byte("kaputt"), 0o600)
			}
		},
		"falsche Version": func(s *cfdSc) { s.onUnit(s.key("2026.11.2", false, false), "2026.12.0", "", nil) },
	}
	for name, setup := range cases {
		s := newCfdSc(t)
		s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
		setup(s)
		s.start("2026.12.0", false)
		j := s.run(60, 6*time.Second)
		if j.Outcome != cfdOutBroken || j.ConsoleCmd == "" {
			t.Errorf("%s: %+v", name, j)
		}
		if n := s.called("unit /bin/sh -c " + cfdDebScript + " pdh-cfd " + s.path("2026.11.2")); n > 1 {
			t.Errorf("%s: %d Rückfall-Einheiten", name, n)
		}
		if _, st := s.a.cfdSnapshot(); len(st.Failed) != 1 {
			t.Errorf("%s: Failed %+v", name, st.Failed)
		}
		if h := s.a.lockHolder(); h != "" {
			t.Errorf("%s: Sperre %q", name, h)
		}
	}
}

func TestCfdRollbackRunsUnitEvenIfVersionMatches(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	s.start("2026.12.0", false)
	for i := 0; i < 6; i++ {
		s.a.cfdStep(t.Context())
		s.clk.add(6 * time.Second)
	}
	s.setVersion("2026.11.2") // --version meldet schon den Rückweg
	s.tunnel("2026.11.2", "2", 200)
	j := s.run(60, 6*time.Second)
	if j.Outcome != cfdOutBack {
		t.Fatalf("%+v", j)
	}
	if n := s.called(s.key("2026.11.2", false, false)); n != 1 {
		t.Errorf("Rückfall-Einheit %d-mal", n)
	}
}

func TestCfdPersistFailNoInstall(t *testing.T) {
	s := newCfdSc(t)
	s.start("2026.12.0", false)
	s.a.stateWrite = func(path string, v any) error {
		if path == cfdJobFile() {
			return errors.New("Platte voll")
		}
		return writeStateJSON(path, v)
	}
	s.a.cfdStep(t.Context())
	j, _ := s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, osNotSavedMsg) {
		t.Fatalf("%+v", j)
	}
	if len(s.units()) != 0 {
		t.Errorf("trotzdem eingespielt: %q", s.units())
	}
}

func TestCfdInstallTooLongUnclear(t *testing.T) {
	s := newCfdSc(t)
	key := s.key("2026.12.0", false, false)
	s.f.out[key], s.f.err[key] = "", &osUnitRunning{Unit: "pdh-cfd-einspielen-1", Action: "cloudflared"}
	var active atomic.Bool
	active.Store(true)
	s.a.osUnitActive = func(context.Context, string) bool { return active.Load() }
	s.start("2026.12.0", false)
	s.a.cfdStep(t.Context()) // Einheit gestartet, läuft
	for i := 0; i < 3; i++ {
		s.clk.add(5 * time.Minute)
		s.a.cfdStep(t.Context())
	}
	if j, _ := s.a.cfdSnapshot(); j.Outcome != "" {
		t.Fatalf("nach 15 min noch nicht unklar: %+v", j)
	}
	if n := len(s.units()); n != 1 {
		t.Fatalf("%d Einheiten", n)
	}
	s.clk.add(2 * time.Minute)
	s.a.cfdStep(t.Context())
	j, _ := s.a.cfdSnapshot()
	if j.Outcome != cfdOutUnclear || !strings.HasPrefix(j.ConsoleCmd, "sudo dpkg -i ") {
		t.Fatalf("%+v", j)
	}
	if h := s.a.lockHolder(); h != lockCloudflared {
		t.Errorf("Sperre muss bis zum Ende der Einheit bleiben: %q", h)
	}
	active.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for s.a.lockHolder() != "" {
		if time.Now().After(deadline) {
			t.Fatal("Sperre wird nicht frei")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ── Wiederaufnahme ────────────────────────────────────────────────────────

func TestCfdResumeEachStep(t *testing.T) {
	// einspielen, Einheit läuft: kein zweiter Aufruf
	s := newCfdSc(t)
	var active atomic.Bool
	active.Store(true)
	s.a.osUnitActive = func(context.Context, string) bool { return active.Load() }
	j := s.start("2026.12.0", false)
	j.Unit, j.UnitAt = "pdh-cfd-einspielen-9", s.clk.now()
	if err := s.a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	s.a.cfdStep(t.Context())
	if len(s.units()) != 0 {
		t.Fatalf("zweite Einheit: %q", s.units())
	}
	// beendet, Version = Ziel → neustart
	active.Store(false)
	s.setVersion("2026.12.0")
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Step != cfdStepRestart || len(s.units()) != 0 {
		t.Fatalf("%+v", j)
	}
	// neustart mit was_running: try-restart einmal, dann pruefen
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Step != cfdStepCheck || s.called("systemctl try-restart") != 1 {
		t.Fatalf("%+v", j)
	}
	// pruefen mit StepAt = jetzt − 100 s: Rückfall nach weiteren 21 s ohne Verbindung (Frist nicht neu)
	s.tunnel("2026.12.0", "0", 503)
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	j, _ = s.a.cfdSnapshot()
	j.StepAt = s.clk.now().Add(-100 * time.Second)
	if err := s.a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	s.clk.add(10 * time.Second)
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Step != cfdStepCheck {
		t.Fatalf("zu früh: %+v", j)
	}
	s.clk.add(11 * time.Second)
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Step == cfdStepCheck {
		t.Fatalf("Rückfall nach Frist fehlt: %+v", j)
	}
}

func TestCfdResumeInstallEndedOldVersionOneNewTry(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.tunnel("2026.12.0", "2", 200)
	j := s.start("2026.12.0", false)
	j.Unit, j.UnitAt, j.Tries = "pdh-cfd-einspielen-9", s.clk.now(), 1
	if err := s.a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	s.a.osUnitActive = func(context.Context, string) bool { return false }
	s.a.cfdStep(t.Context()) // Version alt: genau ein neuer Versuch
	if len(s.units()) != 1 {
		t.Fatalf("%q", s.units())
	}
	if j, _ := s.a.cfdSnapshot(); j.Tries != 2 || j.Step != cfdStepRestart {
		t.Errorf("%+v", j)
	}
}

func TestCfdResumeRollbackSteps(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
	rb := s.key("2026.11.2", false, false)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.tunnel("2026.11.2", "2", 200)
	j := s.start("2026.12.0", false)
	var active atomic.Bool
	active.Store(true)
	s.a.osUnitActive = func(context.Context, string) bool { return active.Load() }
	j.Step, j.Unit, j.UnitAt, j.Reason, j.RbTries = cfdStepRbInstall, "pdh-cfd-rueck-9", s.clk.now(), "Test", 1
	j.StepAt = s.clk.now()
	if err := s.a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	s.a.cfdStep(t.Context())
	if len(s.units()) != 0 {
		t.Fatalf("läuft noch: %q", s.units())
	}
	// beendet mit der Zielversion → ein weiterer Versuch (RbTries 2), der klappt
	active.Store(false)
	s.setVersion("2026.12.0")
	s.a.cfdStep(t.Context())
	if len(s.units()) != 1 {
		t.Fatalf("%q", s.units())
	}
	if j, _ := s.a.cfdSnapshot(); j.Step != cfdStepRbRestart || j.RbTries != 2 {
		t.Fatalf("%+v", j)
	}
	s.a.cfdStep(t.Context())
	if s.called("systemctl try-restart") != 1 {
		t.Error("rueck-neustart")
	}
	j, _ = s.a.cfdSnapshot()
	if j.Step != cfdStepRbCheck {
		t.Fatalf("%+v", j)
	}
	s.clk.add(6 * time.Second)
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Outcome != cfdOutBack {
		t.Fatalf("%+v", j)
	}

	// beendet mit der Zielversion, aber schon zwei Versuche: gestoert
	s2 := newCfdSc(t)
	s2.onUnit(s2.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
	j2 := s2.start("2026.12.0", false)
	s2.a.osUnitActive = func(context.Context, string) bool { return false }
	j2.Step, j2.Unit, j2.Reason, j2.RbTries = cfdStepRbInstall, "pdh-cfd-rueck-9", "Test", 2
	_ = s2.a.cfdPut(j2)
	s2.setVersion("2026.12.0")
	s2.a.cfdStep(t.Context())
	if j, _ := s2.a.cfdSnapshot(); j.Outcome != cfdOutBroken || len(s2.units()) != 0 {
		t.Fatalf("%+v", j)
	}
}

func TestCfdResumeAfterReboot(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	j := s.start("2026.12.0", false)
	j.Step, j.BootID, j.NRestarts = cfdStepCheck, "boot-A", 7
	j.StepAt = s.clk.now().Add(-time.Hour)
	_ = s.a.cfdPut(j)
	s.a.bootID = func() string { return "boot-B" }
	s.a.cfdStep(t.Context())
	j, _ = s.a.cfdSnapshot()
	if j.Outcome != "" || j.Step != cfdStepCheck || j.BootID != "boot-B" || j.NRestarts != 0 || s.clk.now().Sub(j.StepAt) != 0 {
		t.Fatalf("neue Frist erwartet: %+v", j)
	}
}

func TestCfdResumeInstallMaxTries(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.11.2", false, false), "2026.11.2", "", nil)
	s.tunnel("2026.11.2", "2", 200)
	j := s.start("2026.12.0", false)
	s.a.osUnitActive = func(context.Context, string) bool { return false }
	// dreimal beendete Einheit ohne Ergebnis; der Paketstatus ist halb installiert
	s.f.status = "install ok half-installed"
	j.Unit, j.Tries = "pdh-cfd-einspielen-9", cfdMaxTries
	_ = s.a.cfdPut(j)
	s.a.cfdStep(t.Context())
	for _, u := range s.units() {
		if strings.Contains(u, s.path("2026.12.0")) {
			t.Fatalf("viertes dpkg: %s", u)
		}
	}
	if j, _ := s.a.cfdSnapshot(); j.Step != cfdStepRbInstall && j.Step != cfdStepRbRestart {
		t.Fatalf("Rückfall erwartet: %+v", j)
	}
}

// Ohne Sperre (nach dem Neustart des Agenten von jemand anderem gehalten) wird nichts eingespielt; nach
// cfdLockMax endet der Auftrag, ohne dass etwas verändert wurde.
func TestCfdAdvanceLockTimeout(t *testing.T) {
	s := newCfdSc(t)
	s.start("2026.12.0", false)
	// die Sperre des Auftrags wird „verloren“, ein anderer hält sie
	s.a.cfd.mu.Lock()
	rel := s.a.cfd.release
	s.a.cfd.release = nil
	s.a.cfd.mu.Unlock()
	rel()
	hold, busy := s.a.lockTryExclusive(lockESPHome)
	if busy != "" {
		t.Fatal(busy)
	}
	defer hold()
	s.a.cfdStep(t.Context())
	if len(s.units()) != 0 {
		t.Fatal("ohne Sperre eingespielt")
	}
	s.clk.add(6 * time.Minute)
	s.a.cfdStep(t.Context())
	j, _ := s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || len(s.units()) != 0 {
		t.Fatalf("%+v", j)
	}
}

func TestCfdInstallProgramBinary(t *testing.T) {
	s := newCfdSc(t)
	a := s.a
	// Art Programm: keine Einheit, das Programm wird getauscht
	p, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "bin"))
	if _, err := a.cfdCache(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("neu"), 0o700); err != nil {
		t.Fatal(err)
	}
	h, _ := cfdHashFile(p)
	file := cfdFile{Version: "2026.12.0", Path: p, SHA256: h, Kind: "bin"}
	j := cfdJob{Art: cfdArtBinary, Unit: "pdh-cfd-einspielen-1"}
	pending, out, err := a.cfdInstallFile(t.Context(), &j, file, false)
	if pending || out != nil || err != nil {
		t.Fatalf("%v %q %v", pending, out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(a.cfdBinDir, "cloudflared")); string(b) != "neu" {
		t.Errorf("%q", b)
	}
	if len(s.units()) != 0 {
		t.Error("Einheit für ein loses Programm")
	}
}

// Prüfung Aufgabe 5, W1: wird die Ziel-.deb nach dem Laden verändert, startet keine Einheit.
func TestCfdInstallRefusesChangedTargetFile(t *testing.T) {
	s := newCfdSc(t)
	j := s.start("2026.12.0", false)
	if err := os.WriteFile(j.File.Path, []byte("verändert"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.a.cfdStep(t.Context())
	j, _ = s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || len(s.units()) != 0 {
		t.Fatalf("%+v", j)
	}
	if _, st := s.a.cfdSnapshot(); len(st.Failed) != 0 {
		t.Errorf("Failed %+v", st.Failed)
	}
}

// Prüfung Aufgabe 5, K: die Frist für die fehlende Sperre läuft ab deren Verlust, nicht ab StepAt.
func TestCfdLockClockStartsWhenLockMissing(t *testing.T) {
	s := newCfdSc(t)
	s.start("2026.12.0", false)
	s.clk.add(10 * time.Minute) // der Schritt ist längst alt
	s.a.cfd.mu.Lock()
	rel := s.a.cfd.release
	s.a.cfd.release = nil
	s.a.cfd.mu.Unlock()
	rel()
	hold, busy := s.a.lockTryExclusive(lockESPHome)
	if busy != "" {
		t.Fatal(busy)
	}
	defer hold()
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Outcome != "" {
		t.Fatalf("sofort beendet: %+v", j)
	}
	s.clk.add(6 * time.Minute)
	s.a.cfdStep(t.Context())
	if j, _ := s.a.cfdSnapshot(); j.Outcome != cfdOutFailed {
		t.Fatalf("nach 5 min: %+v", j)
	}
}

// Prüfung Aufgabe 5, K: die Ausgabe einer beendeten Einheit ohne Ergebnis kommt geschwärzt ins Protokoll.
func TestCfdResumeLogsEndedUnitOutput(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	j := s.start("2026.12.0", false)
	j.Unit, j.UnitAt = "pdh-cfd-einspielen-9", s.clk.now()
	_ = s.a.cfdPut(j)
	s.a.osUnitActive = func(context.Context, string) bool { return false }
	_ = os.MkdirAll(s.a.cfdOutDir, 0o700)
	_ = os.WriteFile(filepath.Join(s.a.cfdOutDir, "pdh-cfd-einspielen-9.out"), []byte("dpkg: Fehler --token eyJhbGciOiJIUzI1NiJ9abcdefghijklmnop\n"), 0o600)
	var buf strings.Builder
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s.a.cfdStep(t.Context())
	if !strings.Contains(buf.String(), "dpkg: Fehler") || strings.Contains(buf.String(), "eyJhbGci") {
		t.Errorf("Protokoll: %s", buf.String())
	}
}

// Prüfung Aufgabe 5: die Frist „Sperre fehlt“ endet mit dem Auftrag und beginnt mit einem neuen nicht von vorn.
func TestCfdNoLockClockClearedAtEndAndStart(t *testing.T) {
	s := newCfdSc(t)
	s.start("2026.12.0", false)
	s.a.cfd.mu.Lock()
	s.a.cfd.noLockAt = s.a.now().Add(-time.Hour)
	s.a.cfd.mu.Unlock()
	j, _ := s.a.cfdSnapshot()
	s.a.cfdFinish(&j, cfdOutFailed, "Test")
	s.a.cfd.mu.Lock()
	z := s.a.cfd.noLockAt
	s.a.cfd.mu.Unlock()
	if !z.IsZero() {
		t.Errorf("nach cfdFinish: %v", z)
	}
	s.a.cfd.mu.Lock()
	s.a.cfd.noLockAt = s.a.now().Add(-time.Hour)
	s.a.cfd.mu.Unlock()
	if _, err := s.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	s.a.cfd.mu.Lock()
	z = s.a.cfd.noLockAt
	s.a.cfd.mu.Unlock()
	if !z.IsZero() {
		t.Errorf("nach neuem Auftrag: %v", z)
	}
}

// W1: ein von Hand gesetztes Festhalten wird nach einem Rückfall nicht zum „PDH-Festhalten“ – das nächste
// Update fragt wieder.
func TestCfdManualHoldStaysManualAfterRollback(t *testing.T) {
	s := newCfdSc(t)
	s.repo()
	s.f.status = "hold ok installed"
	s.onUnit(s.key("2026.12.0", true, false), "2026.12.0", "", nil)
	rb := s.key("2026.11.2", true, true)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.f.on[rb] = func() {
		s.setVersion("2026.11.2")
		_, port := cfdTunnelServer(t, 200, "4", "2026.11.2")
		s.a.cfdPorts = []int{port}
	}
	s.tunnel("2026.11.2", "4", 200)
	s.late = func() { s.tunnel("2026.12.0", "0", 503) }
	j := s.start("2026.12.0", true)
	if !j.ManualHold {
		t.Fatal("ManualHold")
	}
	j = s.run(60, 6*time.Second)
	if j.Outcome != cfdOutBack {
		t.Fatalf("%+v", j)
	}
	if _, st := s.a.cfdSnapshot(); st.Held {
		t.Error("von Hand festgehalten, aber als PDH-Festhalten gemerkt")
	}
	s.setVersion("2026.11.2")
	_, err := s.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	var nc *cfdNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "von Hand festgehalten") {
		t.Fatalf("nächstes Update fragt nicht nach dem Festhalten: %v", err)
	}
}

// K2: Lief der Dienst vor dem Auftrag und ist nach einem Fehlschlag aus, startet der Agent ihn wieder – nie einen
// vorher gestoppten.
func TestCfdServiceRestartedAfterFailure(t *testing.T) {
	failUnit := func(s *cfdSc) {
		key := s.key("2026.12.0", false, false)
		s.onUnit(key, "", "x", errors.New("exit status 1"))
		s.f.on[key] = func() { cfdSetSvc(s.f, "inactive") } // das Paket hat den Dienst gestoppt, die Version blieb
	}
	t.Run("nichts geändert, lief vorher", func(t *testing.T) {
		s := newCfdSc(t)
		failUnit(s)
		s.f.out["systemctl start cloudflared"] = ""
		s.f.on["systemctl start cloudflared"] = func() { cfdSetSvc(s.f, "active") }
		s.start("2026.12.0", false)
		j := s.run(30, 6*time.Second)
		if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "nichts geändert") {
			t.Fatalf("%+v", j)
		}
		if n := s.called("systemctl start cloudflared"); n != 1 {
			t.Errorf("Dienst %d-mal gestartet", n)
		}
	})
	t.Run("war vorher aus", func(t *testing.T) {
		s := newCfdSc(t)
		cfdSetSvc(s.f, "inactive")
		failUnit(s)
		s.f.out["systemctl start cloudflared"] = ""
		s.start("2026.12.0", false)
		j := s.run(30, 6*time.Second)
		if j.Outcome != cfdOutFailed {
			t.Fatalf("%+v", j)
		}
		if n := s.called("systemctl start"); n != 0 {
			t.Errorf("gestoppter Dienst gestartet (%d)", n)
		}
	})
	t.Run("nach dem Rückfall", func(t *testing.T) {
		s := newCfdSc(t)
		s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
		rb := s.key("2026.11.2", false, false)
		s.onUnit(rb, "2026.11.2", "", nil)
		s.f.on[rb] = func() { // der Rückweg lässt den Dienst gestoppt zurück
			s.setVersion("2026.11.2")
			cfdSetSvc(s.f, "inactive")
			s.tunnel("2026.11.2", "4", 200)
		}
		s.f.out["systemctl start cloudflared"] = ""
		s.f.on["systemctl start cloudflared"] = func() { cfdSetSvc(s.f, "active") }
		s.late = func() { s.tunnel("2026.12.0", "0", 503) }
		s.start("2026.12.0", false)
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBack {
			t.Fatalf("%+v", j)
		}
		if n := s.called("systemctl start cloudflared"); n != 1 {
			t.Errorf("Dienst %d-mal gestartet", n)
		}
	})
}

// K6: nach dem Sperren wird die installierte Version noch einmal geprüft – kein unbemerktes Downgrade.
func TestCfdVersionChangedBeforeInstallRefused(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.a.cfdBeforeInstall = func() { s.setVersion("2026.12.1") } // jemand hat inzwischen etwas Neueres eingespielt
	if _, err := s.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	s.a.cfdStep(t.Context())
	j, _ := s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "nichts geändert") {
		t.Fatalf("%+v", j)
	}
	if u := s.units(); len(u) != 0 {
		t.Errorf("trotzdem eingespielt: %q", u)
	}
	if h := s.a.lockHolder(); h != "" {
		t.Errorf("Sperre %q", h)
	}
}

// K8: die Tunnelprüfung folgt keinen Weiterleitungen (ein fremder Dienst darf keinen gesunden Tunnel vortäuschen).
func TestCfdQueryPortNoRedirect(t *testing.T) {
	good, _ := cfdTunnelServer(t, 200, "4", "2026.11.2")
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, good.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(redir.Close)
	u, _ := url.Parse(redir.URL)
	port, _ := strconv.Atoi(u.Port())
	a := &updateAgent{cfdHost: "127.0.0.1"}
	if ans, ok := a.cfdQueryPort(t.Context(), port); ok {
		t.Errorf("Weiterleitung gilt als Tunnel: %+v", ans)
	}
}

// K8: Verbindungen allein genügen nicht – der Dienst selbst muss aktiv sein.
func TestCfdCheckNeedsActiveService(t *testing.T) {
	s := newCfdSc(t)
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.tunnel("2026.11.2", "4", 200)
	s.late = func() {
		s.tunnel("2026.12.0", "4", 200) // ein Tunnel antwortet, der Dienst ist aber nicht aktiv
		cfdSetSvc(s.f, "inactive")
	}
	s.start("2026.12.0", false)
	j := s.run(60, 6*time.Second)
	if j.Outcome == cfdOutOK {
		t.Fatalf("Erfolg trotz inaktivem Dienst: %+v", j)
	}
}
