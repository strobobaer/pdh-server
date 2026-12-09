package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSvcParseImage(t *testing.T) {
	cases := []struct {
		in   string
		want svcImageRef
		ok   bool
	}{
		{"grafana/grafana-oss:11.2.0", svcImageRef{"docker.io", "grafana/grafana-oss", "11.2.0"}, true},
		{"n8nio/n8n", svcImageRef{"docker.io", "n8nio/n8n", "latest"}, true},
		{"nginx:1.27", svcImageRef{"docker.io", "library/nginx", "1.27"}, true},
		{"ghcr.io/open-webui/open-webui:main", svcImageRef{"ghcr.io", "open-webui/open-webui", "main"}, true},
		{"docker.n8n.io/n8nio/n8n:1.70.0", svcImageRef{"docker.n8n.io", "n8nio/n8n", "1.70.0"}, true},
		{"registry-1.docker.io/dpage/pgadmin4:8.12", svcImageRef{"docker.io", "dpage/pgadmin4", "8.12"}, true},
		{"x@sha256:abc", svcImageRef{}, false},
		{"${IMAGE}:1", svcImageRef{}, false},
		{"", svcImageRef{}, false},
	}
	for _, c := range cases {
		got, ok := svcParseImage(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%q: %v %v, erwartet %v %v", c.in, got, ok, c.want, c.ok)
		}
	}
	if r, _ := svcParseImage("nginx:1.27"); r.String() != "nginx:1.27" {
		t.Errorf("String: %s", r.String())
	}
}

func tags(names ...string) []svcTag {
	var out []svcTag
	for _, n := range names {
		out = append(out, svcTag{Name: n})
	}
	return out
}

func TestSvcPickLatest(t *testing.T) {
	// gleiche Art: keine Vorabversionen, keine anderen Endungen, nur höhere
	p := svcPickLatest("11.2.0", tags("11.2.0", "11.2.1", "11.3.0", "11.4.0-rc1", "11.4.0-beta2", "12.0.0", "11.3.0-ubuntu", "latest", "10.9.9", "11.5"))
	if p.Moving || p.Latest.Name != "12.0.0" || !p.Major || p.SameMajor.Name != "11.3.0" {
		t.Errorf("Auswahl: %+v", p)
	}
	// Endung -alpine
	p = svcPickLatest("1.70.0-alpine", tags("1.71.0", "1.71.0-alpine", "1.72.0-alpine", "2.0.0-alpine", "1.73.0-nightly-alpine"))
	if p.Latest.Name != "2.0.0-alpine" || p.SameMajor.Name != "1.72.0-alpine" {
		t.Errorf("alpine: %+v", p)
	}
	// nichts Neueres
	p = svcPickLatest("11.2.0", tags("11.2.0", "11.1.9"))
	if p.Latest.Name != "" || p.Major {
		t.Errorf("nichts Neueres: %+v", p)
	}
	// bewegliche Tags
	for _, tg := range []string{"latest", "stable", "1", "alpine", "main"} {
		if !svcPickLatest(tg, tags("2.0.0")).Moving || !svcIsMovingTag(tg) {
			t.Errorf("%s ist beweglich", tg)
		}
	}
	// zwei Teile (pgAdmin): gleiche Zahl der Teile
	p = svcPickLatest("8.12", tags("8.13", "8.12.1", "9.0", "snapshot"))
	if p.Latest.Name != "9.0" || p.SameMajor.Name != "8.13" || !p.Major {
		t.Errorf("zwei Teile: %+v", p)
	}
}

func TestSvcAutoOK(t *testing.T) {
	now := time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)
	if svcAutoOK(time.Time{}, now) {
		t.Error("ohne Erscheinungsdatum nie")
	}
	if svcAutoOK(now.Add(-71*time.Hour), now) || !svcAutoOK(now.Add(-72*time.Hour), now) {
		t.Error("Karenz genau 3 Tage")
	}
}

func TestSvcReplaceImageLine(t *testing.T) {
	out, err := svcReplaceImageLine(svcTestCompose, "n8n", "n8nio/n8n:1.70.0", "n8nio/n8n:1.71.2")
	if err != nil || !strings.Contains(out, "image: n8nio/n8n:1.71.2\n") || !strings.Contains(out, "image: postgres:16") || !strings.Contains(out, "restart: always") {
		t.Fatalf("Austausch: %v\n%s", err, out)
	}
	// alles andere unverändert
	if strings.Replace(out, "1.71.2", "1.70.0", 1) != svcTestCompose {
		t.Error("nur die eine Zeile darf sich ändern")
	}
	// Anführungszeichen und Kommentar
	q := "services:\n  web:\n    image: \"a/b:1.0.0\" # fest\n"
	out, err = svcReplaceImageLine(q, "web", "a/b:1.0.0", "a/b:1.1.0")
	if err != nil || out != "services:\n  web:\n    image: \"a/b:1.1.0\" # fest\n" {
		t.Errorf("Quote: %v %q", err, out)
	}
	// zwei Treffer im Block
	two := "services:\n  web:\n    image: a/b:1.0.0\n    x:\n      image: a/b:1.0.0\n"
	if _, err := svcReplaceImageLine(two, "web", "a/b:1.0.0", "a/b:1.1.0"); !errors.Is(err, errSvcManyImage) {
		t.Errorf("mehrfach: %v", err)
	}
	// gleicher Wert bei zwei Diensten: nur der eigene Block zählt
	both := "services:\n  web:\n    image: a/b:1.0.0\n  worker:\n    image: a/b:1.0.0\n"
	out, err = svcReplaceImageLine(both, "worker", "a/b:1.0.0", "a/b:1.1.0")
	if err != nil || !strings.Contains(out, "web:\n    image: a/b:1.0.0\n") || !strings.Contains(out, "worker:\n    image: a/b:1.1.0") {
		t.Errorf("zwei Dienste: %v\n%s", err, out)
	}
	// Variable, fehlender Dienst, fehlende Zeile
	v := "services:\n  web:\n    image: a/b:${TAG}\n"
	if _, err := svcReplaceImageLine(v, "web", "a/b:1.0.0", "a/b:1.1.0"); !errors.Is(err, errSvcNoImageLine) {
		t.Errorf("Variable: %v", err)
	}
	if _, err := svcReplaceImageLine(svcTestCompose, "nix", "x", "y"); !errors.Is(err, errSvcNoServiceBlk) {
		t.Errorf("Dienst fehlt: %v", err)
	}
	// Zeilenenden (CRLF) bleiben
	crlf := strings.ReplaceAll(svcTestCompose, "\n", "\r\n")
	out, err = svcReplaceImageLine(crlf, "n8n", "n8nio/n8n:1.70.0", "n8nio/n8n:1.71.2")
	if err != nil || !strings.Contains(out, "n8nio/n8n:1.71.2\r\n") {
		t.Errorf("CRLF: %v", err)
	}
	// unsaubere Eingaben
	if _, err := svcReplaceImageLine(svcTestCompose, "n8n", "n8nio/n8n:1.70.0", "x\ny"); err == nil {
		t.Error("Zeilenumbruch im neuen Wert abweisen")
	}
}

func TestSvcHealthURL(t *testing.T) {
	g := svcService{Script: "grafana", Ref: svcImageRef{"docker.io", "grafana/grafana-oss", "11.2.0"}, C: svcContainer{HostNet: true, EnvPort: 3100}}
	if u := svcHealthURL(g); u != "http://127.0.0.1:3100/grafana/api/health" {
		t.Error(u)
	}
	cs := svcService{Script: "codeserver", Ref: svcImageRef{"docker.io", "codercom/code-server", "4.96.4"},
		C: svcContainer{HostNet: true, Cmd: []string{"--auth", "none", "--bind-addr", "127.0.0.1:8444"}}}
	if u := svcHealthURL(cs); u != "http://127.0.0.1:8444/healthz" {
		t.Error(u)
	}
	n := svcService{Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}, C: svcContainer{Ports: map[int]int{5678: 15678}}}
	if u := svcHealthURL(n); u != "http://127.0.0.1:15678/healthz" {
		t.Error(u)
	}
	if u := svcHealthURL(svcService{Ref: svcImageRef{"docker.io", "foo/bar", "1.0"}}); u != "" {
		t.Error("unbekannt: keine Adresse", u)
	}
}

func TestSvcParseInspectDropsEnv(t *testing.T) {
	js := `[{"Name":"/pdh-grafana","Image":"sha256:aa","State":{"Running":true,"StartedAt":"x"},"RestartCount":0,
	"Config":{"Image":"grafana/grafana-oss:11.2.0","Env":["GF_SECURITY_ADMIN_PASSWORD=geheim","GF_SERVER_HTTP_PORT=3010"],"Cmd":null,"Labels":{"com.docker.compose.project":"p","com.docker.compose.service":"s","com.docker.compose.project.config_files":"/a/b.yml,/a/c.yml"}},
	"HostConfig":{"NetworkMode":"host","RestartPolicy":{"Name":"unless-stopped"}},"Mounts":[{"Type":"volume","Name":"v","Source":"/var/lib/docker/volumes/v/_data","Destination":"/data","RW":true}],
	"NetworkSettings":{"Ports":{"3000/tcp":[{"HostPort":"3010"}]}}}]`
	cs, err := svcParseInspect([]byte(js))
	if err != nil || len(cs) != 1 {
		t.Fatal(err)
	}
	c := cs[0]
	if c.Name != "pdh-grafana" || !c.HostNet || c.EnvPort != 3010 || len(c.ConfigFiles) != 2 || c.Ports[3000] != 3010 || len(c.Mounts) != 1 {
		t.Errorf("%+v", c)
	}
	if strings.Contains(strings.Join(c.Cmd, " "), "geheim") {
		t.Error("kein Geheimnis")
	}
	if _, err := svcParseInspect([]byte("kaputt")); err == nil || strings.Contains(err.Error(), "kaputt") {
		t.Error("Fehlertext ohne Inhalt")
	}
}

func TestSvcParseOllama(t *testing.T) {
	o := svcParseOllama("loaded|/usr/local/bin/ollama|active\nWarning: could not connect to a running Ollama instance\nollama version is 0.5.7\n")
	if !o.Present || !o.Active || o.Prefix != "/usr/local" || o.Version != "0.5.7" {
		t.Errorf("%+v", o)
	}
	if svcParseOllama("not-found||inactive\n").Present {
		t.Error("ohne Einheit nicht vorhanden")
	}
	if o := svcParseOllama("loaded|/opt/x/bin/ollama|active\nollama version is 0.5.7"); o.Prefix != "" {
		t.Error("fremder Ort: kein Prefix")
	}
}

func TestSvcBackupable(t *testing.T) {
	if ok, _ := svcBackupable(svcMount{Type: "volume", Source: "/var/lib/docker/volumes/x/_data", RW: true}, ""); !ok {
		t.Error("Volume wird gesichert")
	}
	if ok, _ := svcBackupable(svcMount{Type: "bind", Source: "/home/pdh/pdh", Dest: "/workspace/pdh", RW: true}, "/home/pdh/pdh"); ok {
		t.Error("das Repository wird nie gesichert")
	}
	if ok, _ := svcBackupable(svcMount{Type: "bind", Source: "/etc/x", Dest: "/c", RW: false}, ""); ok {
		t.Error("nur lesbare Einhängungen nicht")
	}
	if ok, note := svcBackupable(svcMount{Type: "bind", Source: "/var", Dest: "/v", RW: true}, ""); ok || note == "" {
		t.Error("/var zu groß, mit Hinweis")
	}
}

// ── Aufträge ──────────────────────────────────────────────────────────────

func svcSetup(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeSrc, *time.Time) {
	a, f, src, now := newSvcAgent(t)
	f.addCompose("pdh-admin-n8n", "n8n", "n8nio/n8n:1.70.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0", Updated: now.Add(-5 * 24 * time.Hour)}, {Name: "2.0.0", Updated: now.Add(-9 * 24 * time.Hour)}, {Name: "1.72.0-rc1"}}
	return a, f, src, now
}

func svcView1(t *testing.T, a *updateAgent, key string) svcItemView {
	t.Helper()
	r := a.svcBuildStatus(context.Background(), false)
	for _, it := range r.Items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("Dienst %s fehlt: %+v", key, r)
	return svcItemView{}
}

func TestSvcDetectAndStatus(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	// weitere Container: PDH-eigener, Nextcloud, kurzlebiger, fremder
	f.cs["pdh-app"] = &svcContainer{Name: "pdh-app", Image: "pdh-server:local", Running: true, Project: "pdh-server", RestartPolicy: "always"}
	f.cs["nextcloud-app"] = &svcContainer{Name: "nextcloud-app", Image: "nextcloud:29", Running: true, RestartPolicy: "always"}
	f.cs["tmp"] = &svcContainer{Name: "tmp", Image: "busybox:1.36", Running: false, RestartPolicy: "no"}
	f.cs["pdh-update-job"] = &svcContainer{Name: "pdh-update-job", Image: "pdh-updater:local", Running: true}
	f.cs["whoami"] = &svcContainer{Name: "whoami", Image: "traefik/whoami:v1.10.1", Running: true, RestartPolicy: "always"}
	r := a.svcBuildStatus(context.Background(), false)
	keys := map[string]svcItemView{}
	for _, it := range r.Items {
		keys[it.Key] = it
	}
	if len(keys) != 2 || keys["pdh-admin-n8n"].Art != svcArtCompose || keys["whoami"].Art != svcArtReportOn || keys["whoami"].State != svcStMelden {
		t.Errorf("Erkennung: %+v", keys)
	}
	if keys["whoami"].Reason == "" {
		t.Error("nur-melden braucht einen Grund")
	}
}

func TestSvcDetectNewContainerAfterTTL(t *testing.T) {
	a, f, _, now := svcSetup(t)
	svcView1(t, a, "pdh-admin-n8n")
	f.cs["pdh-admin-pgadmin"] = &svcContainer{Name: "pdh-admin-pgadmin", Image: "dpage/pgadmin4:8.12", Running: true, RestartPolicy: "always",
		Project: "admin", Service: "pgadmin", WorkingDir: "/srv/admin", ConfigFiles: []string{"/srv/admin/docker-compose.yml"}}
	f.files["/srv/admin/docker-compose.yml"] = append(f.files["/srv/admin/docker-compose.yml"], []byte("  pgadmin:\n    image: dpage/pgadmin4:8.12\n")...)
	*now = now.Add(time.Minute)
	it := svcView1(t, a, "pdh-admin-pgadmin")
	if it.Art != svcArtCompose || it.Auto {
		t.Errorf("neu erkannt, Automatik aus: %+v", it)
	}
}

func TestSvcCheckAndNewer(t *testing.T) {
	a, _, src, now := svcSetup(t)
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it := svcView1(t, a, "pdh-admin-n8n")
	if it.Latest != "2.0.0" || !it.Major || it.AutoTarget != "1.71.0" || it.State != svcStNeu || it.Target != "2.0.0" {
		t.Errorf("Stand: %+v", it)
	}
	if it.Waiting || it.Auto {
		t.Errorf("1.71.0 ist 5 Tage alt, Schalter aus: %+v", it)
	}
	// Mindestabstand des Knopfes
	n := src.calls
	if note, _ := a.svcCheck(context.Background(), true); note == "" || src.calls != n {
		t.Error("Knopf zweimal hintereinander fragt nicht noch einmal")
	}
	*now = now.Add(2 * time.Minute)
	// ohne Internet: Fehler im Eintrag, letztes Ergebnis bleibt
	src.err = errors.New("Kein Zugriff auf die Registry (Internet?)")
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it = svcView1(t, a, "pdh-admin-n8n")
	if it.CheckErr == "" || it.Latest != "2.0.0" {
		t.Errorf("Fehler merken, Ergebnis behalten: %+v", it)
	}
}

func TestSvcMovingTagDigest(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("pdh-admin-pgadmin", "n8n", "n8nio/n8n:latest")
	f.localDig = "sha256:aaaaaaaaaaaaaaaaaaaa"
	src.digests["n8nio/n8n:latest"] = "sha256:bbbbbbbbbbbbbbbbbbbb"
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "pdh-admin-pgadmin")
	if !it.Moving || it.Target != "digest:bbbbbbbbbbbb" || it.State != svcStNeu || !strings.Contains(it.Latest, "latest") {
		t.Errorf("beweglicher Tag: %+v", it)
	}
	f.localDig = "sha256:bbbbbbbbbbbbbbbbbbbb"
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "pdh-admin-pgadmin"); it.State != svcStAktuell {
		t.Errorf("gleicher Digest = aktuell: %+v", it)
	}
}

func svcStart(t *testing.T, a *updateAgent, req svcStartReq) (svcJob, error) {
	t.Helper()
	if req.Source == "" {
		req.Source = srcButton
	}
	return a.svcStart(context.Background(), req)
}

// svcStartForce fragt erst, nimmt das Token der Rückfrage und bestätigt damit.
func svcStartForce(t *testing.T, a *updateAgent, req svcStartReq) (svcJob, error) {
	t.Helper()
	j, err := svcStart(t, a, req)
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) {
		return j, err
	}
	req.Force, req.Token = true, nc.Token
	return svcStart(t, a, req)
}

func TestSvcUpdateComposeOK(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	j, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0", By: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Outcome != svcOutOK {
		t.Fatalf("Ausgang %q: %s", j.Outcome, j.Result)
	}
	if got := string(f.files["/srv/admin/docker-compose.yml"]); !strings.Contains(got, "n8nio/n8n:1.71.0") || strings.Contains(got, "1.70.0") {
		t.Errorf("Compose-Datei: %s", got)
	}
	// Reihenfolge: Pull, Stop, Backup, WriteFile (compose.bak, Datei), ComposeUp
	order := strings.Join(f.calls, "|")
	for _, want := range []string{"Pull n8nio/n8n@sha256:aaaa", "Stop pdh-admin-n8n", "Backup /var/lib/pdh/svc-backup/pdh-admin-n8n/", "ComposeUp pdh-admin-n8n"} {
		if !strings.Contains(order, want) {
			t.Errorf("fehlt %q in %s", want, order)
		}
	}
	if strings.Index(order, "Pull") > strings.Index(order, "Stop") || strings.Index(order, "Backup") > strings.Index(order, "ComposeUp") {
		t.Errorf("Reihenfolge: %s", order)
	}
	_, st := a.svcSnapshot()
	e := st.Services["pdh-admin-n8n"]
	if e.Previous == nil || e.Previous.Version != "1.70.0" || e.Previous.File == "" || e.LastRun == nil || !e.LastRun.OK {
		t.Errorf("Zustand: %+v", e)
	}
	// Sperre frei
	if h := a.lockHolder(); h != "" {
		t.Errorf("Sperre noch belegt: %s", h)
	}
	// Karte zeigt „Zurück“
	it := svcView1(t, a, "pdh-admin-n8n")
	if it.Previous != "1.70.0" {
		t.Errorf("Zurück-Ziel: %+v", it)
	}
}

func TestSvcUpdateHealthFailsReverts(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.badImage = "1.71.0"
	_, _ = a.svcCheck(context.Background(), true)
	j, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0", By: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Outcome != svcOutBack {
		t.Fatalf("Ausgang %q: %s", j.Outcome, j.Result)
	}
	if got := string(f.files["/srv/admin/docker-compose.yml"]); !strings.Contains(got, "n8nio/n8n:1.70.0") || strings.Contains(got, "1.71.0") {
		t.Errorf("Compose-Datei muss zurück: %s", got)
	}
	if f.called("Restore ") != 1 || f.called("ComposeUp") != 2 {
		t.Errorf("Rückfall: %v", f.calls)
	}
	_, st := a.svcSnapshot()
	e := st.Services["pdh-admin-n8n"]
	if len(e.Failed) != 1 || e.Failed[0].Version != "1.71.0" || e.Previous != nil {
		t.Errorf("gescheiterte Version vermerken: %+v", e)
	}
	if h := a.lockHolder(); h != "" {
		t.Errorf("Sperre: %s", h)
	}
}

func TestSvcRevertFailsIsBroken(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.badImage = "1.71.0"
	f.failOn["Restore"] = errors.New("tar kaputt")
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0", By: "Test"})
	if j.Outcome != svcOutBroken || !strings.Contains(j.Result, "Rückfall") {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
	r := a.svcBuildStatus(context.Background(), false)
	_ = r
}

func TestSvcBackupFailsNothingChanged(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.failOn["Backup"] = errors.New("kein Platz")
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0", By: "Test"})
	if j.Outcome != svcOutFailed {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
	if got := string(f.files["/srv/admin/docker-compose.yml"]); !strings.Contains(got, "1.70.0") {
		t.Error("Datei darf sich nicht ändern")
	}
	if f.called("Start pdh-admin-n8n") != 1 || !f.cs["pdh-admin-n8n"].Running {
		t.Error("Dienst wieder starten")
	}
	if f.called("ComposeUp") != 0 {
		t.Error("nichts austauschen")
	}
}

func TestSvcPullFailsBeforeStop(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.failOn["Pull"] = errors.New("nicht ziehbar")
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0", By: "Test"})
	if j.Outcome != svcOutFailed || f.called("Stop") != 0 {
		t.Fatalf("%q %v", j.Outcome, f.calls)
	}
}

func TestSvcMajorNeedsConfirm(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "2.0.0", By: "Test"})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "Hauptversion") {
		t.Fatalf("Rückfrage erwartet: %v", err)
	}
	if f.called("Stop") != 0 {
		t.Error("vor der Bestätigung nichts tun")
	}
	j, err := svcStartForce(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "2.0.0", By: "Test"})
	if err != nil || j.Outcome != svcOutOK {
		t.Fatalf("%v %q", err, j.Outcome)
	}
}

func TestSvcWrongTargetAndUnknown(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "9.9.9"}); !errors.Is(err, errSvcTarget) {
		t.Errorf("fremde Version: %v", err)
	}
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "gibt-es-nicht"}); err == nil {
		t.Error("unbekannter Dienst")
	}
}

func TestSvcLockBusy(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	rel, _ := a.lockTryExclusive(lockOS)
	defer rel()
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"})
	var lb *lockBusyError
	if !errors.As(err, &lb) {
		t.Fatalf("Sperre erwartet: %v", err)
	}
}

func TestSvcOneJobAtATime(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	a.svcPutJob(svcJob{ID: "x", Kind: svcKindUpdate, Service: "pdh-admin-n8n", Step: svcStepSwap})
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"}); !errors.Is(err, errSvcRunning) {
		t.Errorf("zweiter Auftrag: %v", err)
	}
}

func TestSvcDockerAndClusterRefused(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	a.mode = "docker"
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"}); err == nil {
		t.Error("Docker-Betrieb: kein Update")
	}
	if r := a.svcBuildStatus(context.Background(), false); !r.Docker || r.Available {
		t.Errorf("Status im Docker-Betrieb: %+v", r)
	}
}

func TestSvcRollback(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	// ohne Bestätigung fragt der Agent (Daten gehen verloren)
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-admin-n8n", Version: "1.70.0"})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "verloren") {
		t.Fatalf("Rückfrage: %v", err)
	}
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-admin-n8n", Version: "1.69.0", Force: true}); !errors.Is(err, errSvcTarget) {
		t.Errorf("anderes Ziel: %v", err)
	}
	j, err := svcStartForce(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-admin-n8n", Version: "1.70.0"})
	if err != nil || j.Outcome != svcOutRollback {
		t.Fatalf("%v %q %s", err, j.Outcome, j.Result)
	}
	if got := string(f.files["/srv/admin/docker-compose.yml"]); !strings.Contains(got, "n8nio/n8n:1.70.0") {
		t.Errorf("Datei: %s", got)
	}
	_, st := a.svcSnapshot()
	e := st.Services["pdh-admin-n8n"]
	if e.Previous != nil || len(e.Failed) != 1 || e.Failed[0].Version != "1.71.0" {
		t.Errorf("Zurück: 1.71.0 darf die Automatik nicht erneut einspielen: %+v", e)
	}
}

func TestSvcRollbackWithoutPrevious(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindRollback, Service: "pdh-admin-n8n", Version: "1.70.0", Force: true})
	if !errors.Is(err, errSvcNoPrev) {
		t.Errorf("%v", err)
	}
}

func TestSvcMovingTagUpdateAndRevert(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("pdh-admin-n8n", "n8n", "n8nio/n8n:latest")
	f.localDig = "sha256:aaaaaaaaaaaaaaaaaaaa"
	src.digests["n8nio/n8n:latest"] = "sha256:bbbbbbbbbbbbbbbbbbbb"
	f.badUps = 1
	_, _ = a.svcCheck(context.Background(), true)
	j, err := svcStartForce(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "digest:bbbbbbbbbbbb"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Outcome != svcOutBack {
		t.Fatalf("%q %s", j.Outcome, j.Result)
	}
	if f.called("TagImage pdh-svc-keep/pdh-admin-n8n:prev n8nio/n8n:latest") != 1 {
		t.Errorf("alter Stand wieder auf den Tag legen: %v", f.calls)
	}
	if strings.Contains(strings.Join(f.calls, "|"), "WriteFile /srv/admin/docker-compose.yml") {
		t.Error("beweglicher Tag: die Compose-Datei bleibt unangetastet")
	}
}

func TestSvcScriptGrafana(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0", ImageID: "sha256:g", Running: true, HostNet: true, EnvPort: 3000, RestartPolicy: "unless-stopped",
		Mounts: []svcMount{{Type: "volume", Name: "pdh_grafana", Source: "/var/lib/docker/volumes/pdh_grafana/_data", Dest: "/var/lib/grafana", RW: true}}}
	src.tags["grafana/grafana-oss"] = []svcTag{{Name: "11.2.0"}, {Name: "11.3.1", Updated: now.Add(-4 * 24 * time.Hour)}}
	f.httpBody["http://127.0.0.1:3000/grafana/api/health"] = `{"version":"11.2.0"}`
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "pdh-grafana")
	if it.Art != svcArtScript || !it.Auto || it.ProgVersion != "11.2.0" || it.Target != "11.3.1" {
		t.Fatalf("Grafana: %+v", it)
	}
	j, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-grafana", Version: "11.3.1", By: "Test"})
	if err != nil || j.Outcome != svcOutOK {
		t.Fatalf("%v %q %s", err, j.Outcome, j.Result)
	}
	if f.called("RunScript install-grafana.sh grafana/grafana-oss:11.3.1") != 1 {
		t.Errorf("Skript mit neuer Version: %v", f.calls)
	}
}

func TestSvcScriptFailsReverts(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0", ImageID: "sha256:g", Running: true, HostNet: true, EnvPort: 3000, RestartPolicy: "unless-stopped"}
	src.tags["grafana/grafana-oss"] = []svcTag{{Name: "11.2.0"}, {Name: "11.3.1", Updated: now.Add(-4 * 24 * time.Hour)}}
	f.badImage = "11.3.1"
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-grafana", Version: "11.3.1"})
	if j.Outcome != svcOutBack || f.called("RunScript install-grafana.sh grafana/grafana-oss:11.2.0") != 1 {
		t.Fatalf("%q %v", j.Outcome, f.calls)
	}
}

func TestSvcCodeServer(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.cs["pdh-codeserver"] = &svcContainer{Name: "pdh-codeserver", Image: "pdh-codeserver:local", ImageID: "sha256:old", Running: true, HostNet: true, RestartPolicy: "unless-stopped",
		Cmd:    []string{"--bind-addr", "127.0.0.1:8443"},
		Mounts: []svcMount{{Type: "bind", Source: "/home/pdh/pdh", Dest: "/workspace/pdh", RW: true}, {Type: "volume", Name: "pdh_codeserver", Source: "/var/lib/docker/volumes/pdh_codeserver/_data", Dest: "/data", RW: true}}}
	f.exec["pdh-codeserver"] = "4.96.4 abc123 with Code 1.96.4\n"
	src.tags["codercom/code-server"] = []svcTag{{Name: "4.96.4"}, {Name: "4.97.2", Updated: now.Add(-6 * 24 * time.Hour)}}
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "pdh-codeserver")
	if it.Installed != "4.96.4" || it.Target != "4.97.2" || it.Art != svcArtScript {
		t.Fatalf("code-server: %+v", it)
	}
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-codeserver", Version: "4.97.2"})
	if j.Outcome != svcOutOK || f.called("RunScript install-code-server.sh 4.97.2") != 1 {
		t.Fatalf("%q %s %v", j.Outcome, j.Result, f.calls)
	}
}

func TestSvcOllamaBinary(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true, Prefix: "/usr/local", Version: "0.5.7"}
	f.ollamaVer, f.origVer, f.installVer = "0.5.7", "0.5.7", "0.6.1"
	src.releases = []svcRelease{{Version: "0.5.7", URL: "u", SHA256: "x", Name: "ollama-linux-amd64.tgz"},
		{Version: "0.6.1", URL: "https://github.com/ollama/ollama/releases/download/v0.6.1/ollama-linux-amd64.tgz", SHA256: strings.Repeat("a", 64), Name: "ollama-linux-amd64.tgz", Published: now.Add(-4 * 24 * time.Hour)}}
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "ollama")
	if it.Art != svcArtBinary || it.Target != "0.6.1" || it.State != svcStNeu {
		t.Fatalf("Ollama: %+v", it)
	}
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "ollama", Version: "0.6.1"})
	if j.Outcome != svcOutOK || f.called("OllamaInstall") != 1 || f.called("OllamaBackup") != 1 {
		t.Fatalf("%q %s %v", j.Outcome, j.Result, f.calls)
	}
}

func TestSvcOllamaRevert(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true, Prefix: "/usr/local", Version: "0.5.7"}
	f.ollamaVer, f.origVer, f.installVer, f.failInstall = "0.5.7", "0.5.7", "0.6.1", true
	src.releases = []svcRelease{{Version: "0.6.1", URL: "https://github.com/x", SHA256: strings.Repeat("a", 64), Name: "ollama-linux-amd64.tgz", Published: now.Add(-4 * 24 * time.Hour)}}
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "ollama", Version: "0.6.1"})
	if j.Outcome != svcOutBack || f.called("OllamaRestore") != 1 {
		t.Fatalf("%q %s %v", j.Outcome, j.Result, f.calls)
	}
}

func TestSvcOllamaDownloadFails(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true, Prefix: "/usr/local", Version: "0.5.7"}
	src.releases = []svcRelease{{Version: "0.6.1", URL: "https://github.com/x", SHA256: strings.Repeat("a", 64), Name: "ollama-linux-amd64.tgz", Published: now.Add(-4 * 24 * time.Hour)}}
	src.dlErr = errors.New("Die Prüfsumme der geladenen Datei stimmt nicht")
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "ollama", Version: "0.6.1"})
	if j.Outcome != svcOutFailed || f.called("Systemctl stop") != 0 {
		t.Fatalf("%q %v", j.Outcome, f.calls)
	}
}

func TestSvcOllamaAsContainerIsDocker(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true, Prefix: "/usr/local", Version: "0.5.7"}
	f.cs["ollama"] = &svcContainer{Name: "ollama", Image: "ollama/ollama:0.5.7", Running: true, RestartPolicy: "always"}
	r := a.svcBuildStatus(context.Background(), false)
	if len(r.Items) != 1 || r.Items[0].Art == svcArtBinary {
		t.Errorf("Ollama als Container gilt als Docker-Art: %+v", r.Items)
	}
}

func TestSvcDiskSpace(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.freeBytes = 100 << 20
	_, _ = a.svcCheck(context.Background(), true)
	if _, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"}); err == nil || !strings.Contains(err.Error(), "Platz") {
		t.Errorf("zu wenig Platz: %v", err)
	}
}

// ── Automatik ─────────────────────────────────────────────────────────────

func TestSvcAutoSwitchAndKarenz(t *testing.T) {
	a, f, src, now := svcSetup(t)
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0", Updated: now.Add(-2 * 24 * time.Hour)}}
	_, _ = a.svcCheck(context.Background(), true)
	// Schalter aus (neu erkannter Container): nichts
	if res := a.svcWindowRun(context.Background(), a.now().Add(3*time.Hour)); res != "" || f.called("ComposeUp") != 0 {
		t.Fatalf("Schalter aus: %q", res)
	}
	a.svcStateUpdate(func(s *svcState) { e := a.svcEntryOf(s, "pdh-admin-n8n"); e.Auto, e.AutoSet = true, true })
	// Schalter an, aber erst 2 Tage alt: nichts
	if res := a.svcWindowRun(context.Background(), a.now().Add(3*time.Hour)); res != "" || f.called("ComposeUp") != 0 {
		t.Fatalf("Karenz: %q", res)
	}
	if it := svcView1(t, a, "pdh-admin-n8n"); !it.Waiting || !it.Auto {
		t.Errorf("Karte zeigt Wartezeit: %+v", it)
	}
	// 1 Tag später (genau 3 Tage): einspielen
	*now = now.Add(24 * time.Hour)
	a.svc.checkAt = time.Time{}
	res := a.svcWindowRun(context.Background(), a.now().Add(3*time.Hour))
	if !strings.Contains(res, "ok") || f.called("ComposeUp") != 1 {
		t.Fatalf("Automatik: %q %v", res, f.calls)
	}
}

func TestSvcAutoNeverMajorNorFailed(t *testing.T) {
	a, f, src, now := svcSetup(t)
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "2.0.0", Updated: now.Add(-30 * 24 * time.Hour)}}
	a.svcStateUpdate(func(s *svcState) { e := a.svcEntryOf(s, "pdh-admin-n8n"); e.Auto, e.AutoSet = true, true })
	_, _ = a.svcCheck(context.Background(), true)
	if res := a.svcWindowRun(context.Background(), a.now().Add(3*time.Hour)); res != "" || f.called("Stop") != 0 {
		t.Fatalf("Hauptversion nur per Knopf: %q", res)
	}
	// Nebenversion, aber schon einmal gescheitert: nie von selbst wieder
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0", Updated: now.Add(-30 * 24 * time.Hour)}}
	a.svcStateUpdate(func(s *svcState) { svcMarkFailed(a.svcEntryOf(s, "pdh-admin-n8n"), "1.71.0", "Test", *now) })
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	if res := a.svcWindowRun(context.Background(), a.now().Add(3*time.Hour)); res != "" || f.called("Stop") != 0 {
		t.Fatalf("gescheiterte Version: %q", res)
	}
	// der Knopf darf (mit Rückfrage)
	_, err := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "gescheitert") {
		t.Errorf("Knopf: Rückfrage erwartet: %v", err)
	}
}

func TestSvcAutoDefaultsOnForScriptServices(t *testing.T) {
	if !svcAutoOn(nil, svcArtScript) || svcAutoOn(nil, svcArtCompose) || svcAutoOn(&svcEntry{AutoSet: true, Auto: false}, svcArtScript) {
		t.Error("Vorgabe: an nur für vom PDH installierte Dienste, ausdrückliche Wahl gilt")
	}
}

func TestSvcAutoSkipsWhenLockBusy(t *testing.T) {
	a, f, src, now := svcSetup(t)
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0", Updated: now.Add(-9 * 24 * time.Hour)}}
	a.svcStateUpdate(func(s *svcState) { e := a.svcEntryOf(s, "pdh-admin-n8n"); e.Auto, e.AutoSet = true, true })
	rel, _ := a.lockTryExclusive(lockPDH)
	defer rel()
	_, _ = a.svcCheck(context.Background(), true)
	if res := a.svcWindowRun(context.Background(), a.now().Add(3*time.Hour)); res != "" || f.called("Stop") != 0 {
		t.Errorf("Sperre belegt: %q", res)
	}
}

func TestSvcLoadOpenJobBecomesUnclear(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	a.svcPutJob(svcJob{ID: "j1", Kind: svcKindUpdate, Service: "pdh-admin-n8n", From: "1.70.0", To: "1.71.0", Step: svcStepSwap, Backup: "/var/lib/pdh/svc-backup/x"})
	b := &updateAgent{mode: "systemd"}
	b.clock = a.clock
	b.svcLoad()
	j, st := b.svcSnapshot()
	if j.open() || j.Outcome != svcOutUnclear || st.Services["pdh-admin-n8n"].LastRun.Outcome != svcOutUnclear {
		t.Errorf("%+v", j)
	}
}

func TestSvcNoSecretsInResult(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.files["/srv/admin/docker-compose.yml"] = []byte(svcTestCompose + "    environment:\n      PASSWORD: sehr-geheim\n")
	f.failOn["Backup"] = errors.New("tar: Fehler")
	_, _ = a.svcCheck(context.Background(), true)
	j, _ := svcStart(t, a, svcStartReq{Kind: svcKindUpdate, Service: "pdh-admin-n8n", Version: "1.71.0"})
	st := a.svcBuildStatus(context.Background(), false)
	all := j.Result + " " + st.Reason
	for _, it := range st.Items {
		all += it.Reason + it.Installed
		if it.LastRun != nil {
			all += it.LastRun.Message
		}
	}
	if strings.Contains(all, "sehr-geheim") {
		t.Error("Inhalt der Compose-Datei in der Antwort")
	}
}
