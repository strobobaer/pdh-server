package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/inet"
)

func inetTestCA(t *testing.T, name string) inet.Cert {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	l, err := inet.ParseCerts(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return l[0]
}

type inetFixture struct {
	a      *updateAgent
	root   string
	calls  [][]string
	active map[string]bool
}

func newInetFixture(t *testing.T) *inetFixture {
	f := &inetFixture{root: t.TempDir(), active: map[string]bool{}}
	f.a = &updateAgent{mode: "systemd", token: strings.Repeat("x", 32), inetRoot: f.root, osOutDir: t.TempDir(), repoDir: t.TempDir(),
		osUnitActive: func(_ context.Context, u string) bool { return f.active[u] },
		osCmd: func(name string, args ...string) *exec.Cmd {
			f.calls = append(f.calls, append([]string{name}, args...))
			return exec.Command(os.Args[0], "-test.run=^$")
		}}
	return f
}

func (f *inetFixture) put(t *testing.T, path, body string) {
	t.Helper()
	p := filepath.Join(f.root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *inetFixture) do(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	f.a.inetRoutes(mux)
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+f.a.token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestInetApply(t *testing.T) {
	ca, ca2 := inetTestCA(t, "Firewall"), inetTestCA(t, "Neu")
	add := map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}, "docker": true, "by": "Max $HOME %n"}

	f := newInetFixture(t)
	code, out := f.do(t, "POST", "/v1/internet/apply", add)
	if code != http.StatusAccepted || out["ok"] != true {
		t.Fatalf("%d %v", code, out)
	}
	if len(f.calls) != 1 || !strings.Contains(strings.Join(f.calls[0], " "), "--unit=pdh-internet-anwenden") || strings.Contains(strings.Join(f.calls[0], " "), "HOME") {
		t.Fatalf("Aufruf: %v", f.calls)
	}
	job, _ := os.ReadFile(filepath.Join(f.root, "run/pdh-internet/auftrag"))
	for _, want := range []string{"by=Max HOME n\n", "docker=1\n", "frist=300\n", "action=add\n"} {
		if !strings.Contains(string(job), want) {
			t.Errorf("Auftrag ohne %q:\n%s", want, job)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "run/pdh-internet/neu/pdh-internet-"+ca.Fingerprint+".crt")); err != nil {
		t.Error(err)
	}
	if s, _ := os.ReadFile(filepath.Join(f.root, "run/pdh-internet/pdh-internet.sh")); bytes.Contains(s, []byte("\r")) || !bytes.HasPrefix(s, []byte("#!/usr/bin/env bash\n")) {
		t.Error("Skript mit falschen Zeilenenden")
	}

	for name, c := range map[string]struct {
		prep func(f *inetFixture)
		body map[string]any
		code int
		want string
	}{
		"Verbund":         {func(f *inetFixture) { f.put(t, "etc/pdh/ha/node.json", "{}"); f.haDown() }, add, 409, "Ausfallschutz antwortet nicht"},
		"Docker":          {func(f *inetFixture) { f.a.mode = "docker" }, add, 409, "Docker"},
		"wartet":          {func(f *inetFixture) { f.put(t, "var/lib/pdh-internet/state", "phase=wait\nstarted=1\n") }, add, 409, "wartet"},
		"Rücknahme":       {func(f *inetFixture) { f.put(t, "var/lib/pdh-internet/state", "phase=restore_failed\n") }, add, 409, "noch nicht fertig"},
		"läuft":           {func(f *inetFixture) { f.active[inetApplyUnit] = true }, add, 409, "läuft"},
		"Update":          {func(f *inetFixture) { f.a.lockAcquire(lockPDH) }, add, 423, "PDH-Update"},
		"anderer Abdruck": {nil, map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca2.Fingerprint}}, 400, "Fingerabdruck"},
		"ohne Abdruck":    {nil, map[string]any{"action": "add", "pem": ca.PEM}, 400, "Fingerabdruck"},
		"schon da":        {func(f *inetFixture) { f.put(t, "etc/pdh/internet/certs/pdh-internet-"+ca.Fingerprint+".crt", ca.PEM) }, add, 400, "schon eingetragen"},
		"nicht da":        {nil, map[string]any{"action": "remove", "fingerprints": []string{ca.Fingerprint}}, 400, "nicht eingetragen"},
		"Nextcloud":       {nil, map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}, "nextcloud": "/x/../y'"}, 400, "Nextcloud"},
	} {
		f := newInetFixture(t)
		if c.prep != nil {
			c.prep(f)
		}
		code, out := f.do(t, "POST", "/v1/internet/apply", c.body)
		if code != c.code || !strings.Contains(out["error"].(string), c.want) || len(f.calls) > 0 {
			t.Errorf("%s: %d %v, Aufrufe %v", name, code, out, f.calls)
		}
	}

	// Entfernen: die übrigen bleiben
	f = newInetFixture(t)
	for _, c := range []inet.Cert{ca, ca2} {
		f.put(t, "etc/pdh/internet/certs/pdh-internet-"+c.Fingerprint+".crt", c.PEM)
	}
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "remove", "fingerprints": []string{ca.Fingerprint}}); code != 202 {
		t.Fatalf("%d %v", code, out)
	}
	left, _ := filepath.Glob(filepath.Join(f.root, "run/pdh-internet/neu/*.crt"))
	if len(left) != 1 || !strings.Contains(left[0], ca2.Fingerprint) {
		t.Errorf("%v", left)
	}
}

// Aufträge, die als Kind des Agenten laufen, und eine Änderung am Internetzugang schließen einander aus.
func TestInetAndChildJobsExclude(t *testing.T) {
	ca := inetTestCA(t, "Firewall")
	add := map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}}
	setNC := func(run bool) { ncMu.Lock(); ncStatus.Running = run; ncMu.Unlock() }
	for name, c := range map[string]struct {
		set  func(*updateAgent)
		want string
	}{
		"Nextcloud": {func(*updateAgent) { setNC(true) }, "Nextcloud"},
		"Sicherung": {func(a *updateAgent) { a.dr.Running = "base" }, "Sicherung"},
		"Valkey":    {func(a *updateAgent) { a.valkey.running = true }, "Valkey"},
		"pdh-ha":    {func(a *updateAgent) { a.ha.running = true }, "Ausfallschutz"},
	} {
		f := newInetFixture(t)
		c.set(f.a)
		code, out := f.do(t, "POST", "/v1/internet/apply", add)
		setNC(false)
		if msg, _ := out["error"].(string); code != http.StatusLocked || !strings.Contains(msg, c.want) || len(f.calls) > 0 {
			t.Errorf("%s: %d %v", name, code, out)
		}
		if _, busy := f.a.lockAcquire(lockPDH); busy != "" {
			t.Errorf("%s: Sperre bleibt nach der Ablehnung liegen (%s)", name, busy)
		}
	}

	f := newInetFixture(t)
	f.put(t, "var/lib/pdh-internet/state", "id=ab\nphase=wait\nstarted="+strconv.FormatInt(time.Now().Unix(), 10)+"\n")
	for what := range map[string]bool{"base": true, "files": true} {
		if err := f.a.drStartRun(what); err == nil || !strings.Contains(err.Error(), "Internetzugang") || f.a.dr.Running != "" {
			t.Errorf("%s: %v, läuft %q", what, err, f.a.dr.Running)
		}
	}
	w := httptest.NewRecorder()
	f.a.valkeyStart(w, "", map[string]string{}, "Installation")
	if w.Code != http.StatusLocked || f.a.valkey.running {
		t.Errorf("Valkey: %d", w.Code)
	}
	w = httptest.NewRecorder()
	f.a.ncUpdateHandler(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"dir":"/var/www/nextcloud","what":"apps"}`)))
	if st, _ := f.a.ncJobStatus(); w.Code != http.StatusLocked || st.Running {
		t.Errorf("Nextcloud-Update: %d %s", w.Code, w.Body)
	}
}

func TestInetRevertOnlyTheShownChange(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	f := newInetFixture(t)
	f.put(t, "var/lib/pdh-internet/state", "id="+id+"\nphase=wait\n")
	for body, want := range map[string]int{"": 400, "fedcba9876543210fedcba9876543210": 409} {
		if code, _ := f.do(t, "POST", "/v1/internet/revert", map[string]any{"id": body}); code != want || len(f.calls) > 0 {
			t.Errorf("Kennung %q: %d, Aufrufe %v", body, code, f.calls)
		}
	}
	if code, out := f.do(t, "POST", "/v1/internet/revert", map[string]any{"id": id}); code != 202 || !strings.HasSuffix(strings.Join(f.calls[0], " "), "zurueck --id "+id) {
		t.Errorf("%d %v %v", code, out, f.calls)
	}
}

func TestInetStateNoteAndNextcloud(t *testing.T) {
	st := []byte("phase=confirmed\nchanged=100\nwarn= A.\nnc_warn= Nextcloud vertraut dem Zertifikat noch.\nnc_open=1\n")
	s := parseInetState(st, []byte("at=150\nmsg=Ein Zertifikat ist unbrauchbar.\n"))
	if s.Phase != "confirmed" || s.Note != "Ein Zertifikat ist unbrauchbar." || !strings.HasPrefix(s.Warn, "A. Nextcloud vertraut dem Zertifikat noch. Der Server versucht") {
		t.Errorf("%+v", s)
	}
	if s = parseInetState(st, []byte("at=50\nmsg=alt\n")); s.Note != "" {
		t.Errorf("alte Ablehnung bleibt stehen: %+v", s)
	}
	if s = parseInetState(nil, []byte("at=50\nmsg=neu\n")); s == nil || s.Open() || s.Note != "neu" {
		t.Errorf("Ablehnung ohne Zustand: %+v", s)
	}
	if parseInetState(nil, nil) != nil {
		t.Error("ohne Dateien ein Zustand")
	}
}

// Jedes Eintragen und Entfernen steht mit Fingerabdruck im Journal.
func TestInetJournalNamesFingerprint(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	ca := inetTestCA(t, "Firewall")
	f := newInetFixture(t)
	f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}, "by": "Ada"})
	f = newInetFixture(t)
	f.put(t, "etc/pdh/internet/certs/pdh-internet-"+ca.Fingerprint+".crt", ca.PEM)
	f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "remove", "fingerprints": []string{ca.Fingerprint}, "by": "Ada"})
	if s := buf.String(); strings.Count(s, ca.Fingerprint) != 2 || strings.Count(s, "Ada") != 2 {
		t.Error(s)
	}
}

// Die Kennzeichenzeile landet im Zertifikatsbestand des Systems; manche Programme lesen ihn als reines ASCII.
func TestInetMarkIsASCII(t *testing.T) {
	m := regexp.MustCompile(`(?m)^MARK="([^"]*)"`).FindSubmatch(inetScript)
	if m == nil || strings.ContainsFunc(string(m[1]), func(r rune) bool { return r > 126 }) {
		t.Errorf("%q", m)
	}
}

func TestInetPendingBlocksUpdates(t *testing.T) {
	f := newInetFixture(t)
	now := time.Unix(1_800_000_000, 0)
	f.a.clock = func() time.Time { return now }
	f.put(t, "var/lib/pdh-internet/state", "id=ab\nphase=wait\nstarted=1799999900\ndeadline=1800000200\n")
	if _, busy := f.a.lockAcquire(lockPDH); busy != lockInternet {
		t.Errorf("Update während der Frist: %q", busy)
	}
	now = now.Add(time.Hour)
	if _, busy := f.a.lockAcquire(lockPDH); busy != "" {
		t.Errorf("hängender Zustand sperrt weiter: %q", busy)
	}
}

func TestInetProbeHandler(t *testing.T) {
	f := newInetFixture(t)
	f.put(t, "etc/apt/sources.list", "deb http://archiv.example/ubuntu noble main\n")
	var got inetProbeReq
	f.a.inetProbe = func(_ context.Context, r inetProbeReq) ([]inet.Result, error) {
		got = r
		return []inet.Result{{Key: "github", State: inet.StateOK}}, nil
	}
	if code, out := f.do(t, "POST", "/v1/internet/probe", map[string]any{"keys": []string{"github", "apt:http:archiv.example:80"}}); code != 200 || out["ok"] != true || len(got.Keys) != 2 {
		t.Errorf("%d %v", code, out)
	}
	for _, k := range []string{"10.0.0.1", "apt:http:10.0.0.1:80", "tunnel-1", ""} {
		if code, _ := f.do(t, "POST", "/v1/internet/probe", map[string]any{"keys": []string{k}}); code != 400 {
			t.Errorf("fremdes Ziel %q: %d", k, code)
		}
	}
	code, out := f.do(t, "GET", "/v1/internet/status", nil)
	if apt, _ := out["apt"].([]any); code != 200 || len(apt) != 1 {
		t.Errorf("%d %v", code, out)
	}
}

func TestInetProxyFile(t *testing.T) {
	for _, k := range inetProxyKeys {
		t.Setenv(k, "")
	}
	p := filepath.Join(t.TempDir(), "proxy.env")
	_ = os.WriteFile(p, []byte("HTTPS_PROXY=\"http://proxy:3128\"\nLD_PRELOAD=/x\n"), 0o600)
	inetProxyFile(p)
	if os.Getenv("HTTPS_PROXY") != "http://proxy:3128" || os.Getenv("LD_PRELOAD") != "" {
		t.Errorf("%q %q", os.Getenv("HTTPS_PROXY"), os.Getenv("LD_PRELOAD"))
	}
}

// Das Skript löscht als root: Jedes Ziel ist ein fester Pfad oder bricht bei leerer Variable ab.
func TestInetScriptRemovalsAreBounded(t *testing.T) {
	re := regexp.MustCompile(`(?m)^[^#\n]*\b(?:rm|rmdir) ([^\n]*)`)
	n := 0
	for _, m := range re.FindAllStringSubmatch(string(inetScript), -1) {
		for _, arg := range strings.Fields(strings.NewReplacer(";", " ", "||", " ", "2>/dev/null", " ").Replace(m[1])) {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if strings.HasPrefix(arg, "#") || arg == "return" {
				break
			}
			n++
			if !regexp.MustCompile(`^(/[a-z]+/[a-z]+[a-z/.*-]+|"\$\{[a-z]+:\?\}[^"$]*")$`).MatchString(arg) {
				t.Errorf("ungesichertes Löschziel %s in %s", arg, m[0])
			}
		}
	}
	if n < 8 {
		t.Fatalf("nur %d Löschziele gefunden", n)
	}
}

// Auch die Rücknahme startet Dienste neu: Solange der Wecker sie nachholt, startet kein Update.
func TestInetFailedRestoreBlocksUpdates(t *testing.T) {
	f := newInetFixture(t)
	now := time.Unix(1_800_000_000, 0)
	f.a.clock = func() time.Time { return now }
	f.put(t, "var/lib/pdh-internet/state", "id=ab\nphase=restore_failed\nstarted=1799990000\n")
	f.put(t, "etc/systemd/system/pdh-internet-wecker.timer", "")
	if _, busy := f.a.lockAcquire(lockPDH); busy != lockInternet {
		t.Errorf("Update während der Rücknahme: %q", busy)
	}
	if err := os.Remove(filepath.Join(f.root, "etc/systemd/system/pdh-internet-wecker.timer")); err != nil {
		t.Fatal(err)
	}
	if _, busy := f.a.lockAcquire(lockPDH); busy != "" {
		t.Errorf("ohne Wecker sperrt der Zustand weiter: %q", busy)
	}
	// mit Wecker in jeder offenen Phase, aber höchstens einen Tag ab Beginn der Rücknahme
	f.put(t, "etc/systemd/system/pdh-internet-wecker.timer", "")
	for state, want := range map[string]bool{
		"phase=wait\nstarted=1799990000\n":                               true,
		"phase=applying\nstarted=1799990000\n":                           true,
		"phase=restore_failed\nstarted=1790000000\nundo_at=1799990000\n": true,
		"phase=restore_failed\nstarted=1799990000\nundo_at=1799910000\n": false,
		"phase=confirmed\nstarted=1799999000\n":                          false,
	} {
		f.put(t, "var/lib/pdh-internet/state", "id=ab\n"+state)
		if got := f.a.inetPending(); got != want {
			t.Errorf("%q: gesperrt %v", state, got)
		}
	}
}
