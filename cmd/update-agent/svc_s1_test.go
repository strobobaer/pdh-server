package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Stufe 1: Knopf nur für Grafana, code-server und Ollama; Rückfall nur auf das alte Image bzw. die alte Programmversion.

func svcGrafana(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeSrc, *time.Time) {
	a, f, src, now := newSvcAgent(t)
	f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0", ImageID: svcTID("1"), Running: true, HostNet: true, EnvPort: 3000, RestartPolicy: "unless-stopped",
		Mounts: []svcMount{{Type: "volume", Name: "pdh_grafana", Source: "/var/lib/docker/volumes/pdh_grafana/_data", Dest: "/var/lib/grafana", RW: true}}}
	src.tags["grafana/grafana-oss"] = []svcTag{{Name: "11.2.0"}, {Name: "11.3.1", Updated: now.Add(-4 * 24 * time.Hour)}}
	f.httpBody["http://127.0.0.1:3000/grafana/api/health"] = `{"version":"11.2.0"}`
	_, _ = a.svcCheck(context.Background(), true)
	return a, f, src, now
}

func TestSvcS1GrafanaUpdateKeepsPrevAndNeverRestoresData(t *testing.T) {
	a, f, _, _ := svcGrafana(t)
	it := svcView1(t, a, "pdh-grafana")
	if it.Art != svcArtScript || it.Target != "11.3.1" {
		t.Fatalf("%+v", it)
	}
	j, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-grafana", Version: "11.3.1", By: "T"})
	if err != nil || j.Outcome != svcOutOK {
		t.Fatalf("%v %q %s", err, j.Outcome, j.Result)
	}
	if f.called("RunScript install-grafana.sh grafana/grafana-oss:11.3.1") != 1 || f.called("EnvSave") != 1 {
		t.Errorf("Skript/Env: %v", f.calls)
	}
	if f.called("Pull grafana/grafana-oss@sha256:") != 1 {
		t.Errorf("Pull nur über den Digest: %v", f.calls)
	}
	if f.ids[svcKeepRef("pdh-grafana")] != svcTID("1") {
		t.Errorf(":prev zeigt auf das alte Image: %v", f.ids)
	}
	if f.ids[svcKeepJobRef("pdh-grafana", j.ID)] != "" {
		t.Error("Auftragsname nach Erfolg entfernt")
	}
	_, st := a.svcSnapshot()
	if p := st.Services["pdh-grafana"].Previous; p == nil || p.Keep == "" || p.EnvKey != "PDH_GRAFANA_IMAGE" {
		t.Fatalf("Previous: %+v", p)
	}
	// Zurück: nur Image, kein Wiederherstellen von Daten
	f.calls = nil
	j, err = svcStart(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-grafana", Version: "11.2.0", By: "T"})
	if err != nil {
		var nc *svcNeedConfirm
		if !errors.As(err, &nc) {
			t.Fatal(err)
		}
		j, err = svcStart(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-grafana", Version: "11.2.0", By: "T", Force: true, Token: nc.Token})
	}
	if err != nil || j.Outcome != svcOutRollback {
		t.Fatalf("%v %q %s", err, j.Outcome, j.Result)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Restore") || strings.HasPrefix(c, "Backup") || strings.HasPrefix(c, "Pull") || strings.HasPrefix(c, "Build") {
			t.Errorf("Zurück darf nichts zurückspielen, laden oder bauen: %s", c)
		}
	}
	if f.called("EnvRestore") != 1 {
		t.Errorf("alte Zeile in pdh.env wieder einsetzen: %v", f.calls)
	}
}

func TestSvcS1WrongImageRunningReverts(t *testing.T) {
	a, f, _, _ := svcGrafana(t)
	f.badImage = "11.3.1"
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-grafana", Version: "11.3.1"})
	if j.Outcome != svcOutBack {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
	_, st := a.svcSnapshot()
	if st.Services["pdh-grafana"].Previous != nil {
		t.Error(":prev eines früheren Updates bleibt unberührt, hier gab es keins; nach Rückfall kein neues")
	}
	if f.called("EnvRestore") != 1 {
		t.Errorf("%v", f.calls)
	}
}

func TestSvcS1ComposeIsReportOnly(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "pdh-admin-n8n")
	if it.Target == "" || (it.State != svcStNeu && it.State != svcStHaupt) {
		t.Fatalf("neue Version wird gemeldet: %+v", it)
	}
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: it.Target})
	if !errors.Is(err, errSvcManual) {
		t.Fatalf("Compose-Dienste nur melden: %v", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Stop") || strings.HasPrefix(c, "Pull") || strings.HasPrefix(c, "RunScript") {
			t.Errorf("nichts angefasst: %s", c)
		}
	}
}

func TestSvcS1ErrTextNeverLeaksSecrets(t *testing.T) {
	raw := errors.New("docker: Fehler PDH_ADMIN_PASSWORD=geheim123 token=abc")
	got := svcErrText(raw)
	if strings.Contains(got, "geheim123") || strings.Contains(got, "PASSWORD") {
		t.Errorf("roher Fehler gelangt auf die Karte: %q", got)
	}
	if svcErrText(svcFixed("Fester Satz")) != "Fester Satz" {
		t.Error("fester Satz geht durch")
	}
}

func TestSvcS1PutJobWriteFailureDoesNotPublish(t *testing.T) {
	a, _, _, _ := newSvcAgent(t)
	blocker := filepath.Join(t.TempDir(), "datei")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	t.Setenv("PDH_DR_STATE_DIR", filepath.Join(blocker, "unter"))
	err := a.svcPutJob(svcJob{ID: "x", Kind: svcKindUpdate, Service: "s", StartedAt: a.now()})
	if err == nil {
		t.Skip("Zustandsordner trotzdem beschreibbar")
	}
	if cur, _ := a.svcSnapshot(); cur.ID == "x" {
		t.Error("Auftrag nicht veröffentlicht, wenn das Schreiben scheitert")
	}
}

func TestSvcS1ResumeBusyKeepsJobOpen(t *testing.T) {
	a, f, _, _ := svcGrafana(t)
	sc := svcService{Key: "pdh-grafana", Title: "Grafana", Art: svcArtScript, Script: "grafana", C: *f.cs["pdh-grafana"]}
	j := svcJob{ID: "r1", Kind: svcKindUpdate, Service: "pdh-grafana", Art: svcArtScript, From: "11.2.0", To: "11.3.1", ToRef: "11.3.1",
		Phase: svcPhaseChanged, Swapped: true, Svc: &sc, Keep: svcKeepJobRef("pdh-grafana", "r1"), FromRef: "grafana/grafana-oss:11.2.0", FromID: svcTID("1"), StartedAt: a.now(), Step: svcStepSwap}
	f.ids[j.Keep] = svcTID("1")
	if err := a.svcPutJob(j); err != nil {
		t.Fatal(err)
	}
	rel, busy := a.lockTryExclusive(lockService)
	if busy != "" {
		t.Fatal(busy)
	}
	if a.svcResumeOnce() {
		t.Fatal("belegte Sperre: nicht erledigt")
	}
	if cur, _ := a.svcSnapshot(); !cur.open() {
		t.Fatal("Auftrag bleibt offen")
	}
	rel()
	if !a.svcResumeOnce() {
		t.Fatal("jetzt erledigt")
	}
	if cur, _ := a.svcSnapshot(); cur.Outcome != svcOutBack {
		t.Fatalf("%q %s", cur.Outcome, cur.Result)
	}
}

func TestSvcS1ConfirmTokenBound(t *testing.T) {
	a, _, _, _ := newSvcAgent(t)
	tok := a.svcConfirmIssue("update", "x", "1.0|sha256:a|h")
	if a.svcConfirmTake(tok, "update", "x", "1.0|sha256:b|h") {
		t.Error("anderer Digest")
	}
	tok = a.svcConfirmIssue("update", "x", "1.0|sha256:a|h")
	if a.svcConfirmTake(tok, "update", "y", "1.0|sha256:a|h") || a.svcConfirmTake(tok, "update", "x", "1.0|sha256:a|h") {
		t.Error("Token ist einmalig und verbraucht")
	}
	if a.svcConfirmTake("", "update", "x", "t") {
		t.Error("leeres Token")
	}
}

func svcOllamaSetup(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeSrc) {
	a, f, src, now := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true, Prefix: "/usr/local", Version: "0.5.7"}
	f.ollamaVer, f.origVer, f.installVer = "0.5.7", "0.5.7", "0.6.1"
	src.releases = []svcRelease{{Version: "0.6.1", URL: "https://github.com/ollama/ollama/releases/download/v0.6.1/ollama-linux-amd64.tgz", SHA256: strings.Repeat("a", 64), Name: "ollama-linux-amd64.tgz", Published: now.Add(-4 * 24 * time.Hour)}}
	_, _ = a.svcCheck(context.Background(), true)
	return a, f, src
}

func TestSvcS1OllamaOKAndRevertUsesVerifiedProg(t *testing.T) {
	a, f, _ := svcOllamaSetup(t)
	f.failInstall = true
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "ollama", Version: "0.6.1"})
	if j.Outcome != svcOutBack {
		t.Fatalf("%q %s %v", j.Outcome, j.Result, f.calls)
	}
	if f.called("OllamaInstall") != 2 || !strings.Contains(strings.Join(f.calls, "|"), "ollama-prog.tar "+strings.Repeat("b", 64)) {
		t.Errorf("Rückfall entpackt die gesicherte Programmdatei mit Prüfsumme: %v", f.calls)
	}
}

func TestSvcS1OllamaNeedsChecksum(t *testing.T) {
	a, f, src := svcOllamaSetup(t)
	src.releases[0].SHA256 = ""
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "ollama"); it.State == svcStNeu && it.Target == "0.6.1" {
		t.Errorf("ohne Prüfsumme kein Angebot: %+v", it)
	}
	_ = f
}

func TestSvcS1DownloadHostsOnlyGitHub(t *testing.T) {
	for u, want := range map[string]bool{
		"https://github.com/ollama/ollama/releases/download/v1/x.tgz": true,
		"https://objects.githubusercontent.com/x":                     true,
		"https://evil.example/x":                                      false,
		"https://github.com.evil.example/x":                           false,
		"http://github.com/x":                                         false,
	} {
		pu, _ := url.Parse(u)
		if got := pu.Scheme == "https" && svcDLHostOK(pu.Hostname()); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
}
