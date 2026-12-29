package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ── Aufräumen der Sicherungen ─────────────────────────────────────────────

func TestVaultPruneKeepsNeededBackups(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	i, j := strings.Index(vaultHelpers, "KEEP=\"\"\n"), strings.Index(vaultHelpers, "backup_ok() {")
	run := func(names []string, set string) string {
		dir := t.TempDir()
		for _, n := range names {
			if err := os.Mkdir(filepath.Join(dir, n), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(bash, "-c", "set -euo pipefail\nBACKUP=\"\"\nBAK=.\n"+strings.ReplaceAll(vaultHelpers[i:j], "\r\n", "\n")+set+"\nprune_all\nls")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	day := func(d, art string) string { return "202612" + d + "T020000Z-1.38.0-" + art }
	// Rückspielen: Die älteste ist gewählt, die vierte kommt gerade dazu
	out := run([]string{day("01", "vorher"), day("02", "vorher"), day("03", "vorher"), day("04", "vorher")}, "KEEP="+day("01", "vorher")+" BACKUP="+day("04", "vorher"))
	if !strings.Contains(out, day("01", "vorher")) || !strings.Contains(out, day("04", "vorher")) {
		t.Errorf("gewählte Sicherung fehlt:\n%s", out)
	}
	// Uhr ging vor: Die eben angelegte sortiert als älteste
	out = run([]string{day("01", "update"), day("20", "update"), day("21", "update"), day("22", "update")}, "BACKUP="+day("01", "update"))
	if !strings.Contains(out, day("01", "update")) || strings.Contains(out, day("20", "update")) || !strings.Contains(out, day("21", "update")) {
		t.Errorf("eben angelegte Sicherung:\n%s", out)
	}
	// Ohne Besonderheit bleiben die neuesten drei
	if out = run([]string{day("01", "update"), day("02", "update"), day("03", "update"), day("04", "update")}, ""); strings.Contains(out, day("01", "update")) || strings.Count(out, "update") != 3 {
		t.Errorf("Anzahl:\n%s", out)
	}
	// Aufgeräumt wird nie beim Anlegen
	if k := strings.Index(vaultHelpers, "\nbackup() {"); strings.Contains(vaultHelpers[k:k+strings.Index(vaultHelpers[k:], "\n}\n")], "prune") {
		t.Error("backup() räumt auf")
	}
}

// ── Aufträge ──────────────────────────────────────────────────────────────

func TestVaultFollow(t *testing.T) {
	old := vaultFollowEvery
	vaultFollowEvery = 5 * time.Millisecond
	defer func() { vaultFollowEvery = old }()
	f := newVaultFixture(t, true)
	a := f.agent
	f.write(t, "/var/lib/pdh-dr/tresor-auftrag.log", "### Sichern\n")
	n := 0
	run := func(end string) (string, error) {
		n = 0
		f.write(t, "/var/lib/pdh-dr/tresor-auftrag.log", "### Sichern\n")
		a.certs.run = func(_ context.Context, name string, args ...string) (string, error) {
			if n++; n < 4 {
				return "active\n", nil
			}
			f.write(t, "/var/lib/pdh-dr/tresor-auftrag.log", "### Sichern\n### Tauschen\n"+end)
			return "inactive\n", errors.New("3")
		}
		var out bytes.Buffer
		err := a.vaultFollow(context.Background(), "x", nil, &out)
		return out.String(), err
	}
	if out, err := run("@ENDE 0\n"); err != nil || out != "### Sichern\n### Tauschen\n" {
		t.Errorf("%q %v", out, err)
	}
	if _, err := run("FEHLER: Grund\n@ENDE 1\n"); !errors.Is(err, errVaultScript) {
		t.Error(err)
	}
	if _, err := run(""); !errors.Is(err, errVaultCut) { // abgeschossen: kein Ergebnis
		t.Error(err)
	}
	// Frist abgelaufen: Die Einheit wird gestoppt
	stopped := false
	a.certs.run = func(_ context.Context, _ string, args ...string) (string, error) {
		stopped = stopped || args[0] == "stop"
		return "active", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := a.vaultFollow(ctx, "x", nil, io.Discard); !errors.Is(err, errVaultTimeout) || !stopped {
		t.Error(err, stopped)
	}
}

// Der Agent startet mitten in einem Auftrag neu: Er liest weiter mit und erledigt den Rest.
func TestVaultResumeAfterRestart(t *testing.T) {
	old := vaultFollowEvery
	vaultFollowEvery = time.Millisecond
	defer func() { vaultFollowEvery = old }()
	resume := func(t *testing.T, rec, log string, prep func(f *vaultFixture)) *vaultFixture {
		f := newVaultFixture(t, true)
		f.write(t, "/var/lib/pdh-dr/tresor-auftrag.json", rec)
		f.write(t, "/var/lib/pdh-dr/tresor-auftrag.log", log)
		if prep != nil {
			prep(f)
		}
		if !f.agent.vaultResume() {
			t.Fatal("nicht aufgenommen")
		}
		if f.exists("/var/lib/pdh-dr/tresor-auftrag.json") || f.agent.vault.job.status().Running {
			t.Error("Auftrag bleibt offen")
		}
		return f
	}
	t.Run("Sicherung", func(t *testing.T) {
		f := resume(t, `{"what":"Sicherung","kind":"backup","unit":"u"}`, "### da\n@ENDE 0\n", nil)
		if f.jobErr() != "" || f.agent.vaultLoad().BackupAt.IsZero() || len(f.scripts) != 0 {
			t.Error(f.jobErr(), f.scripts)
		}
	})
	t.Run("Einrichten", func(t *testing.T) {
		f := resume(t, `{"what":"Einrichten","kind":"setup","unit":"u","name":"t.example.org","rev":"ab","mail_rev":"m","version":"1.38.0"}`, "@ENDE 0\n", nil)
		if st := f.agent.vaultLoad(); st.Name != "t.example.org" || st.Rev != "ab" || st.MailRev != "m" || st.Latest != "1.38.0" {
			t.Errorf("%+v", st)
		}
	})
	t.Run("Einrichten gescheitert", func(t *testing.T) {
		f := resume(t, `{"what":"Einrichten","kind":"setup","unit":"u","name":"t.example.org","rev":"ab"}`, "FEHLER: Grund\n@ENDE 1\n", nil)
		if f.jobErr() != "Einrichten: Grund" || f.agent.vaultLoad().Rev != "" {
			t.Error(f.jobErr())
		}
	})
	t.Run("abgeschossen", func(t *testing.T) {
		f := resume(t, `{"what":"Update","kind":"update","unit":"u","version":"1.38.0"}`, "### Sichern\n", func(f *vaultFixture) {
			f.write(t, vaultMetaDir+"/update.pending", "tauschen a b c")
			f.agent.vault.run = func(_ context.Context, s string, _ map[string]string, _ string, _ io.Writer) error {
				f.scripts = append(f.scripts, vaultScriptName(s))
				return os.Remove(f.real(vaultMetaDir + "/update.pending"))
			}
		})
		if strings.Join(f.scripts, ",") != "recover" || !strings.Contains(f.jobErr(), "unterbrochen") {
			t.Error(f.scripts, f.jobErr())
		}
	})
	t.Run("Abschalten vor dem Anfang", func(t *testing.T) {
		if f := resume(t, `{"what":"Abschalten","kind":"disable"}`, "", nil); !f.down || f.jobErr() != "" {
			t.Error(f.jobErr())
		}
	})
	t.Run("Testmail", func(t *testing.T) {
		if f := resume(t, `{"what":"Testmail","kind":"testmail"}`, "", nil); !strings.Contains(f.jobErr(), "erneut starten") {
			t.Error(f.jobErr())
		}
	})
}

// Ein halber Auftrag wird bei jedem Durchgang aufgeräumt, bis es gelingt – ohne lange Pause dazwischen.
func TestVaultTickRepeatsRecover(t *testing.T) {
	f := newVaultFixture(t, true)
	f.write(t, vaultMetaDir+"/update.pending", "x")
	n := 0
	f.agent.vault.run = func(context.Context, string, map[string]string, string, io.Writer) error {
		if n++; n < 5 {
			return errVaultScript
		}
		return os.Remove(f.real(vaultMetaDir + "/update.pending"))
	}
	try, now := map[string]time.Time{}, time.Now()
	f.state(t, func(s *vaultState) { s.LatestAt, s.BackupAt = now, now })
	for i := 0; i < 5 && f.agent.vaultPending(); i++ {
		f.agent.vaultTick(context.Background(), now.Add(time.Duration(i)*5*time.Minute), try)
	}
	if f.agent.vaultPending() {
		t.Error("nicht aufgeräumt")
	}
}

// Tresor-Auftrag und andere Updates schließen sich gegenseitig aus.
func TestVaultSharesUpdateLock(t *testing.T) {
	f := newVaultFixture(t, true)
	release, busy := f.agent.lockTryExclusive(lockPDH)
	if busy != "" {
		t.Fatal(busy)
	}
	if code, m := f.call(t, "POST", "/v1/vault/backup", ""); code != 409 || len(f.scripts) != 0 {
		t.Error(code, m)
	}
	if f.agent.vaultResume(); len(f.scripts) != 0 {
		t.Error("Aufräumen neben einem Update")
	}
	release()
	if err := f.agent.vaultBegin(); err != nil {
		t.Fatal(err)
	}
	if _, busy := f.agent.lockTryExclusive(lockPDH); busy != lockVault || !strings.Contains(lockBusyMsg(busy), "Kennwort-Tresor") {
		t.Errorf("%q", busy)
	}
	w := httptest.NewRecorder()
	f.agent.haInstallHandler(w, httptest.NewRequest("POST", "/v1/ha/install", strings.NewReader(`{"addrs":["10.0.0.1"]}`)))
	if !strings.Contains(w.Body.String(), "Kennwort-Tresor") {
		t.Error("Ausfallschutz während eines Auftrags angenommen")
	}
	f.agent.vaultEnd("x", nil)
	release, busy = f.agent.lockTryExclusive(lockPDH)
	if busy != "" {
		t.Fatal("Sperre bleibt nach dem Auftrag")
	}
	release()
	// Die Sperre der Skripte ist dieselbe Datei wie beim PDH-Update
	b, err := os.ReadFile("../../install_update.sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "pdh-install-update") && !strings.Contains(string(b), "/run/pdh-install-update.lock") || !strings.Contains(vaultHelpers, "/run/pdh-install-update.lock") {
		t.Error("andere Sperrdatei als install_update.sh")
	}
}

// Wird der Server während des Ladens Teil eines Verbunds, richtet der Auftrag nichts mehr ein.
func TestVaultClusterRecheckedInJob(t *testing.T) {
	f := newVaultFixture(t, false)
	fetch := f.agent.vault.fetch
	f.agent.vault.fetch = func(ctx context.Context, v string, out io.Writer) error { f.inHA = true; return fetch(ctx, v, out) }
	if code, _ := f.call(t, "POST", "/v1/vault/setup", vaultSetupBody("tresor.example.org")); code != 202 {
		t.Fatal(code)
	}
	if !strings.Contains(f.jobErr(), "Verbund") || len(f.scripts) != 0 {
		t.Error(f.jobErr(), f.scripts)
	}
}

func TestVaultFetchRefusesForeignDir(t *testing.T) {
	f := newVaultFixture(t, false)
	f.write(t, vaultOptDir+"/eigenes.txt", "x")
	if err := f.agent.vaultFetch(context.Background(), "1.38.0", io.Discard); err == nil || !strings.Contains(err.Error(), "gehört nicht zum PDH") {
		t.Error(err)
	}
	g := newVaultFixture(t, false)
	for range 2 { // ein abgebrochener erster Versuch hinterlässt einen eigenen Ordner
		if err := g.agent.vaultFetch(context.Background(), "1.38.0", io.Discard); err != nil {
			t.Error(err)
		}
	}
}

// ── Schließen und Abschalten ──────────────────────────────────────────────

func vaultLive(t *testing.T) *vaultFixture {
	t.Helper()
	old := certSettle
	certSettle = time.Millisecond
	t.Cleanup(func() { certSettle = old })
	const name = "tresor.example.org"
	f := newVaultFixture(t, true)
	f.cert(t, name)
	f.state(t, func(s *vaultState) { s.Name, s.MailRev, s.TestRev = name, "m", "m" })
	if _, _ = f.call(t, "POST", "/v1/vault/enable", ""); f.jobErr() != "" || !f.agent.vaultLoad().Live {
		t.Fatal(f.jobErr())
	}
	return f
}

func TestVaultShutByMeasure(t *testing.T) {
	broken := func() (string, error) { return "fremde.conf:1 kaputt", errors.New("1") }
	t.Run("Abschalten trotz fremdem nginx-Fehler", func(t *testing.T) {
		f := vaultLive(t)
		f.nginxTest = broken
		_, _ = f.call(t, "POST", "/v1/vault/disable", "")
		if !f.down || f.agent.vaultLoad().Live || !strings.Contains(f.jobErr(), "Der Dienst ist gestoppt") {
			t.Fatal(f.down, f.jobErr())
		}
		// Die Seite verschwindet, sobald nginx wieder will
		f.nginxTest = nil
		f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
		if len(f.agent.vaultOwnSites()) != 0 {
			t.Error("Seite bleibt liegen")
		}
	})
	gate := func(f *vaultFixture) vaultState {
		f.gate = vaultGate{Open: true, Err: "offen"}
		_, _ = f.call(t, "POST", "/v1/vault/check", "")
		return f.agent.vaultLoad()
	}
	t.Run("offene Sperre, nginx in Ordnung", func(t *testing.T) {
		f := vaultLive(t)
		if st := gate(f); st.GateHow != vaultShutClosed || st.Live || f.down {
			t.Errorf("%+v", st)
		}
	})
	t.Run("offene Sperre, fremder nginx-Fehler", func(t *testing.T) {
		f := vaultLive(t)
		f.nginxTest = broken
		if st := gate(f); st.GateHow != vaultShutStopped || st.Live || !f.down || !strings.Contains(f.jobErr(), "gestoppt") {
			t.Errorf("%+v %s", st, f.jobErr())
		}
	})
	t.Run("Seite unter anderem Namen", func(t *testing.T) {
		f := vaultLive(t)
		f.open = true
		if st := gate(f); st.GateHow != vaultShutStopped || st.Live || !f.down || strings.Contains(f.jobErr(), "Zugang ist geschlossen") {
			t.Errorf("%+v %s", st, f.jobErr())
		}
	})
	t.Run("nichts geht", func(t *testing.T) {
		f := vaultLive(t)
		f.open, f.stuck = true, true
		if st := gate(f); st.GateHow != vaultShutOpen || !st.Live || !strings.Contains(f.jobErr(), "weiter erreichbar") {
			t.Errorf("%+v %s", st, f.jobErr())
		}
	})
	t.Run("Entfernen bei nginx-Fehler", func(t *testing.T) {
		f := vaultLive(t)
		f.nginxTest = broken
		_, _ = f.call(t, "POST", "/v1/vault/remove", "")
		if !f.down || !strings.Contains(f.jobErr(), "nichts entfernt") || f.scripts[len(f.scripts)-1] == "remove" {
			t.Error(f.jobErr(), f.scripts)
		}
	})
}

func TestVaultAnswers(t *testing.T) {
	serve := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	ask := func(ctx context.Context, ad string) bool { return vaultAnswers(ctx, nil, []string{ad}, "t.example.org") }
	bg := context.Background()
	alive := func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `"2026-12-29T12:00:00.123456Z"`) }
	if !ask(bg, serve(alive)) {
		t.Error("Tresor nicht erkannt")
	}
	if ask(bg, serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>andere Seite</html>") })) {
		t.Error("andere Seite gilt als Tresor")
	}
	if ask(bg, "127.0.0.1:1") {
		t.Error("abgelehnte Verbindung gilt als offen")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0") // nimmt an und schweigt
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(bg, 100*time.Millisecond)
	defer cancel()
	if !ask(ctx, l.Addr().String()) {
		t.Error("ausbleibende Antwort gilt als geschlossen")
	}
	if !vaultProxied("location / { proxy_pass http://127.0.0.1:8222; }", 8222) || vaultProxied("# proxy_pass http://127.0.0.1:8222;\nproxy_pass http://127.0.0.1:82220;", 8222) {
		t.Error("nginx-Einstellung falsch gelesen")
	}
}

// Ändert der Agent sonst etwas an nginx, prüft der nächste Durchgang die Sperre, nicht erst der nächste Tag.
func TestVaultRecheckAfterNginxChange(t *testing.T) {
	f := vaultLive(t)
	now := time.Now()
	f.state(t, func(s *vaultState) { s.LatestAt, s.BackupAt, s.GateAt = now, now, now })
	f.gate = vaultGate{Open: true, Err: "offen"}
	f.agent.vaultTick(context.Background(), now, map[string]time.Time{})
	if f.agent.vaultLoad().GateOpen {
		t.Fatal("ohne Anlass geprüft")
	}
	if err := f.agent.certApplyNginx(context.Background(), func() []string { return nil }); err != nil {
		t.Fatal(err)
	}
	f.agent.vaultTick(context.Background(), now, map[string]time.Time{})
	if !f.agent.vaultLoad().GateOpen {
		t.Error("nicht geprüft")
	}
}

// ── Zustand ───────────────────────────────────────────────────────────────

func TestVaultStateDamaged(t *testing.T) {
	f := vaultLive(t)
	f.write(t, vaultEnvPath, "DOMAIN=\"https://tresor.example.org\"\nROCKET_PORT=\"8222\"\n")
	f.write(t, vaultMetaDir+"/zustand.json", "")
	_, m := f.call(t, "GET", "/v1/vault/status", "")
	st := m["state"].(map[string]any)
	if st["live"] != true || st["name"] != "tresor.example.org" || !strings.Contains(st["note"].(string), "beschädigt") {
		t.Fatalf("%v", st)
	}
	f.gate = vaultGate{Open: true, Err: "offen"} // der offene Zugang wird weiter geprüft und geschlossen
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if st := f.agent.vaultLoad(); st.Live || !st.GateOpen || st.Note == "" {
		t.Errorf("%+v", st)
	}
}

// Der Zustand enthält nichts, was sich aus dem Mail-Kennwort errechnet; gleiche Angaben behalten die Testmail.
func TestVaultMailRev(t *testing.T) {
	f := newVaultFixture(t, false)
	setup := func(pw string) vaultState {
		t.Helper()
		b := strings.Replace(vaultSetupBody("tresor.example.org"), "smtp.example.org", "smtp"+pw+".example.org", 1)
		if _, _ = f.call(t, "POST", "/v1/vault/setup", b); f.jobErr() != "" {
			t.Fatal(f.jobErr())
		}
		return f.agent.vaultLoad()
	}
	a := setup("1")
	f.state(t, func(s *vaultState) { s.TestRev = s.MailRev })
	if b := setup("1"); b.MailRev != a.MailRev || !b.mailOK() {
		t.Error("gleiche Angaben brauchen eine neue Testmail")
	}
	if c := setup("2"); c.MailRev == a.MailRev || c.mailOK() {
		t.Error("geänderte Angaben gelten als geprüft")
	}
	f.scrErr = errVaultScript
	_, _ = f.call(t, "POST", "/v1/vault/setup", strings.Replace(vaultSetupBody("tresor.example.org"), "ab12", "cd34", 1))
	if st := f.agent.vaultLoad(); st.Rev != "ab12" {
		t.Errorf("gescheitertes Einrichten gilt als übernommen: %s", st.Rev)
	}
}

func TestVaultListenUIDs(t *testing.T) {
	const tab = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:201E 00000000:0000 0A 00000000:00000000 00:00000000 00000000   998        0 1\n" +
		"   1: 0100007F:201E 0100007F:9999 01 00000000:00000000 00:00000000 00000000  1000        0 2\n"
	if u := vaultListenUIDs([]string{tab, ""}, 8222); len(u) != 1 || u[0] != "998" {
		t.Error(u)
	}
	if u := vaultListenUIDs([]string{tab}, 8223); len(u) != 0 {
		t.Error(u)
	}
}

func TestVaultEnvLimits(t *testing.T) {
	env := vaultEnvFile("t.example.org", 8222, vaultTestToken, vaultTestSMTP())
	for _, w := range []string{`USER_ATTACHMENT_LIMIT="0"`, `ORG_ATTACHMENT_LIMIT="0"`, `USER_SEND_LIMIT="0"`} {
		if !strings.Contains(env, w) {
			t.Errorf("fehlt: %s", w)
		}
	}
}

// Reihenfolge in den Skripten, die sich ohne Server nicht ausführen lässt.
func TestVaultScriptOrder(t *testing.T) {
	order := func(name, s string, parts ...string) {
		t.Helper()
		at := 0
		for _, p := range parts {
			i := strings.Index(s[at:], p)
			if i < 0 {
				t.Errorf("%s: %q fehlt oder steht zu früh", name, p)
				return
			}
			at += i + len(p)
		}
	}
	own := func(s string) string { return strings.TrimPrefix(s, vaultHelpers) }
	order("Einrichten", own(vaultInstallInner), `"$VAR.neu"`, `db_has "$NAME"_neu`, `"$META.neu/managed"`, `mv -T -- "$META.neu" "$META"`, "set_db_version \"$V\"", "start_service")
	order("Rückspielen", own(vaultRestoreInner), `KEEP="$B"`, "end_sessions", "tauschen", "journal_end rueckspielen", "prune_all", "settle")
	order("Update", own(vaultUpdateInner), "tauschen", "journal_end update", "prune_all", "settle")
	order("Zurücknehmen", vaultHelpers, "restore_undo() {", `journal rueckspielen "zurueck`, "db_swap alt neu")
}
