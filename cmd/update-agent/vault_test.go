package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/vaultnode"
)

const vaultTestToken = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQR"

type vaultFixture struct {
	*certFixture
	mu      sync.Mutex
	scripts []string // welche Skripte liefen
	stdin   string
	gate    vaultGate
	role    vaultRole
	hs      haVerbund
	db      vaultnode.DB // Stand in der Datenbank
	dbErr   error
	dbSets  int
	scrErr  error
	srv     *httptest.Server
	posts   []string
	mailRC  int
	mailTxt string
	down    bool // Dienst steht
	stuck   bool // … lässt sich nicht stoppen
	auto    bool // … bleibt im Autostart
	open    bool // die Adresse führt zum Tresor, auch ohne eigene Seite
}

func vaultScriptName(s string) string {
	for n, c := range map[string]string{"install": vaultInstallInner, "start": vaultStartInner, "backup": vaultBackupInner,
		"update": vaultUpdateInner, "restore": vaultRestoreInner, "remove": vaultRemoveInner, "recover": vaultRecoverInner,
		"unit": vaultUnitInner, "standby": vaultStandbyInner, "standby-backup": vaultStandbyBackupInner, "gone": vaultStandbyGoneInner, "moved": vaultMovedInner} {
		if c == s {
			return n
		}
	}
	return "?"
}

func newVaultFixture(t *testing.T, installed bool) *vaultFixture {
	t.Helper()
	certSetIPv6(t, false)
	f := &vaultFixture{certFixture: newCertFixture(t), mailRC: 200}
	a := f.agent
	a.vault.root = f.root
	a.vault.role = func(context.Context) (vaultRole, haVerbund) { return f.role, f.hs }
	a.vault.db = func(context.Context) (vaultnode.DB, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.db, f.dbErr
	}
	a.vault.dbSet = func(_ context.Context, c string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.dbErr != nil {
			return f.dbErr
		}
		st, err := vaultnode.Parse(c)
		if err != nil || st.Nr <= f.db.Nr {
			t.Errorf("Stand %q: %v (vorher %d)", c, err, f.db.Nr)
		}
		st.Version = f.db.Version
		f.db.Stand, f.dbSets = st, f.dbSets+1
		return nil
	}
	f.db.Role, f.db.Exists = installed, installed
	_ = os.MkdirAll(f.real("/run"), 0o755)
	a.vault.active = func(context.Context) bool { return !f.down }
	a.vault.tunUp = func(context.Context, int, string) bool { return !f.down && a.vaultTunnelPort() != 0 }
	a.vault.reach = func(context.Context, string) bool { return !f.down && (f.open || len(a.vaultOwnSites()) > 0) }
	run := a.certs.run
	a.certs.run = func(ctx context.Context, name string, args ...string) (string, error) {
		if l := strings.Join(args, " "); name == "systemctl" && !f.stuck && (l == "disable --now pdh-tresor.service" || l == "stop pdh-tresor.service") {
			f.down = true
		}
		if name == "systemctl" && args[0] == "is-enabled" {
			if f.down && !f.auto {
				return "disabled\n", errors.New("1")
			}
			return "enabled\n", nil
		}
		if name == "systemctl" && args[0] == "is-active" && strings.HasPrefix(args[1], "u.") { // Auftragseinheit der Tests: zu Ende
			return "inactive\n", errors.New("3")
		}
		return run(ctx, name, args...)
	}
	a.vault.latest = func(context.Context) (string, error) { return "1.38.0", nil }
	a.vault.fetch = func(_ context.Context, v string, _ io.Writer) error {
		return os.MkdirAll(f.real(vaultOptDir+"/"+v), 0o755)
	}
	a.vault.probe = func(context.Context, string, int) vaultGate { return f.gate }
	a.vault.run = func(_ context.Context, s string, _ map[string]string, stdin string, _ io.Writer) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := vaultScriptName(s)
		f.scripts = append(f.scripts, n)
		if (n == "start" || n == "install") && f.scrErr == nil {
			f.down, f.db.Role = false, true
			f.db.Nr++
			f.db.Soll = vaultnode.On
			_ = os.Remove(f.real(vaultOffFile))
		}
		if n == "install" {
			f.stdin = stdin
			f.write(t, vaultMetaDir+"/managed", "x")
			f.write(t, vaultUnitPath, "x")
			f.write(t, vaultEnvPath, stdin)
		}
		return f.scrErr
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.posts = append(f.posts, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		if r.URL.Path == "/admin" {
			if r.FormValue("token") == vaultTestToken {
				http.SetCookie(w, &http.Cookie{Name: "VW_ADMIN", Value: "c"})
			}
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie("VW_ADMIN"); err != nil || c.Value != "c" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/admin/users" {
			_, _ = io.WriteString(w, `[{"id":"11111111-1111-1111-1111-111111111111"},{"id":"22222222-2222-2222-2222-222222222222"}]`)
			return
		}
		if r.URL.Path == "/admin/test/smtp" {
			w.WriteHeader(f.mailRC)
			_, _ = io.WriteString(w, f.mailTxt)
		}
	}))
	t.Cleanup(f.srv.Close)
	a.vault.api = func(int) string { return f.srv.URL }
	if installed {
		f.write(t, vaultMetaDir+"/managed", "x")
		f.write(t, vaultUnitPath, "x")
		f.write(t, vaultEnvPath, "ROCKET_PORT=\"8222\"\n")
		f.write(t, vaultStartGate, "x")
		f.state(t, func(s *vaultState) { s.UnitRev = vaultUnitRev() })
	}
	return f
}

func (f *vaultFixture) call(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	f.agent.token = "t"
	f.agent.vaultRoutes(mux)
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer t")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	for i := 0; i < 400 && f.agent.vault.job.status().Running; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	return w.Code, m
}

func (f *vaultFixture) jobErr() string { return f.agent.vault.job.status().Error }

func (f *vaultFixture) state(t *testing.T, ch func(*vaultState)) {
	t.Helper()
	if err := f.agent.vaultChange(ch); err != nil {
		t.Fatal(err)
	}
}

func vaultSetupBody(name string) string {
	b, _ := json.Marshal(vaultRequest{Name: name, AdminToken: vaultTestToken, Rev: "ab12", SMTP: vaultTestSMTP()})
	return string(b)
}

func vaultTestSMTP() vaultSMTP {
	return vaultSMTP{Host: "smtp.example.org", Port: 587, Security: "starttls", User: "tresor@example.org", Password: `a"b\c$d` + "`e'f #g", From: "tresor@example.org"}
}

func TestVaultSetupWritesEnv(t *testing.T) {
	f := newVaultFixture(t, false)
	if code, m := f.call(t, "POST", "/v1/vault/setup", vaultSetupBody("tresor.example.org")); code != 202 {
		t.Fatal(code, m)
	}
	if e := f.jobErr(); e != "" {
		t.Fatal(e)
	}
	for _, want := range []string{`DOMAIN="https://tresor.example.org"`, `ROCKET_ADDRESS="127.0.0.1"`, `SIGNUPS_ALLOWED="false"`, `ORG_CREATION_USERS="none"`,
		`IP_HEADER="X-Real-IP"`, `PUSH_ENABLED="false"`, `DISABLE_ICON_DOWNLOAD="true"`, `SMTP_PASSWORD="a\"b\\c\$d` + "\\`e'f #g\"", `ADMIN_TOKEN="\$argon2id\$v=19\$`} {
		if !strings.Contains(f.stdin, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	if strings.Contains(f.stdin, vaultTestToken) {
		t.Error("Admin-Schlüssel im Klartext in tresor.env")
	}
	st := f.agent.vaultLoad()
	if st.Name != "tresor.example.org" || st.MailRev == "" || st.Rev != "ab12" || st.Live {
		t.Errorf("%+v", st)
	}
	// Der Verlauf und der Zustand enthalten keine Geheimnisse
	_, m := f.call(t, "GET", "/v1/vault/status", "")
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "e'f #g") || strings.Contains(string(b), vaultTestToken) || strings.Contains(string(b), "argon2") {
		t.Error("Geheimnis in der Antwort")
	}
}

func TestVaultSetupRefuses(t *testing.T) {
	f := newVaultFixture(t, false)
	for _, n := range []string{"example.org", "Tresor.example.org", "tresor.example.org;", "tresor/x.example.org", ""} {
		if code, _ := f.call(t, "POST", "/v1/vault/setup", vaultSetupBody(n)); code != 400 {
			t.Errorf("Name %q: %d", n, code)
		}
	}
	for what, ch := range map[string]func(*vaultSMTP){
		"ohne Verschlüsselung": func(s *vaultSMTP) { s.Security = "off" },
		"Zeilenumbruch":        func(s *vaultSMTP) { s.Password = "a\nADMIN_TOKEN=x" },
		"ohne Kennwort":        func(s *vaultSMTP) { s.Password = "" },
		"Absender":             func(s *vaultSMTP) { s.From = "x" },
		"Rechnername":          func(s *vaultSMTP) { s.Host = "a b" },
	} {
		s := vaultTestSMTP()
		ch(&s)
		if s.check() == nil {
			t.Errorf("%s angenommen", what)
		}
	}
	if len(f.scripts) != 0 {
		t.Error("Skript lief trotz Ablehnung")
	}
}

// Aufträge laufen nur am aktiven Server; Abschalten geht immer.
func TestVaultRefusesOffActive(t *testing.T) {
	for _, role := range []vaultRole{vaultThere, vaultBetween} {
		f := newVaultFixture(t, true)
		f.role = role
		f.state(t, func(s *vaultState) { s.Name, s.MailRev, s.TestRev = "tresor.example.org", "h", "h" })
		for _, p := range []string{"setup", "enable", "backup", "check", "remove"} {
			code, m := f.call(t, "POST", "/v1/vault/"+p, vaultSetupBody("tresor.example.org"))
			if code != 409 || !strings.Contains(m["error"].(string), "Verbund") {
				t.Errorf("%s: %d %v", p, code, m)
			}
		}
		if len(f.scripts) != 0 {
			t.Error("Skript lief")
		}
		if code, _ := f.call(t, "POST", "/v1/vault/disable", ""); code != 202 || !f.down {
			t.Error("Abschalten abgelehnt")
		}
	}
}

func (f *vaultFixture) cert(t *testing.T, name string) {
	t.Helper()
	chain, key := certTestPEM(t, name)
	f.write(t, certChainPath(name), chain)
	f.write(t, certKeyPath(name), key)
}

func TestVaultEnableNeedsTestmailCertAndGate(t *testing.T) {
	const name, site = "tresor.example.org", "/etc/nginx/conf.d/tresor-tresor.example.org.conf"
	f := newVaultFixture(t, true)
	f.state(t, func(s *vaultState) { s.Name, s.MailRev = name, "neu" })
	if code, m := f.call(t, "POST", "/v1/vault/enable", ""); code != 409 || !strings.Contains(m["error"].(string), "Testmail") {
		t.Fatal(code, m)
	}
	if code, _ := f.call(t, "POST", "/v1/vault/testmail", `{"admin_token":"`+vaultTestToken+`","to":"a@example.org"}`); code != 202 || f.jobErr() != "" {
		t.Fatal(code, f.jobErr())
	}
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	if !strings.Contains(f.jobErr(), "Zertifikat") || f.exists(site) {
		t.Fatal(f.jobErr())
	}
	f.cert(t, name)
	f.gate = vaultGate{Open: true, Err: "offen"}
	old := certSettle
	certSettle = time.Millisecond
	defer func() { certSettle = old }()
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	if !strings.Contains(f.jobErr(), "offen") || f.exists(site) || f.agent.vaultLoad().Live || !f.agent.vaultLoad().GateOpen {
		t.Fatal("offene Sperre: ", f.jobErr(), f.agent.vaultLoad())
	}
	f.gate = vaultGate{}
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	if f.jobErr() != "" || !f.exists(site) || !f.agent.vaultLoad().Live || f.agent.vaultLoad().GateOpen {
		t.Fatal(f.jobErr(), f.agent.vaultLoad())
	}
	// Tägliche Prüfung findet die Sperre offen: Zugang zu
	f.gate = vaultGate{Open: true, Err: "offen"}
	f.agent.vaultTick(context.Background(), time.Now().Add(25*time.Hour), map[string]time.Time{})
	if f.exists(site) || f.agent.vaultLoad().Live || !f.agent.vaultLoad().GateOpen {
		t.Fatal("tägliche Prüfung schließt nicht")
	}
	// Antwortet nur nginx nicht, bleibt der Zugang
	f.gate = vaultGate{}
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	f.gate = vaultGate{Err: "keine Antwort"}
	f.agent.vaultTick(context.Background(), time.Now().Add(25*time.Hour), map[string]time.Time{})
	if !f.exists(site) || !f.agent.vaultLoad().Live || f.agent.vaultLoad().GateOpen {
		t.Fatal("Zugang wegen einer Störung geschlossen")
	}
	_, _ = f.call(t, "POST", "/v1/vault/disable", "")
	if f.exists(site) || f.agent.vaultLoad().Live || !f.down {
		t.Fatal("Abschalten: ", f.jobErr(), f.scripts)
	}
}

func TestVaultSiteKeepsForeignPages(t *testing.T) {
	const name = "tresor.example.org"
	f := newVaultFixture(t, true)
	f.cert(t, name)
	f.write(t, "/etc/nginx/conf.d/eigene.conf", "server { listen 443 ssl;\n server_name tresor.example.org;\n}")
	if err := f.agent.vaultOpen(context.Background(), name, io.Discard); err == nil || !strings.Contains(err.Error(), "eigene.conf") {
		t.Fatal(err)
	}
	f.write(t, "/etc/nginx/conf.d/eigene.conf", "")
	f.write(t, "/etc/nginx/conf.d/tresor-x.conf", "# von Hand\n")
	if err := f.agent.vaultRemoveSites(context.Background()); err != nil || !f.exists("/etc/nginx/conf.d/tresor-x.conf") {
		t.Fatal("fremde Seite entfernt", err)
	}
	f.nginxTest = func() (string, error) { return "kaputt", errors.New("1") }
	if err := f.agent.vaultOpen(context.Background(), name, io.Discard); err == nil || f.exists("/etc/nginx/conf.d/tresor-"+name+".conf") {
		t.Fatal("Seite bleibt trotz Fehler von nginx -t", err)
	}
}

func TestVaultSiteConf(t *testing.T) {
	c := vaultSiteConf("tresor.example.org", 8222, 0, true)
	if strings.Count(c, "location ~* ^/+admin { return 404; }") != 2 || strings.Count(c, "location ~* ^/+api/+public { return 404; }") != 2 {
		t.Error("Sperre fehlt an einem Eingang")
	}
	for _, want := range []string{"proxy_set_header X-Real-IP $remote_addr;", "listen [::]:443 ssl;", "if ($http_cf_connecting_ip) { return 404; }", "error_log /dev/null crit;"} {
		if !strings.Contains(c, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	if strings.Contains(c, "$request\"") || strings.Contains(c, "$args") || strings.Contains(c, "$http_referer") {
		t.Error("Adresse samt Parametern im Protokoll")
	}
	// Den Wechsel des Protokolls gibt es nur für den Live-Abgleich
	for _, part := range strings.Split(c, "location ")[1:] {
		if up := strings.Contains(part, "Upgrade $http_upgrade"); up != strings.HasPrefix(part, "/notifications/") && up {
			t.Errorf("Upgrade durchgereicht: %.40s", part)
		}
	}
	if strings.Count(c, "Upgrade $http_upgrade") != 1 {
		t.Error("Live-Abgleich ohne Upgrade")
	}
	if strings.Contains(vaultSiteConf("a.b.c", 1, 0, false), "[::]") {
		t.Error("IPv6 trotz v6=false")
	}
}

// runVaultProbe: plain = Antwort auf Anschluss 80 (0 = wie auf 443). Eine 301 auf 443 gilt dabei nie als gesperrt.
func runVaultProbe(lock func(path string) bool, alive, plain int) vaultGate {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/alive":
			w.WriteHeader(alive)
		case r.TLS == nil && plain != 0:
			w.WriteHeader(plain)
		case lock(strings.ToLower(filepath.ToSlash(filepath.Clean(r.URL.Path)))):
			w.WriteHeader(404)
		default:
			w.WriteHeader(301)
		}
	})
	s, p := httptest.NewTLSServer(h), httptest.NewServer(h)
	defer s.Close()
	defer p.Close()
	return vaultProbeEntrances(context.Background(), []string{s.Listener.Addr().String()}, []string{p.Listener.Addr().String()}, "tresor.example.org")
}

// Die echte Prüfung gegen einen Server mit und ohne Sperre.
func TestVaultProbeEntrances(t *testing.T) {
	run := func(lock func(path string) bool, alive int) vaultGate {
		return runVaultProbe(lock, alive, 0)
	}
	all := func(string) bool { return true }
	if g := run(all, 200); g.Err != "" {
		t.Errorf("gesperrt: %+v", g)
	}
	if g := run(func(p string) bool { return !strings.HasPrefix(p, "/admin") }, 200); !g.Open || !strings.Contains(g.Err, "admin") {
		t.Errorf("/admin offen: %+v", g)
	}
	if g := run(func(p string) bool { return !strings.HasPrefix(p, "/api/public") }, 200); !g.Open || !strings.Contains(g.Err, "public") {
		t.Errorf("/api/public offen: %+v", g)
	}
	if g := run(all, 502); g.Open || g.Err == "" {
		t.Errorf("Dienst aus: %+v", g)
	}
	// Anschluss 80: die Umleitung auf https zählt als gesperrt, alles andere nicht
	if g := runVaultProbe(all, 200, 301); g.Err != "" {
		t.Errorf("Umleitung auf 80: %+v", g)
	}
	for _, code := range []int{200, 302, 303, 403} {
		if g := runVaultProbe(all, 200, code); !g.Open {
			t.Errorf("HTTP %d auf 80: %+v", code, g)
		}
	}
	// Offen hat Vorrang vor „antwortet nicht“
	if g := run(func(string) bool { return false }, 502); !g.Open {
		t.Errorf("offen und Dienst aus: %+v", g)
	}
	if g := vaultProbeEntrances(context.Background(), []string{"127.0.0.1:1"}, nil, "x"); g.Open || g.Err == "" {
		t.Errorf("nginx aus: %+v", g)
	}
}

func TestVaultListenOutside(t *testing.T) {
	line := func(ad string) string { return "sl local\n 0: " + ad + ":201E 00000000:0000 0A 0" }
	if vaultListenOutside([]string{line("0100007F")}, 8222) || vaultListenOutside([]string{line("00000000")}, 8223) {
		t.Error("Fehlalarm")
	}
	for _, ad := range []string{"00000000", "00000000000000000000000000000000", "0E00000A"} {
		if !vaultListenOutside([]string{"", line(ad)}, 8222) {
			t.Errorf("%s nicht erkannt", ad)
		}
	}
}

func TestVaultTestmailFailureIsFixedText(t *testing.T) {
	f := newVaultFixture(t, true)
	f.state(t, func(s *vaultState) { s.MailRev = "h" })
	f.mailRC, f.mailTxt = 400, `{"message":"535 5.7.8 geheim123 authentication failed"}`
	_, _ = f.call(t, "POST", "/v1/vault/testmail", `{"admin_token":"`+vaultTestToken+`","to":"a@example.org"}`)
	if e := f.jobErr(); !strings.Contains(e, "Benutzer oder Kennwort") || strings.Contains(e, "geheim123") {
		t.Fatal(e)
	}
	if f.agent.vaultLoad().TestRev != "" {
		t.Error("gescheiterte Testmail zählt")
	}
	_, _ = f.call(t, "POST", "/v1/vault/testmail", `{"admin_token":"`+strings.Repeat("x", 44)+`","to":"a@example.org"}`)
	if e := f.jobErr(); !strings.Contains(e, "Admin-Schlüssel") {
		t.Fatal(e)
	}
}

func TestVaultRestore(t *testing.T) {
	f := newVaultFixture(t, true)
	const id = "20261229T020000Z-1.38.0-taeglich"
	f.write(t, vaultBakDir+"/"+id+"/db.dump", "x")
	if code, _ := f.call(t, "POST", "/v1/vault/restore", `{"backup":"../x"}`); code != 400 {
		t.Error("fremder Ordner angenommen")
	}
	if code, m := f.call(t, "POST", "/v1/vault/restore", `{"backup":"`+id+`"}`); code != 202 || f.jobErr() != "" {
		t.Fatal(code, m, f.jobErr())
	}
	if len(f.posts) != 0 { // Sitzungen beendet das Skript vor dem Tausch (end_sessions)
		t.Error(f.posts)
	}
}

func TestVaultUpdateOnlyForward(t *testing.T) {
	f := newVaultFixture(t, true)
	f.write(t, vaultOptDir+"/1.37.5/x", "")
	if err := os.Symlink("1.37.5", f.real(vaultOptDir+"/current")); err != nil {
		t.Skip("keine Verknüpfungen: ", err)
	}
	for _, v := range []string{"1.37.5", "1.36.0", "2.0.0", "x"} {
		if code, _ := f.call(t, "POST", "/v1/vault/update", `{"version":"`+v+`"}`); code != 400 {
			t.Errorf("%s: %d", v, code)
		}
	}
	if code, _ := f.call(t, "POST", "/v1/vault/update", `{"version":"1.38.0"}`); code != 202 || f.jobErr() != "" {
		t.Error(code, f.jobErr())
	}
}

// Bleibt nach einem Fehler ein halber Auftrag liegen, räumt der Agent sofort auf und nennt den Grund des Skripts.
func TestVaultRecoversAfterFailure(t *testing.T) {
	f := newVaultFixture(t, true)
	f.write(t, vaultMetaDir+"/update.pending", "tauschen 1.37.5 1.38.0 x")
	f.agent.vault.run = func(_ context.Context, s string, _ map[string]string, _ string, out io.Writer) error {
		n := vaultScriptName(s)
		f.scripts = append(f.scripts, n)
		if n == "recover" {
			return os.Remove(f.real(vaultMetaDir + "/update.pending"))
		}
		_, _ = io.WriteString(out, "FEHLER: Grund\n")
		return errVaultScript
	}
	_, _ = f.call(t, "POST", "/v1/vault/backup", "")
	if e := f.jobErr(); e != "Sicherung: Grund" || strings.Join(f.scripts, ",") != "backup,recover" {
		t.Fatal(e, f.scripts)
	}
}

func TestVaultIdleWithoutInstall(t *testing.T) {
	f := newVaultFixture(t, false)
	f.agent.vault.latest = func(context.Context) (string, error) { t.Error("Abfrage ohne Tresor"); return "", nil }
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if len(f.scripts) != 0 || f.exists("/var/lib") {
		t.Error("ohne Tresor darf nichts passieren")
	}
	if code, _ := f.call(t, "POST", "/v1/vault/enable", ""); code != 409 {
		t.Error(code)
	}
}

func TestVaultNewVersionSince(t *testing.T) {
	f := newVaultFixture(t, true)
	f.write(t, vaultOptDir+"/1.37.5/x", "")
	if err := os.Symlink("1.37.5", f.real(vaultOptDir+"/current")); err != nil {
		t.Skip(err)
	}
	t0 := time.Now().Add(-100 * time.Hour).Truncate(time.Second)
	_ = f.agent.vaultCheckLatest(context.Background(), t0)
	f.agent.vault.latest = func(context.Context) (string, error) { return "1.39.0", nil }
	_ = f.agent.vaultCheckLatest(context.Background(), time.Now())
	if st := f.agent.vaultLoad(); st.Latest != "1.39.0" || !st.NewSince.Equal(t0) {
		t.Errorf("%+v", st)
	}
	f.agent.vault.latest = func(context.Context) (string, error) { return "", errors.New("weg") }
	_ = f.agent.vaultCheckLatest(context.Background(), time.Now())
	if st := f.agent.vaultLoad(); st.Latest != "1.39.0" || st.LatestErr != "weg" {
		t.Errorf("%+v", st)
	}
}

func TestVaultBackupDue(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 29, h, 0, 0, 0, time.Local) }
	for _, c := range []struct {
		last, now time.Time
		want      bool
	}{{time.Time{}, at(12), true}, {at(2).AddDate(0, 0, -1), at(2), true}, {at(2).AddDate(0, 0, -1), at(1), false}, {at(12).AddDate(0, 0, -1), at(12), false}, {at(9).AddDate(0, 0, -1), at(12), true}} {
		if got := vaultBackupDue(c.last, c.now); got != c.want {
			t.Errorf("%v → %v: %v", c.last, c.now, got)
		}
	}
}

func TestVaultScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	for n, s := range map[string]string{"install": vaultInstallInner, "start": vaultStartInner, "backup": vaultBackupInner,
		"update": vaultUpdateInner, "restore": vaultRestoreInner, "remove": vaultRemoveInner, "recover": vaultRecoverInner, "wrapper": vaultScriptWrapper,
		"unit": vaultUnitInner, "standby": vaultStandbyInner, "standby-backup": vaultStandbyBackupInner, "gone": vaultStandbyGoneInner, "moved": vaultMovedInner} {
		if len(s) > 100<<10 {
			t.Errorf("%s ist zu lang für ein Argument (%s Byte)", n, strconv.Itoa(len(s)))
		}
		cmd := exec.Command(bash, "-n")
		cmd.Stdin = strings.NewReader(strings.ReplaceAll(s, "\r\n", "\n"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", n, err, out)
		}
	}
}

func TestVaultJobErrorTexts(t *testing.T) {
	ee := error(&exec.ExitError{})
	if got := vaultJobError(ee, "### Sichern\n"); strings.Contains(got, "exit") || !strings.Contains(got, "unterbrochen") {
		t.Errorf("Abbruch: %q", got)
	}
	if got := vaultJobError(ee, "x\nFEHLER: Platte voll\n"); got != "Platte voll" {
		t.Errorf("Grund: %q", got)
	}
	if got := vaultJobError(errors.New("kein Netz"), ""); got != "kein Netz" {
		t.Errorf("%q", got)
	}
}

// Das Laden läuft vor dem Einrichten. Legte es etwas in den Ordnern des Besitznachweises ab, hielte das Skript sie für fremd.
func TestVaultTrustCacheOutsideOwnedDirs(t *testing.T) {
	for _, d := range []string{vaultMetaDir, "/etc/pdh-tresor", "/var/lib/pdh-tresor", "/var/lib/pdh-tresor-sicherung"} {
		if strings.HasPrefix(vaultTrustDir+"/", d+"/") {
			t.Errorf("Zwischenspeicher der Prüfschlüssel liegt in %s", d)
		}
	}
}
