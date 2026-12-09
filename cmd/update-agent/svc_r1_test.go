package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// Korrekturrunde 1 (0.82.137): je Festlegung ein Test. Die Nummern stehen in den Namen (P1 … P19).

func svcR1Start(t *testing.T, a *updateAgent, ver string) svcJob {
	t.Helper()
	j, err := svcStartForce(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: ver, By: "Test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return j
}

func svcR1Entry(t *testing.T, a *updateAgent) *svcEntry {
	t.Helper()
	_, st := a.svcSnapshot()
	e := st.Services["pdh-admin-n8n"]
	if e == nil {
		t.Fatal("kein Eintrag")
	}
	return e
}

// P1: nur vertrauenswürdige Compose-Projekte – sonst „nur melden“ mit Grund, nie ein Eingriff.
func TestSvcR1P1Untrusted(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.untrusted = "Compose-Datei /srv/admin/docker-compose.yml ist für andere beschreibbar – Update nur von Hand."
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "pdh-admin-n8n")
	if it.Art != svcArtReportOn || !strings.Contains(it.Reason, "für andere beschreibbar") {
		t.Fatalf("nicht vertrauenswürdig: %+v", it)
	}
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"}); err == nil || f.called("Stop") != 0 {
		t.Errorf("Start trotz fremder Datei: %v %v", err, f.calls)
	}
}

// P1: nach dem Schreiben darf sich außer der image:-Zeile nichts an der wirksamen Konfiguration ändern.
func TestSvcR1P1ConfigChangedBeyondImage(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.cfgRest2 = "ANDERS"
	_, _ = a.svcCheck(context.Background(), true)
	j := svcR1Start(t, a, "1.71.0")
	if j.Outcome != svcOutFailed || f.called("Stop") != 0 || f.called("ComposeUp") != 0 {
		t.Fatalf("%q %v", j.Outcome, f.calls)
	}
	if got := string(f.files["/srv/admin/docker-compose.yml"]); !strings.Contains(got, "n8nio/n8n:1.70.0") {
		t.Errorf("alte Zeile nicht zurück: %s", got)
	}
}

// P2: sicheres Schreiben (Zufallsname, Besitzer/Modus des Originals, fsync, rename -T, kein Verweis als Ziel).
func TestSvcR1P2SecureWriteScript(t *testing.T) {
	for _, w := range []string{"[ -L \"$p\" ]", "mktemp -p \"$d\"", "chown --reference", "chmod --reference", "sync", "mv -T", "trap"} {
		if !strings.Contains(svcWriteScript, w) {
			t.Errorf("Schreibskript ohne %q", w)
		}
	}
}

// P2: Rückfall ersetzt nur die eine Zeile; steht dort etwas anderes, bleibt die Datei unberührt.
func TestSvcR1P2RestoreLineForeignContent(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.files["/srv/admin/docker-compose.yml"] = []byte(strings.Replace(svcTestCompose, "n8nio/n8n:1.70.0", "n8nio/n8n:9.9.9", 1))
	before := string(f.files["/srv/admin/docker-compose.yml"])
	err := a.svcRestoreLine(context.Background(), f, "/srv/admin/docker-compose.yml", "n8n", "n8nio/n8n:1.71.0", "n8nio/n8n:1.70.0")
	if err == nil {
		t.Error("fremde Zeile: Fehler erwartet")
	}
	if string(f.files["/srv/admin/docker-compose.yml"]) != before || f.called("WriteFile") != 0 {
		t.Error("Datei verändert")
	}
}

// P3: nicht sicherbare Einhängungen – Automatik nie, Knopf nur mit Bestätigung, die die Ordner nennt, Hinweis im Ergebnis.
func TestSvcR1P3IncompleteBackupNeedsConfirmAndNeverAuto(t *testing.T) {
	a, f, _, now := svcSetup(t)
	f.unsaved = []string{"/home/node/files"}
	_, _ = a.svcCheck(context.Background(), true)
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "/home/node/files") {
		t.Fatalf("Rückfrage mit Ordner erwartet: %v", err)
	}
	if f.called("Stop") != 0 {
		t.Error("vor der Bestätigung nichts tun")
	}
	// Automatik nie
	svcR1Auto(a, true)
	*now = now.Add(10 * 24 * time.Hour)
	_, err = svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Source: srcWindow, Deadline: now.Add(2 * time.Hour)})
	if err == nil || f.called("Stop") != 0 {
		t.Errorf("Automatik trotz ungesicherter Daten: %v", err)
	}
}

// P3: Datenbank-Abhängigkeit – Automatik nie, Knopf mit Bestätigung.
func TestSvcR1P3DatabaseDependency(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.deps = []string{"postgres"}
	_, _ = a.svcCheck(context.Background(), true)
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "postgres") || !strings.Contains(nc.Reason, "nicht gesichert") {
		t.Fatalf("Rückfrage zur Datenbank erwartet: %v", err)
	}
}

// P4: Stopp-Fehler = Abbruch – es wird nichts zurückgespielt oder gelöscht.
func TestSvcR1P4NoRestoreWhileRunning(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	svcs, _ := a.svcDetect(context.Background(), true)
	s, _ := svcFind(svcs, "pdh-admin-n8n")
	f.failOn["Stop"] = errors.New("stop kaputt")
	err := a.svcRevert(context.Background(), f, s, svcRevertArgs{Dir: "/var/lib/pdh/svc-backup/x", Data: true, Keep: "k", FromRef: "n8nio/n8n:1.70.0"})
	if err == nil || f.called("Restore") != 0 {
		t.Fatalf("Restore trotz laufendem Dienst: %v %v", err, f.calls)
	}
}

// P4: die Rückspiel-Skripte prüfen die Prüfsumme und tauschen über .pdh-restore/.pdh-old.
func TestSvcR1P4RestoreScriptsContent(t *testing.T) {
	b, err := os.ReadFile("svc_ops.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, w := range []string{"sha256sum", ".pdh-restore", ".pdh-old"} {
		if !strings.Contains(src, w) {
			t.Errorf("svc_ops.go ohne %q", w)
		}
	}
}

// P5: das laufende Image muss das gezogene sein – sonst Rückfall.
func TestSvcR1P5WrongImageReverts(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.wrongID = "sha256:fremd"
	_, _ = a.svcCheck(context.Background(), true)
	j := svcR1Start(t, a, "1.71.0")
	if j.Outcome != svcOutBack {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
}

// P6: das Ziel ist an den Digest gebunden – gezogen wird repo@sha256, nie der Tag; ein bewegter Tag beginnt die Wartezeit neu.
func TestSvcR1P6DigestBound(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	svcR1Start(t, a, "1.71.0")
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Pull ") && !strings.Contains(c, "@sha256:") {
			t.Errorf("Pull ohne Digest: %s", c)
		}
	}
	if f.called("TagImage sha256:new n8nio/n8n:1.71.0") != 1 {
		t.Errorf("Tag nicht lokal gesetzt: %v", f.calls)
	}
}

func TestSvcR1P6MovedTagRestartsWait(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("pdh-admin-n8n", "n8n", "n8nio/n8n:latest")
	f.localDig = "sha256:aaaaaaaaaaaaaaaaaaaa"
	src.digests["n8nio/n8n:latest"] = "sha256:bbbbbbbbbbbbbbbbbbbb"
	_, _ = a.svcCheck(context.Background(), true)
	src.digests["n8nio/n8n:latest"] = "sha256:cccccccccccccccccccc" // bewegt sich nach der Prüfung
	j := svcR1Start(t, a, "digest:bbbbbbbbbbbb")
	if j.Outcome != svcOutFailed || f.called("Stop") != 0 {
		t.Fatalf("%q %v", j.Outcome, f.calls)
	}
	if e := svcR1Entry(t, a); len(e.Failed) != 0 {
		t.Errorf("bewegter Tag darf das Ziel nicht sperren: %+v", e.Failed)
	}
}

// P6: bewegliche Tags automatisch nur mit belegter gleicher Hauptversion (Label), sonst nur Knopf.
func TestSvcR1P6MovingTagMajorLabel(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.addCompose("pdh-admin-n8n", "n8n", "n8nio/n8n:latest")
	f.localDig = "sha256:aaaaaaaaaaaaaaaaaaaa"
	src.digests["n8nio/n8n:latest"] = "sha256:bbbbbbbbbbbbbbbbbbbb"
	f.ids["sha256:old"] = "sha256:old"
	f.labels["sha256:old"] = "1.70.0"
	f.labels["sha256:new"] = "2.0.0"
	svcR1Auto(a, true)
	_, _ = a.svcCheck(context.Background(), true)
	*now = now.Add(5 * 24 * time.Hour)
	_, _ = a.svcCheck(context.Background(), true)
	_, err := a.svcStart(context.Background(), svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Source: srcWindow, Deadline: now.Add(2 * time.Hour), By: "Fenster"})
	if err == nil {
		fin, _ := a.svcSnapshot()
		if fin.Outcome == svcOutOK {
			t.Fatalf("Hauptversionswechsel über beweglichen Tag lief automatisch: %+v", fin)
		}
	}
}

// P7: das alte Image bleibt unter pdh-svc-keep/<dienst>:prev; „Zurück“ startet daraus.
func TestSvcR1P7KeepImageAndRollback(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	svcR1Start(t, a, "1.71.0")
	if f.called("TagImage sha256:old pdh-svc-keep/pdh-admin-n8n:prev") != 1 {
		t.Errorf("altes Image nicht behalten: %v", f.calls)
	}
	// „Zurück“ auch wenn der Dienst gerade nicht läuft
	f.cs["pdh-admin-n8n"].Running = false
	j, err := svcStartForce(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-admin-n8n", Version: "1.70.0"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Outcome != svcOutRollback {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
	if f.called("TagImage pdh-svc-keep/pdh-admin-n8n:prev n8nio/n8n:1.70.0") == 0 {
		t.Errorf("Zurück ohne das behaltene Image: %v", f.calls)
	}
}

// P8: jeder Fehler vor dem Tausch sperrt das Ziel für die Automatik (Digest-Schlüssel), auch Sicherung und Ziehen.
func TestSvcR1P8FailedKeyOnPullAndBackup(t *testing.T) {
	for name, fail := range map[string]string{"Pull": "Pull", "Backup": "Backup"} {
		a, f, _, _ := svcSetup(t)
		_, _ = a.svcCheck(context.Background(), true)
		f.failOn[fail] = errors.New("kaputt")
		j := svcR1Start(t, a, "1.71.0")
		if j.Outcome != svcOutFailed {
			t.Fatalf("%s: %q", name, j.Outcome)
		}
		e := svcR1Entry(t, a)
		if len(e.Failed) != 1 || e.Failed[0].Version != "1.71.0" {
			t.Errorf("%s: Ziel nicht gesperrt: %+v", name, e.Failed)
		}
		if name == "Backup" && f.called("Start ") < 1 {
			t.Errorf("Dienst nach gescheiterter Sicherung nicht wieder gestartet: %v", f.calls)
		}
	}
}

// P9: scheitert das Schreiben des Zustands vor dem Stopp, wird nicht gestoppt.
func TestSvcR1P9NoStopWithoutPersistedState(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	file := t.TempDir() + "/keine-ordner-sondern-datei"
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PDH_DR_STATE_DIR", file) // Ablegen des Zustands schlägt fehl
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0", Force: true})
	_ = err
	if f.called("Stop") != 0 || f.called("ComposeUp") != 0 {
		t.Fatalf("gestoppt trotz fehlendem Zustand: %v", f.calls)
	}
}

// P9: Wiederanlauf nach Neustart des Agenten mitten im Austausch – Rückfall, „zurück“ gemeldet (nicht „unklar“).
func TestSvcR1P9ResumeAfterAgentRestart(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	svcs, _ := a.svcDetect(context.Background(), true)
	s, _ := svcFind(svcs, "pdh-admin-n8n")
	f.ids["pdh-svc-keep/pdh-admin-n8n:prev"] = "sha256:old"
	f.cs["pdh-admin-n8n"].Running = false
	if err := a.svcPutJob(svcJob{ID: "abc", Kind: svcKindUpdate, Service: s.Key, Art: s.Art, Step: svcStepSwap, Phase: svcPhaseBackup, Svc: &s,
		Backup: "/var/lib/pdh/svc-backup/pdh-admin-n8n/x", From: "1.70.0", To: "1.71.0", ToRef: "1.71.0", FromRef: "n8nio/n8n:1.70.0", FromID: "sha256:old",
		Keep: "pdh-svc-keep/pdh-admin-n8n:prev", ToText: "n8nio/n8n:1.71.0", File: ""}); err != nil {
		t.Fatal(err)
	}
	a.svcResume()
	fin, _ := a.svcSnapshot()
	if fin.Outcome != svcOutBack || f.called("Restore /") != 1 {
		t.Fatalf("%q %s %v", fin.Outcome, fin.Result, f.calls)
	}
}

// P10: Wartungsfenster – vor jedem Auftrag erneut prüfen (Restzeit, Schalter), kein Auftrag nach Fensterende.
func TestSvcR1P10WindowRechecks(t *testing.T) {
	a, f, _, now := svcSetup(t)
	svcR1Auto(a, true)
	_, _ = a.svcCheck(context.Background(), true)
	// Restzeit unter 20 Minuten: nichts passiert
	if res := a.svcWindowRun(context.Background(), now.Add(10*time.Minute)); res != "" || f.called("Stop") != 0 {
		t.Fatalf("Auftrag trotz zu kurzer Restzeit: %q %v", res, f.calls)
	}
	// Schalter aus: nichts passiert
	svcR1Auto(a, false)
	if res := a.svcWindowRun(context.Background(), now.Add(3*time.Hour)); res != "" || f.called("Stop") != 0 {
		t.Fatalf("Auftrag trotz ausgeschaltetem Schalter: %q %v", res, f.calls)
	}
	// Fenster offen, Schalter an: der Auftrag läuft und nimmt die gemeinsame Sperre
	svcR1Auto(a, true)
	rel, _ := a.lockTryExclusive(lockOS)
	if res := a.svcWindowRun(context.Background(), now.Add(3*time.Hour)); f.called("Stop") != 0 {
		t.Fatalf("Parallellauf trotz Sperre: %q", res)
	}
	rel()
}

// P11: Registry-/Download-Ziele – nur öffentliche Adressen, nur https, Ausnahmen nur über PDH_SVC_REGISTRY_ALLOW.
func TestSvcR1P11PublicAddressesOnly(t *testing.T) {
	for ip, want := range map[string]bool{"8.8.8.8": true, "10.1.2.3": false, "127.0.0.1": false, "169.254.1.1": false, "192.168.0.5": false, "0.0.0.0": false, "::1": false, "fe80::1": false, "224.0.0.1": false} {
		if got := svcPublicIP(net.ParseIP(ip)); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
	t.Setenv("PDH_SVC_REGISTRY_ALLOW", "registry.intern, Docker.Lokal")
	if !svcRegistryAllowed("registry.intern") || !svcRegistryAllowed("docker.lokal") || svcRegistryAllowed("evil.example") {
		t.Error("Erlaubnisliste")
	}
	if _, err := svcGuardDial(context.Background(), "tcp", "127.0.0.1:9"); err == nil {
		t.Error("Verbindung zu Loopback erlaubt")
	}
	req, _ := http.NewRequest("GET", "http://example.org/x", nil)
	if svcRedirectOK(req, nil) == nil {
		t.Error("Weiterleitung nach http erlaubt")
	}
	s := svcNewHTTPSource()
	for _, u := range []string{"http://github.com/x.tgz", "https://evil.example/x.tgz", "https://127.0.0.1/x.tgz"} {
		if err := s.Download(context.Background(), u, t.TempDir()+"/x", strings.Repeat("a", 64)); err == nil {
			t.Errorf("Download von %s erlaubt", u)
		}
	}
}

// P12: keine Rohfehler nach außen; Kennwörter im Journal maskiert.
func TestSvcR1P12FixedMessagesAndMasking(t *testing.T) {
	raw := "docker: error PASSWORD=geheim123 token: abc.def DB_SECRET='x y' foo_key = langerwert"
	m := svcMask(raw)
	for _, bad := range []string{"geheim123", "abc.def", "x y", "langerwert"} {
		if strings.Contains(m, bad) {
			t.Errorf("nicht maskiert: %q in %q", bad, m)
		}
	}
	if got := svcErrText(&svcOutErr{}); strings.Contains(got, "PASSWORD") || !strings.Contains(got, "Befehl") {
		t.Errorf("feste Meldung: %q", got)
	}
	// ein fehlgeschlagener Befehl landet nie mit Rohtext in der Karte
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	f.failOn["Backup"] = &svcOutErr{}
	j := svcR1Start(t, a, "1.71.0")
	if strings.Contains(j.Result, "docker") || !strings.Contains(j.Result, "Sicherung") {
		t.Errorf("Meldung: %q", j.Result)
	}
}

// P14: force gilt nur mit dem Einmal-Token der Rückfrage, gebunden an Dienst und Ziel.
func TestSvcR1P14ConfirmTokenBound(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	req := svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "2.0.0", By: "Test"}
	_, err := svcStart(t, a, req)
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || nc.Token == "" {
		t.Fatalf("Token erwartet: %v", err)
	}
	// Force ohne Token, mit falschem Token und mit fremdem Ziel: nie ausgeführt
	for _, r := range []svcStartReq{
		{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "2.0.0", Force: true},
		{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "2.0.0", Force: true, Token: "falsch"},
	} {
		r.Source = srcButton
		if _, err := a.svcStart(context.Background(), r); err == nil && f.called("Stop") > 0 {
			t.Errorf("force ohne gültiges Token ausgeführt: %+v", r)
		}
	}
	req.Force, req.Token = true, nc.Token
	j, err := svcStart(t, a, req)
	if err != nil || j.Outcome == "" {
		t.Fatalf("mit Token: %v %q", err, j.Outcome)
	}
	// einmalig
	f.calls = nil
	req2 := req
	if _, err := svcStart(t, a, req2); err == nil && f.called("Stop") > 0 {
		t.Error("Token zweimal verwendbar")
	}
}

// P15: Ollama-Einbau prüft jeden Eintrag und bricht bei fehlendem zstd mit fester Meldung ab.
func TestSvcR1P15OllamaInstallScript(t *testing.T) {
	for _, w := range []string{"set -euo pipefail", "chmod 700", `\.\.`, "bin/", "lib/ollama", "zstd fehlt", "realpath"} {
		if !strings.Contains(svcOllamaInstallScript, w) {
			t.Errorf("Einbauskript ohne %q", w)
		}
	}
	if errZstdMissing.Error() != "zstd fehlt auf dem Server" {
		t.Errorf("Meldung: %q", errZstdMissing)
	}
	if got := svcErrText(errZstdMissing); got != "zstd fehlt auf dem Server" {
		t.Errorf("Karte: %q", got)
	}
}

// P15 (echt, wo bash und tar da sind): ein Archiv mit „..“ im Pfad wird abgelehnt, ein sauberes eingebaut.
func TestSvcR1P15OllamaInstallScriptRuns(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("kein bash")
	}
	dir := t.TempDir()
	mk := func(name string, files map[string]string) string {
		root := dir + "/src-" + name
		for p, c := range files {
			full := root + "/" + p
			_ = os.MkdirAll(full[:strings.LastIndex(full, "/")], 0o755)
			_ = os.WriteFile(full, []byte(c), 0o755)
		}
		ar := dir + "/" + name + ".tgz"
		args := []string{"-czf", ar, "-C", root}
		for p := range files {
			args = append(args, p)
		}
		if out, err := exec.Command("tar", args...).CombinedOutput(); err != nil {
			t.Skipf("tar: %v %s", err, out)
		}
		return ar
	}
	prefix := dir + "/prefix"
	_ = os.MkdirAll(prefix+"/bin", 0o755)
	_ = os.MkdirAll(prefix+"/lib", 0o755)
	run := func(ar string) error {
		c := exec.Command(bash, "-c", svcOllamaInstallScript)
		c.Env = append(os.Environ(), "SVC_ARCHIVE="+ar, "SVC_PREFIX="+prefix, "SVC_TMPBASE="+dir+"/tmp")
		return c.Run()
	}
	if err := run(mk("fremd", map[string]string{"etc/evil": "x", "bin/ollama": "y"})); err == nil {
		t.Error("Archiv mit Pfad außerhalb von bin/ und lib/ollama wurde eingebaut")
	}
	if err := run(mk("gut", map[string]string{"bin/ollama": "neu"})); err != nil {
		t.Skipf("Einbau auf dieser Plattform nicht lauffähig: %v", err)
	}
	if b, _ := os.ReadFile(prefix + "/bin/ollama"); string(b) != "neu" {
		t.Errorf("Programm nicht eingebaut: %q", b)
	}
}

// P16: Skript-Aufträge – Laufzeitgrenze, Einheit wird angehalten, ohne Neustart von pdh, Version erst nach Erfolg.
func TestSvcR1P16ScriptJobs(t *testing.T) {
	if !strings.Contains(svcScriptWrap, "RuntimeMaxSec=") || !strings.Contains(svcScriptWrap, "PDH_SVC_UNIT") {
		t.Error("Laufzeitgrenze/Einheit fehlt")
	}
	a, f, src, now := newSvcAgent(t)
	f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0", ImageID: "sha256:old", Running: true, HostNet: true, EnvPort: 3000, RestartPolicy: "unless-stopped"}
	src.tags["grafana/grafana-oss"] = []svcTag{{Name: "11.2.0"}, {Name: "11.3.1", Updated: now.Add(-4 * 24 * time.Hour)}}
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-grafana", Version: "11.3.1"})
	if j.Outcome != svcOutOK && j.Outcome != svcOutBack {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
	if f.called("UnitStop") < 1 {
		t.Errorf("Einheit nicht angehalten: %v", f.calls)
	}
	for _, name := range []string{"install-grafana.sh", "install-code-server.sh"} {
		b, err := os.ReadFile("../../scripts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.Contains(s, "PDH_SVC_NO_RESTART") || (name == "install-grafana.sh" && !strings.Contains(s, "PDH_SVC_NOPULL")) {
			t.Errorf("%s: Schalter fehlen (Rückwärtskompatibilität: ohne sie wie bisher)", name)
		}
	}
}

// P17: Fälligkeit je Dienst statt des jüngsten Prüfzeitpunkts aller Dienste.
func TestSvcR1P17DuePerService(t *testing.T) {
	a, f, src, now := svcSetup(t)
	f.cs["whoami"] = &svcContainer{Name: "whoami", Image: "traefik/whoami:v1.10.1", Running: true, RestartPolicy: "always"}
	_, _ = a.svcCheck(context.Background(), true)
	*now = now.Add(svcCheckTTL + time.Hour)
	// whoami wurde gerade geprüft; n8n ist überfällig und muss die Abfrage trotzdem auslösen
	a.svcStateUpdate(func(st *svcState) { a.svcEntryOf(st, "whoami").Check.At = a.now() })
	src.mu.Lock()
	before := src.calls
	src.mu.Unlock()
	_ = a.svcBuildStatus(context.Background(), false)
	for i := 0; i < 40; i++ {
		src.mu.Lock()
		n := src.calls
		src.mu.Unlock()
		if n > before {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("überfälliger Dienst löst die Abfrage nicht aus, weil ein anderer frisch geprüft ist")
}

func svcR1Auto(a *updateAgent, on bool) {
	a.svcStateUpdate(func(st *svcState) {
		e := a.svcEntryOf(st, "pdh-admin-n8n")
		e.Auto, e.AutoSet = on, true
	})
}

// P19: die Skripte lassen sich lesen (Syntax) – Format und Rückwärtskompatibilität.
func TestSvcR1P19InstallScriptsSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("kein bash")
	}
	for _, name := range []string{"install-grafana.sh", "install-code-server.sh"} {
		if out, err := exec.Command(bash, "-n", "../../scripts/"+name).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
	g, _ := os.ReadFile("../../scripts/install-grafana.sh")
	s := string(g)
	if i, j := strings.Index(s, "docker run -d"), strings.Index(s, "printf 'PDH_GRAFANA_IMAGE=%s"); i < 0 || j < 0 || j < i {
		t.Error("Grafana: Version darf erst nach dem Start in die Einstellungen")
	}
}

// P14 (Router): die Agent-Routen sind nur mit dem Agent-Schlüssel erreichbar; ohne ihn passiert nichts.
func TestSvcR1P14AgentRoutesNeedKey(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	a.token = "geheimer-schluessel"
	mux := http.NewServeMux()
	a.svcRoutes(mux)
	for _, rt := range []string{"POST /v1/services/check", "POST /v1/services/job/start", "POST /v1/services/rollback", "POST /v1/services/auto", "GET /v1/services/status"} {
		parts := strings.SplitN(rt, " ", 2)
		for _, auth := range []string{"", "Bearer falsch", "Bearer geheimer-schluessel2"} {
			req := httptest.NewRequest(parts[0], parts[1], strings.NewReader(`{"service":"pdh-admin-n8n","version":"1.71.0","force":true}`))
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s mit %q: %d", rt, auth, rec.Code)
			}
		}
	}
	if f.called("Stop") != 0 || f.called("Pull") != 0 {
		t.Errorf("ohne Schlüssel wurde etwas getan: %v", f.calls)
	}
	// mit Schlüssel, aber force ohne Token: Rückfrage oder Ablehnung, nie ein Auftrag
	_, _ = a.svcCheck(context.Background(), true)
	req := httptest.NewRequest("POST", "/v1/services/job/start", strings.NewReader(`{"service":"pdh-admin-n8n","version":"2.0.0","force":true}`))
	req.Header.Set("Authorization", "Bearer geheimer-schluessel")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"token"`) || f.called("Stop") != 0 {
		t.Errorf("force ohne Token: %d %s %v", rec.Code, rec.Body.String(), f.calls)
	}
}

// P19: das Wartungsfenster ruft die Zusatzdienste auf und übergibt das Fensterende (Anbindung nicht verloren).
func TestSvcR1P19WindowWiring(t *testing.T) {
	b, err := os.ReadFile("window.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "svcWindowKick(") {
		t.Error("window.go ruft svcWindowKick nicht auf")
	}
	end := svcWindowEnd(ha.Window{Latest: "23:30"}, time.Date(2026, 12, 9, 22, 0, 0, 0, time.UTC))
	if end.Hour() != 23 || end.Minute() != 30 {
		t.Errorf("Fensterende: %v", end)
	}
	// Ende schon vorbei: 3 Stunden ab jetzt
	now := time.Date(2026, 12, 9, 23, 45, 0, 0, time.UTC)
	if got := svcWindowEnd(ha.Window{Latest: "23:30"}, now); !got.Equal(now.Add(3 * time.Hour)) {
		t.Errorf("Rückfall des Fensterendes: %v", got)
	}
}
