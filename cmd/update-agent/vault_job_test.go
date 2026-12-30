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
	"regexp"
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
			n, gap := strings.CutSuffix(n, "!")
			if err := os.Mkdir(filepath.Join(dir, n), 0o755); err != nil {
				t.Fatal(err)
			}
			if gap {
				if err := os.WriteFile(filepath.Join(dir, n, "fehlend"), []byte("2\n"), 0o600); err != nil {
					t.Fatal(err)
				}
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
	// Unvollständige verdrängen keine vollständige
	out = run([]string{day("01", "update"), day("02", "update"), day("03", "update"), day("04", "update") + "!", day("05", "update") + "!", day("06", "update") + "!", day("07", "update") + "!"}, "BACKUP="+day("07", "update"))
	if strings.Count(out, "update") != 6 || strings.Contains(out, day("04", "update")) || !strings.Contains(out, day("01", "update")) {
		t.Errorf("unvollständige:\n%s", out)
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
	stops := 0
	a.certs.run = func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "stop" {
			stopped = true
			stops++
		}
		if stops > 1 { // der erste Versuch gelingt nicht: Der Auftrag bleibt so lange belegt
			return "inactive", errors.New("3")
		}
		return "active", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := a.vaultFollow(ctx, "x", nil, io.Discard); !errors.Is(err, errVaultTimeout) || !stopped || stops != 2 {
		t.Error(err, stopped, stops)
	}
	// systemd antwortet nicht: läuft noch – außer das Ergebnis steht schon da
	a.certs.run = func(context.Context, string, ...string) (string, error) {
		return "", errors.New("Failed to connect to bus")
	}
	if a.vaultUnitEnded(context.Background(), "x", false) || !a.vaultUnitEnded(context.Background(), "x", true) {
		t.Error("unklarer Zustand falsch gewertet")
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

// Startet der Agent während des Aufräumens ein zweites Mal neu, zählt dessen Gelingen nicht als Erfolg des Auftrags.
func TestVaultResumeKeepsRecover(t *testing.T) {
	old := vaultFollowEvery
	vaultFollowEvery = time.Millisecond
	defer func() { vaultFollowEvery = old }()
	f := newVaultFixture(t, true)
	const rec = `{"what":"Einrichten","kind":"setup","unit":"u","recover":true,"name":"t.example.org","rev":"neu"}`
	f.write(t, "/var/lib/pdh-dr/tresor-auftrag.json", rec)
	f.write(t, "/var/lib/pdh-dr/tresor-auftrag.log", "@ENDE 0\n")
	run := f.agent.certs.run
	f.agent.certs.run = func(ctx context.Context, name string, args ...string) (string, error) {
		if args[0] == "is-active" { // so sähe ein zweiter Neustart den Vermerk
			if r, ok := f.agent.vaultRecLoad(); !ok || !r.Recover {
				t.Error("Kennzeichen ging verloren")
			}
			return "inactive", errors.New("3")
		}
		return run(ctx, name, args...)
	}
	if !f.agent.vaultResume() || f.agent.vaultLoad().Rev == "neu" || !strings.Contains(f.jobErr(), "unterbrochen") {
		t.Error(f.jobErr(), f.agent.vaultLoad().Rev)
	}
}

// Ein Klick kurz nach dem Agentenstart verdrängt den offenen Auftrag nicht, sondern bringt ihn zuerst zu Ende.
func TestVaultNewJobAfterOld(t *testing.T) {
	old := vaultFollowEvery
	vaultFollowEvery = time.Millisecond
	defer func() { vaultFollowEvery = old }()
	f := newVaultFixture(t, true)
	f.write(t, "/var/lib/pdh-dr/tresor-auftrag.json", `{"what":"Einrichten","kind":"setup","unit":"u","name":"t.example.org","rev":"ab"}`)
	f.write(t, "/var/lib/pdh-dr/tresor-auftrag.log", "@ENDE 0\n")
	code, m := f.call(t, "POST", "/v1/vault/backup", "")
	if code != 409 || !strings.Contains(m["error"].(string), "zuerst zu Ende") || len(f.scripts) != 0 || f.agent.vaultLoad().Rev != "ab" {
		t.Fatal(code, m, f.scripts)
	}
	if !f.agent.vaultResume() { // nicht noch einmal
		t.Error("Wiederaufnahme hängt")
	}
	if code, _ := f.call(t, "POST", "/v1/vault/backup", ""); code != 202 || strings.Join(f.scripts, ",") != "backup" {
		t.Error(code, f.scripts)
	}
}

func TestVaultPause(t *testing.T) {
	f, n := newVaultFixture(t, true), 0
	if d := f.agent.vaultPause(&n, 0); d != 5*time.Minute {
		t.Error(d)
	}
	f.write(t, vaultMetaDir+"/update.pending", "x")
	for i := range 20 {
		if d := f.agent.vaultPause(&n, 0); (d == time.Minute) != (i < 15) {
			t.Error(i, d)
		}
	}
	// Ein langer Durchgang hielt die gemeinsame Sperre: danach ist sie mindestens ebenso lange frei
	if d := f.agent.vaultPause(&n, 12*time.Minute); d != 12*time.Minute {
		t.Error(d)
	}
	if d := f.agent.vaultPause(&n, 5*time.Hour); d != 30*time.Minute {
		t.Error(d)
	}
	f.agent.vault.pair.Store(true)
	if d := f.agent.vaultPause(&n, 0); d != time.Minute {
		t.Error("Verbund: ", d)
	}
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
	f.agent.vault.fetch = func(ctx context.Context, v string, out io.Writer) error {
		f.role = vaultBetween
		return fetch(ctx, v, out)
	}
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

// Voller Datenträger: Schließen und Abschalten gehen trotzdem, der Speicherfehler kommt nur dazu.
func TestVaultClosesWithoutSaving(t *testing.T) {
	block := func(t *testing.T, f *vaultFixture, p string) func() { // die Datei daneben lässt sich nicht anlegen
		if err := os.MkdirAll(f.real(p+".neu"), 0o755); err != nil {
			t.Fatal(err)
		}
		return func() { _ = os.Remove(f.real(p + ".neu")) }
	}
	const state, job = vaultMetaDir + "/zustand.json", "/var/lib/pdh-dr/tresor-auftrag.json"
	for _, full := range [][]string{{state}, {job}, {state, job}} {
		for _, do := range []string{"check", "disable"} {
			t.Run(do+" "+strings.Join(full, "+"), func(t *testing.T) {
				f := vaultLive(t)
				var free []func()
				for _, p := range full {
					free = append(free, block(t, f, p))
				}
				if do == "check" {
					f.gate = vaultGate{Open: true, Err: "offen"}
				}
				if code, m := f.call(t, "POST", "/v1/vault/"+do, ""); code != 202 {
					t.Fatal(code, m)
				}
				if len(f.agent.vaultOwnSites()) != 0 || do == "disable" && !f.down {
					t.Fatal("Zugang bleibt offen: ", f.jobErr())
				}
				st := f.agent.vaultLoad()
				if st.Live || do == "check" && (!st.GateOpen || st.GateHow != vaultShutClosed || !strings.Contains(f.jobErr(), "Der Zugang ist geschlossen")) {
					t.Errorf("%+v %s", st, f.jobErr())
				}
				if full[0] == state && !strings.Contains(f.jobErr(), "nicht speichern") {
					t.Error("Speicherfehler fehlt: ", f.jobErr())
				}
				if full[len(full)-1] == job && !strings.Contains(f.agent.vaultLog(), "HINWEIS: Der Auftrag ließ sich nicht festhalten") {
					t.Error("Hinweis fehlt: ", f.agent.vaultLog())
				}
				for _, g := range free {
					g()
				}
				// Ist wieder Platz, steht der Befund auch in der Datei
				f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
				f.agent.vault.unsaved.Store(nil)
				if st := f.agent.vaultLoad(); st.Live || do == "check" && !st.GateOpen {
					t.Errorf("nicht nachgeholt: %+v", st)
				}
			})
		}
	}
	// Alles andere läuft ohne festgehaltenen Auftrag nicht an
	f := vaultLive(t)
	n := len(f.scripts)
	block(t, f, job)
	if _, _ = f.call(t, "POST", "/v1/vault/backup", ""); len(f.scripts) != n || !strings.Contains(f.jobErr(), "nicht festhalten") {
		t.Error(f.scripts, f.jobErr())
	}
}

// Der Dienst steht, bleibt aber im Autostart: gemeldet und später nachgeholt.
func TestVaultHaltIncomplete(t *testing.T) {
	f := vaultLive(t)
	f.auto = true
	_, _ = f.call(t, "POST", "/v1/vault/disable", "")
	if st := f.agent.vaultLoad(); !f.down || st.Live || !st.Autostart || !strings.Contains(f.jobErr(), "aus dem Start") {
		t.Fatalf("%+v %s", st, f.jobErr())
	}
	_, m := f.call(t, "GET", "/v1/vault/status", "")
	if !strings.Contains(m["state"].(map[string]any)["note"].(string), "aus dem Start") {
		t.Error("Karte ohne Hinweis")
	}
	f.auto = false
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if f.agent.vaultLoad().Autostart || f.jobErr() != "" {
		t.Error("nicht nachgeholt: ", f.jobErr())
	}
	f.agent.vault.active = nil // unklare Antwort von systemd gilt nicht als gestoppt
	f.agent.certs.run = func(context.Context, string, ...string) (string, error) { return "", errors.New("bus") }
	if stopped, auto := f.agent.vaultHalt(context.Background()); stopped || !auto {
		t.Error(stopped, auto)
	}
}

func TestVaultAnswers(t *testing.T) {
	serve := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	ask := func(ctx context.Context, ad string) bool {
		return vaultAnswers(ctx, nil, []string{ad}, "t.example.org")
	}
	bg := context.Background()
	alive := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `"2026-12-29T12:00:00.123456Z"`)
	}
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
	env := vaultEnvFile("t.example.org", 8222, vaultTestToken, vaultTestSMTP(), nil)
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
	order("Besitznachweis", vaultHelpers, "meta_new() {", `"$META.neu/managed"`, `mv -T -- "$META.neu" "$META"`)
	order("Weggestellte Datenbank", vaultHelpers, "alt_weg() {", `backup vorher "$NAME"_alt`, "return 1", `db_drop "$NAME"_alt`, "db_swap() {", "alt_weg || return 1", `db_drop "$NAME"_"$2"`)
	order("Vermerk aus früherer Amtszeit", vaultHelpers, "journal() {", "zeitlinie", ".pending", "recover_stale() {", "--skip-old-files", "alt_weg", "pending_weg", "recover() {", "recover_stale || return 1", "update.pending")
	order("Einrichten", own(vaultInstallInner), `"$VAR.neu"`, `db_has "$NAME"_neu`, "meta_new", "set_db_version \"$V\"", "start_service")
	order("Rückspielen", own(vaultRestoreInner), `KEEP="$B"`, "end_sessions", "tauschen", "settle\njournal_end rueckspielen", "prune_all")
	order("Update", own(vaultUpdateInner), "tauschen", "settle\n    journal_end update", "prune_all")
	// Der Vermerk fällt nie, bevor der gewünschte Betriebszustand wieder gilt
	for n, s := range map[string]string{"Bausteine": vaultHelpers, "Update": own(vaultUpdateInner), "Rückspielen": own(vaultRestoreInner)} {
		if regexp.MustCompile(`journal_end [a-z]+(; |\s+)settle`).MatchString(s) {
			t.Errorf("%s: Vermerk fällt vor dem Betriebszustand", n)
		}
	}
	order("Entfernen", own(vaultRemoveInner), "( recover )", "^vorbereiten", "stop_service", "backup hand", "pending_weg", `rm -f -- "$UNIT"`)
	order("Zurücknehmen", vaultHelpers, "restore_undo() {", `journal rueckspielen "zurueck`, "db_swap alt neu")
}
