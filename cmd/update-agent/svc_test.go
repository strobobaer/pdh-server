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
	if it.Art != svcArtCompose {
		t.Errorf("neu erkannt: %+v", it)
	}
}

func TestSvcCheckAndNewer(t *testing.T) {
	a, _, src, now := svcSetup(t)
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it := svcView1(t, a, "pdh-admin-n8n")
	if it.Latest != "2.0.0" || !it.Major || it.State != svcStHaupt || it.Target != "2.0.0" {
		t.Errorf("Stand: %+v", it)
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

