package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSvcParseOllama(t *testing.T) {
	o := svcParseOllama("loaded|/usr/local/bin/ollama|active\nHOME=/usr/share/ollama OLLAMA_HOST=127.0.0.1:11500 PATH=/usr/bin\n")
	if !o.Present || !o.Active || o.Version != "" || o.Port != 11500 {
		t.Errorf("%+v", o)
	}
	if svcParseOllama("not-found||inactive\n").Present {
		t.Error("ohne Einheit nicht vorhanden")
	}
	if svcParseOllama("loaded|/usr/bin/anderes|active\n").Present {
		t.Error("ein Programm, das nicht ollama heißt, zählt nicht")
	}
	for in, want := range map[string]int{"OLLAMA_HOST=0.0.0.0": 0, "OLLAMA_HOST=:11600": 11600, "OLLAMA_HOST=\"http://127.0.0.1:11700\"": 11700, "OLLAMA_HOST=[::]:11800": 11800,
		"X=1": 0, "OLLAMA_HOST=127.0.0.1:99999": 0, "OLLAMA_HOST=11900": 11900} {
		if got := svcOllamaPort(in); got != want {
			t.Errorf("%q: %d, erwartet %d", in, got, want)
		}
	}
}

// Die Version von Ollama kommt nur von der laufenden Instanz (HTTP) – das Programm wird nie gestartet; eine Instanz
// auf anderem Port wird dort gefragt; ohne Antwort „Prüfung fehlgeschlagen“, nie „aktuell“.
func TestSvcOllamaVersionFromInstanceOnly(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true, Port: 11500}
	f.httpBody["http://127.0.0.1:11500/api/version"] = `{"version":"0.5.7"}`
	src.releases = []svcRelease{{Version: "0.5.7", SHA256: strings.Repeat("c", 64)}}
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "ollama")
	if it.Installed != "0.5.7" || it.State != svcStAktuell {
		t.Errorf("Instanz auf Port 11500: %+v", it)
	}
	// keine Antwort der Instanz
	delete(f.httpBody, "http://127.0.0.1:11500/api/version")
	a.svc.statAt = time.Time{}
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	it = svcView1(t, a, "ollama")
	if it.State != svcStFehler || it.Installed != "" {
		t.Errorf("ohne Antwort: %+v", it)
	}
	// angehaltene Einheit: kein Abruf
	f.ollama = svcOllama{Present: true, Active: false}
	a.svc.statAt = time.Time{}
	if it := svcView1(t, a, "ollama"); it.State == svcStAktuell || it.Installed != "" {
		t.Errorf("angehalten: %+v", it)
	}
}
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
	if len(keys) != 2 || keys["pdh-admin-n8n"].Art != svcArtCompose || keys["whoami"].Art != svcArtReportOn {
		t.Errorf("Erkennung: %+v", keys)
	}
	if keys["whoami"].Reason == "" {
		t.Error("nur-melden braucht einen Grund")
	}
	if keys["whoami"].State == svcStAktuell {
		t.Error("ungeprüft ist nicht aktuell")
	}
}

func TestSvcCheckAndNewer(t *testing.T) {
	a, _, src, now := svcSetup(t)
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it := svcView1(t, a, "pdh-admin-n8n")
	if it.Latest != "2.0.0" || !it.Major || it.State != svcStHaupt || it.Target != "2.0.0" || len(it.Steps) == 0 {
		t.Errorf("Stand: %+v", it)
	}
	r := a.svcBuildStatus(context.Background(), false)
	if r.Newer != 1 || len(r.Pending) != 1 {
		t.Errorf("Zähler: %+v", r)
	}
	n := src.calls
	if note, _ := a.svcCheck(context.Background(), true); note == "" || src.calls != n {
		t.Error("Knopf zweimal hintereinander fragt nicht noch einmal")
	}
	*now = now.Add(2 * time.Minute)
	src.err = errors.New("Kein Zugriff auf die Registry (Internet?)")
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it = svcView1(t, a, "pdh-admin-n8n")
	if it.CheckErr == "" || it.Latest != "2.0.0" {
		t.Errorf("Fehler merken, Ergebnis behalten: %+v", it)
	}
}

// Kann die Abfrage nichts lesen, steht „Prüfung fehlgeschlagen“ – nie „aktuell“.
func TestSvcCheckFailedIsNotCurrent(t *testing.T) {
	for name, setup := range map[string]func(*svcFakeSrc){
		"Fehler":       func(s *svcFakeSrc) { s.err = errors.New("x") },
		"keine Tags":   func(s *svcFakeSrc) { s.tags = map[string][]svcTag{} },
	} {
		a, _, src, _ := svcSetup(t)
		setup(src)
		_, _ = a.svcCheck(context.Background(), true)
		it := svcView1(t, a, "pdh-admin-n8n")
		if it.State != svcStFehler || it.CheckErr == "" {
			t.Errorf("%s: %+v", name, it)
		}
	}
	// Ollama ohne lesbare Veröffentlichung
	a, f, src, _ := newSvcAgent(t)
	f.ollama = svcOllama{Present: true, Active: true}
	f.ollamaV = "0.5.7"
	src.releases = nil
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "ollama"); it.State != svcStFehler {
		t.Errorf("Ollama ohne Veröffentlichungen: %+v", it)
	}
	// kein Ergebnis wegen fehlender Prüfsumme: Veröffentlichung mit ungültiger Prüfsumme zählt nicht
	src.releases = []svcRelease{{Version: "0.6.1", SHA256: "xyz"}}
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "ollama"); it.Target != "" {
		t.Errorf("Prüfsumme muss 64 Hexzeichen haben: %+v", it)
	}
	src.releases = []svcRelease{{Version: "0.6.1", SHA256: strings.Repeat("c", 64)}}
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "ollama")
	if it.Target != "0.6.1" || it.State != svcStNeu || len(it.Steps) != 2 || !strings.Contains(it.Steps[0].Cmd, "OLLAMA_VERSION='0.6.1'") {
		t.Errorf("Ollama: %+v", it)
	}
}

// Beweglicher Tag: verglichen wird mit dem Image, das läuft (seine ID), nicht mit dem lokalen Namen.
func TestSvcMovingTagUsesRunningImage(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("pdh-admin-pgadmin", "n8n", "n8nio/n8n:latest")
	f.localDig = "sha256:aaaaaaaaaaaaaaaaaaaa"
	src.digests["n8nio/n8n:latest"] = "sha256:bbbbbbbbbbbbbbbbbbbb"
	_, _ = a.svcCheck(context.Background(), true)
	if len(f.dlist) != 1 || f.dlist[0] != svcTID("1") {
		t.Errorf("LocalDigest muss mit der ID des laufenden Images gefragt werden: %v", f.dlist)
	}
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
	// Läuft inzwischen ein anderes Image, ist das Ergebnis veraltet
	f.cs["pdh-admin-pgadmin"].ImageID = svcTID("2")
	a.svc.statAt = time.Time{}
	if it := svcView1(t, a, "pdh-admin-pgadmin"); it.State != svcStUngeprueft {
		t.Errorf("anderes Image = ungeprüft: %+v", it)
	}
	// Digest des laufenden Images nicht bestimmbar: Fehler, kein „aktuell“
	f.localDig = ""
	a.svc.checkAt = time.Time{}
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "pdh-admin-pgadmin"); it.State != svcStFehler {
		t.Errorf("ohne lokalen Digest: %+v", it)
	}
}

// Jedes erkannte Update zählt, auch bei „nur Anzeige“.
func TestSvcPendingCountsReportOnly(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.cs["whoami"] = &svcContainer{Name: "whoami", Image: "traefik/whoami:v1.10.1", ImageID: svcTID("1"), Running: true, RestartPolicy: "always"}
	src.tags["traefik/whoami"] = []svcTag{{Name: "v1.10.1"}, {Name: "v1.11.0"}}
	_, _ = a.svcCheck(context.Background(), true)
	r := a.svcBuildStatus(context.Background(), false)
	if r.Newer != 1 || len(r.Pending) != 1 || r.Pending[0] != "whoami" {
		t.Errorf("%+v", r)
	}
	if it := r.Items[0]; it.Art != svcArtReportOn || len(it.Steps) == 0 || !strings.Contains(it.Steps[0].Cmd, "docker pull -- 'traefik/whoami:v1.11.0'") {
		t.Errorf("%+v", it)
	}
}

// Roh-Ausgaben und Config.Cmd gehen nie nach außen.
func TestSvcNoRawOutputInStatus(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.cs["pdh-codeserver"] = &svcContainer{Name: "pdh-codeserver", Image: "pdh-codeserver:local", ImageID: svcTID("5"), Running: true, HostNet: true,
		Cmd: []string{"--auth", "none", "--bind-addr", "127.0.0.1:8444", "--password=GEHEIM123"}, RestartPolicy: "always"}
	f.labels[svcTID("5")] = "4.96.4"
	src.tags["codercom/code-server"] = []svcTag{{Name: "4.96.4"}, {Name: "4.99.0"}}
	_, _ = a.svcCheck(context.Background(), true)
	r := a.svcBuildStatus(context.Background(), false)
	js := strings.Join([]string{r.Err, r.Reason}, "")
	for _, it := range r.Items {
		js += it.Title + it.Reason + it.Image + it.Installed + it.ProgVersion + it.Latest + it.Target + it.CheckErr
		for _, s := range it.Steps {
			js += s.Cmd + s.Text + s.Label
		}
	}
	if strings.Contains(js, "GEHEIM123") || strings.Contains(js, "abc with") {
		t.Errorf("Rohausgabe in der Meldung: %s", js)
	}
}

func TestSvcPublicIPRanges(t *testing.T) {
	for _, s := range []string{"10.0.0.1", "127.0.0.1", "169.254.1.1", "100.64.0.1", "100.127.255.254", "198.18.0.1", "198.19.255.255", "192.0.0.8", "240.0.0.1", "255.255.255.254",
		"64:ff9b::1", "64:ff9b::808:808", "64:ff9b:1::1", "::1", "fe80::1", "fd00::1", "::ffff:100.64.0.1"} {
		if svcPublicIP(net.ParseIP(s)) {
			t.Errorf("%s darf kein Ziel sein", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "140.82.121.6", "100.63.255.255", "100.128.0.1", "198.17.0.1", "198.20.0.1", "2606:4700::1111"} {
		if !svcPublicIP(net.ParseIP(s)) {
			t.Errorf("%s ist öffentlich", s)
		}
	}
}

type svcRT func(*http.Request) (*http.Response, error)

func (f svcRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Die Prüfsummendatei darf über github.com und die beiden Auslieferungshosts von GitHub kommen – auch über
// release-assets.githubusercontent.com (ohne Sondererlaubnis); andere Hosts nicht.
func TestSvcReleaseSumHosts(t *testing.T) {
	sum := strings.Repeat("d", 64)
	mk := func(next string) *svcHTTPSource {
		rt := svcRT(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "github.com" {
				h := http.Header{}
				h.Set("Location", next)
				return &http.Response{StatusCode: 302, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sum + "  ollama-linux-amd64.tgz\n")), Request: r}, nil
		})
		return &svcHTTPSource{client: &http.Client{Transport: rt, Timeout: 5 * time.Second}}
	}
	if got := mk("https://release-assets.githubusercontent.com/x").releaseSum(context.Background(), "https://github.com/ollama/ollama/releases/download/v0.6.1/sha256sum.txt", "ollama-linux-amd64.tgz"); got != sum {
		t.Errorf("release-assets muss erlaubt sein: %q", got)
	}
	if got := mk("https://objects.githubusercontent.com/x").releaseSum(context.Background(), "https://github.com/ollama/ollama/releases/download/v0.6.1/sha256sum.txt", "ollama-linux-amd64.tgz"); got != sum {
		t.Errorf("objects: %q", got)
	}
	if got := mk("https://evil.example/x").releaseSum(context.Background(), "https://github.com/ollama/ollama/releases/download/v0.6.1/sha256sum.txt", "ollama-linux-amd64.tgz"); got != "" {
		t.Errorf("fremder Host muss abgelehnt werden: %q", got)
	}
	if got := mk("http://release-assets.githubusercontent.com/x").releaseSum(context.Background(), "https://github.com/ollama/ollama/releases/download/v0.6.1/sha256sum.txt", "ollama-linux-amd64.tgz"); got != "" {
		t.Errorf("nur https: %q", got)
	}
	if !githubAssetHostOK("release-assets.githubusercontent.com") || githubAssetHostOK("githubusercontent.com") {
		t.Error("gemeinsame Hostliste")
	}
}

// ── fertige Befehle ───────────────────────────────────────────────────────

func svcHasInjection(cmd string) bool {
	return strings.ContainsAny(cmd, "\n\r")
}

func TestSvcStepsPerArt(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	// Compose
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	s := svcService{Key: "n8n", Art: svcArtCompose, C: *f.cs["n8n"], Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}, RefOK: true}
	steps, why := a.svcSteps(s, "1.71.0")
	if why != "" || len(steps) != 4 {
		t.Fatalf("%v %q", steps, why)
	}
	if !strings.Contains(steps[0].Cmd, "sudo docker compose -p 'admin' --project-directory '/srv/admin' -f '/srv/admin/docker-compose.yml' stop -- 'n8n'") || !steps[0].Optional ||
		!strings.Contains(steps[0].Cmd, "(umask 077 && sudo tar -czf ") || !strings.Contains(steps[0].Cmd, " -C / -- 'var/lib/docker/volumes/n8n_data/_data')") {
		t.Errorf("Sicherung: %q", steps[0].Cmd)
	}
	if !steps[1].Manual || steps[1].Cmd != "" || !strings.Contains(steps[1].Text, "image: n8nio/n8n:1.71.0") || !strings.Contains(steps[1].Text, "Pflicht") {
		t.Errorf("Eintrag: %+v", steps[1])
	}
	cmp := "sudo docker compose -p 'admin' --project-directory '/srv/admin' -f '/srv/admin/docker-compose.yml'"
	want := "cd '/srv/admin' && " + cmp + " pull -- 'n8n' && " + cmp + " up -d --no-deps -- 'n8n'"
	if steps[2].Cmd != want {
		t.Errorf("Aktualisieren:\n%q\n%q", steps[2].Cmd, want)
	}
	// Grafana
	g := svcService{Key: "pdh-grafana", Art: svcArtScript, Script: "grafana", Ref: svcImageRef{"docker.io", "grafana/grafana-oss", "11.2.0"}, RefOK: true,
		C: svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0"}}
	steps, why = a.svcSteps(g, "11.3.1")
	if why != "" || !strings.Contains(steps[len(steps)-1].Cmd, "cd '/home/pdh/pdh' && sudo env PDH_GRAFANA_IMAGE='grafana/grafana-oss:11.3.1' bash scripts/install-grafana.sh") {
		t.Errorf("Grafana: %v %q", steps, why)
	}
	// code-server
	cs := svcService{Key: "pdh-codeserver", Art: svcArtScript, Script: "codeserver", Ref: svcImageRef{"docker.io", "codercom/code-server", "4.96.4"}, RefOK: true,
		C: svcContainer{Name: "pdh-codeserver", Image: "pdh-codeserver:local"}}
	steps, why = a.svcSteps(cs, "4.99.0")
	joined := ""
	for _, st := range steps {
		joined += st.Cmd + "\n"
	}
	if why != "" || !strings.Contains(joined, "FROM codercom/code-server:4.99.0 AS codeserver|' Dockerfile") || !strings.Contains(joined, "sudo bash scripts/install-code-server.sh") ||
		!strings.Contains(joined, "grep -q '^FROM codercom/code-server:[0-9.]* AS codeserver' Dockerfile && sudo sed -i ") {
		t.Errorf("code-server: %q %q", joined, why)
	}
	// Ollama
	o := svcService{Key: "ollama", Art: svcArtBinary}
	steps, why = a.svcSteps(o, "0.6.1")
	if why == "" && !strings.Contains(steps[0].Text, "erst beim Ausführen geladen") {
		t.Errorf("Hinweis zum Installationsskript fehlt: %q", steps[0].Text)
	}
	if why != "" || steps[0].Cmd != `f="$(mktemp)" && curl -fsSL -o "$f" https://ollama.com/install.sh && OLLAMA_VERSION='0.6.1' sh "$f" && rm -f "$f" && sudo systemctl restart ollama` || strings.Contains(steps[0].Cmd, "|") {
		t.Errorf("Ollama: %v %q", steps, why)
	}
	if _, why := a.svcSteps(o, "0.6.1; rm -rf /"); why != svcCmdUnsafe {
		t.Errorf("Ollama mit bösem Ziel: %q", why)
	}
	// docker run
	r := svcService{Key: "whoami", Art: svcArtReportOn, Ref: svcImageRef{"docker.io", "traefik/whoami", "v1.10.1"}, RefOK: true, C: svcContainer{Name: "whoami", Image: "traefik/whoami:v1.10.1"}}
	steps, _ = a.svcSteps(r, "v1.11.0")
	if steps[0].Cmd != "sudo docker pull -- 'traefik/whoami:v1.11.0'" {
		t.Errorf("docker run: %v", steps)
	}
	// beweglicher Tag: kein Pflichtschritt, aber der Hinweis „Stand zum Zeitpunkt der Ausführung“
	steps, _ = a.svcSteps(s, "digest:bbbbbbbbbbbb")
	for _, st := range steps {
		if st.Manual {
			t.Errorf("beweglicher Tag braucht keinen Eintrag: %+v", st)
		}
	}
	if !strings.Contains(steps[1].Text, "bei der Ausführung geladen") {
		t.Errorf("Hinweis zum beweglichen Tag fehlt: %+v", steps[1])
	}
}

// Bösartige Namen: nie als Befehl, Einschleusen unmöglich (Quote, $(), Backtick, Zeilenumbruch, Steuerzeichen).
func TestSvcStepsMaliciousNames(t *testing.T) {
	a, _, _, _ := newSvcAgent(t)
	evil := []string{"x'; rm -rf / #", "x$(reboot)", "x`reboot`", "x\nrm -rf /", "x\rrm", "x\x00y", "x\x1by", "x y"}
	for _, e := range evil {
		c := svcContainer{Name: "d", Image: "n8nio/n8n:1.70.0", Project: "p", Service: "s", WorkingDir: "/srv/a", ConfigFiles: []string{"/srv/a/c.yml"},
			Mounts: []svcMount{{Type: "volume", Source: "/var/lib/docker/volumes/v/_data", Dest: "/d", RW: true}}}
		for field, set := range map[string]func(*svcContainer){
			"Projekt":   func(c *svcContainer) { c.Project = e },
			"Dienst":    func(c *svcContainer) { c.Service = e },
			"Ordner":    func(c *svcContainer) { c.WorkingDir = "/srv/" + e },
			"Datei":     func(c *svcContainer) { c.ConfigFiles = []string{"/srv/" + e} },
			"Einhängung": func(c *svcContainer) { c.Mounts[0].Source = "/var/lib/docker/volumes/" + e },
		} {
			cc := c
			cc.Mounts = append([]svcMount(nil), c.Mounts...)
			set(&cc)
			steps, why := a.svcSteps(svcService{Art: svcArtCompose, C: cc, Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}, RefOK: true}, "1.71.0")
			controls := strings.ContainsAny(e, "\n\r\x00\x1b ")
			if controls {
				// Einhängungen mit unsauberem Pfad werden nur nicht gesichert; alles andere ist unsicher
				if field != "Einhängung" && why != svcCmdUnsafe {
					t.Errorf("%s %q: Befehl hätte nicht gezeigt werden dürfen", field, e)
				}
				for _, st := range steps {
					if svcHasInjection(st.Cmd) {
						t.Errorf("%s %q: Zeilenumbruch im Befehl: %q", field, e, st.Cmd)
					}
				}
				continue
			}
			// ohne Steuerzeichen: der Wert steht in einfachen Anführungszeichen, ein ' wird als '\'' maskiert
			for _, st := range steps {
				if strings.Contains(st.Cmd, e) && !strings.Contains(st.Cmd, "'"+strings.ReplaceAll(e, "'", `'\''`)) && !strings.Contains(st.Cmd, strings.ReplaceAll(e, "'", `'\''`)+"'") {
					t.Errorf("%s %q: nicht gequotet: %q", field, e, st.Cmd)
				}
				if strings.Contains(st.Cmd, "$(reboot)") && !strings.Contains(st.Cmd, "'") {
					t.Errorf("%s %q: nicht gequotet", field, e)
				}
			}
		}
	}
	// Grafana/code-server mit bösem PDH-Ordner und Image
	a.repoDir = "/home/x'; reboot; '"
	g := svcService{Art: svcArtScript, Script: "grafana", Ref: svcImageRef{"docker.io", "grafana/grafana-oss", "11.2.0"}, RefOK: true,
		C: svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0"}}
	steps, _ := a.svcSteps(g, "11.3.1")
	last := steps[len(steps)-1].Cmd
	if !strings.HasPrefix(last, `cd '/home/x'\''; reboot; '\''' && `) {
		t.Errorf("PDH-Ordner nicht gequotet: %q", last)
	}
	a.repoDir = "/home/pdh/pdh\nreboot"
	if _, why := a.svcSteps(g, "11.3.1"); why != svcCmdUnsafe {
		t.Errorf("Zeilenumbruch im Ordner: %q", why)
	}
}

func TestSvcQuoter(t *testing.T) {
	q := &svcQuoter{}
	if got := q.q("a'b"); got != `'a'\''b'` || q.bad {
		t.Errorf("%q", got)
	}
	for _, s := range []string{"", "a\nb", "a\x00", "\xff\xfe"} {
		q2 := &svcQuoter{}
		q2.q(s)
		if !q2.bad {
			t.Errorf("%q muss abgelehnt werden", s)
		}
	}
}
