package main

import (
	"strings"
	"testing"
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

