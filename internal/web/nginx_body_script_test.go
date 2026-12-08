package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scripts/configure-pdh-nginx-websockets.sh (0.82.127): trägt client_max_body_size genau einmal in „location / {“
// der PDH-Site ein – nur dort, nur wenn weder dort noch im server-Block der Site eine Grenze steht; eine Grenze in
// anderen location-Blöcken (n8n, pgAdmin) zählt nicht. Der Lauf ist wiederholbar, schreibt nie direkt in die Site
// und nimmt bei jedem Fehler (auch awk, nginx -t) die Sicherung zurück.
func TestNginxBodyLimitScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash nicht gefunden")
	}
	if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(bash), "system32") {
		bash = `C:\Program Files\Git\bin\bash.exe`
		if _, err := os.Stat(bash); err != nil {
			t.Skip("bash ist das WSL-bash – Git Bash nötig")
		}
	}
	script, _ := filepath.Abs(filepath.Join("..", "..", "scripts", "configure-pdh-nginx-websockets.sh"))
	// runEnv: Datei danach, Ausgabe und Fehler des Skripts
	runEnv := func(site string, env []string, args ...string) (string, string, error) {
		t.Helper()
		dir := filepath.Dir(site)
		all := append([]string{filepath.ToSlash(script), "--pdh-site", filepath.ToSlash(site), "--paths", ""}, args...)
		cmd := exec.Command(bash, all...)
		cmd.Env = append(os.Environ(), "PDH_NGINX_TEST=1", "PDH_NGINX_BACKUP_DIR="+filepath.ToSlash(filepath.Join(dir, "bak")),
			"PDH_NGINX_MAP_FILE="+filepath.ToSlash(filepath.Join(dir, "map.conf")))
		cmd.Env = append(cmd.Env, env...)
		out, rerr := cmd.CombinedOutput()
		b, err := os.ReadFile(site)
		if err != nil {
			t.Fatal(err)
		}
		return string(b), string(out), rerr
	}
	run := func(site string, args ...string) (string, string) {
		t.Helper()
		got, out, err := runEnv(site, nil, args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return got, out
	}
	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "pdh")
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// keine Hilfsdateien neben der Site zurückgelassen (versteckt, „.pdh.new…“)
	noLeftovers := func(site string) {
		t.Helper()
		ents, _ := os.ReadDir(filepath.Dir(site))
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				t.Errorf("Hilfsdatei übrig: %s", e.Name())
			}
		}
	}
	const redirect = "server {\n    listen 80;\n    return 301 https://$host$request_uri;\n}\n"
	const body = `server {
    listen 443 ssl;
    server_name pdh.example.test;
    location ^~ /n8n/ {
        proxy_pass http://127.0.0.1:8090;
        client_max_body_size 200m;
    }
    location / {
        proxy_pass http://127.0.0.1:8090;
    }
}
`
	// 1) fehlt: genau eine Zeile in „location /“ des 443-Servers, eingerückt, nicht im Server mit der Weiterleitung
	out, _ := run(write(redirect + body))
	if n := strings.Count(out, "client_max_body_size 64m;"); n != 1 {
		t.Fatalf("64m %d-mal eingetragen:\n%s", n, out)
	}
	i, j, k := strings.Index(out, "client_max_body_size 64m;"), strings.Index(out, "    location / {"), strings.Index(out, "listen 443")
	if !(k < j && j < i) {
		t.Errorf("Grenze nicht in location /:\n%s", out)
	}
	if !strings.Contains(out, "    location / {\n        # PDH: große Fotos") || !strings.Contains(out, "\n        client_max_body_size 64m;\n        proxy_pass") {
		t.Errorf("Einrückung oder Stelle stimmt nicht:\n%s", out)
	}
	// 2) zweiter Lauf ändert nichts
	site := write(redirect + body)
	first, _ := run(site)
	if again, _ := run(site); again != first {
		t.Errorf("zweiter Lauf ändert die Datei:\n%s", again)
	}
	noLeftovers(site)
	// 3) Grenze auf Serverebene bleibt unverändert; zu klein = Warnung, ausreichend (auch 0 = unbegrenzt) = keine
	srv := func(v string) string {
		return strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    client_max_body_size "+v+";\n", 1)
	}
	loc := func(v string) string {
		return strings.Replace(body, "    location / {\n        proxy_pass http://127.0.0.1:8090;\n", "    location / {\n        proxy_pass http://127.0.0.1:8090;\n        client_max_body_size "+v+";\n", 1)
	}
	for name, mk := range map[string]func(string) string{"server": srv, "location": loc} {
		small := mk("8m")
		got, o := run(write(small))
		if got != small {
			t.Errorf("%s: kleine Grenze wurde angefasst:\n%s", name, got)
		}
		if !strings.Contains(o, "WARNUNG") || !strings.Contains(o, "nur 8m") || strings.Contains(o, "Fertig –") {
			t.Errorf("%s: Warnung fehlt oder Fertig ohne Hinweis:\n%s", name, o)
		}
		for _, v := range []string{"100m", "0", "64m"} {
			okSite := mk(v)
			got, o := run(write(okSite))
			if got != okSite || strings.Contains(o, "WARNUNG") {
				t.Errorf("%s %s: Änderung oder Warnung:\n%s\n%s", name, v, got, o)
			}
		}
	}
	// 4) Grenze nur im server-Block (nicht in „location /“) verhindert keinen Eintrag in einem anderen Block der Datei:
	//    der Wert im n8n-Block zählt nicht für „/“ (Fall 1 zeigt es: 200m dort, 64m wird trotzdem eingetragen)
	// 5) andere Größe über die Option
	if got, _ := run(write(body), "--max-body", "128m"); !strings.Contains(got, "client_max_body_size 128m;") {
		t.Errorf("--max-body wirkt nicht:\n%s", got)
	}
	// 6) Klammern in Anführungszeichen stören die Zählung nicht
	quoted := strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    add_header X-Test \"{\";\n", 1)
	if got, _ := run(write(quoted)); !strings.Contains(got, "client_max_body_size 64m;") || !strings.Contains(got, "location / {") {
		t.Errorf("Klammer in Anführungszeichen:\n%s", got)
	}
	// 7) „location /“ bindet etwas ein oder steht in einer Zeile: nichts geschrieben, Warnung
	inc := strings.Replace(body, "        proxy_pass http://127.0.0.1:8090;\n    }\n}\n", "        proxy_pass http://127.0.0.1:8090;\n        include snippets/pdh-limits.conf;\n    }\n}\n", 1)
	if got, o := run(write(inc)); got != inc || !strings.Contains(o, "WARNUNG") {
		t.Errorf("include: %s\n%s", got, o)
	}
	one := "server {\n    listen 443;\n    location / { proxy_pass http://127.0.0.1:8090; }\n}\n"
	if got, o := run(write(one)); got != one || !strings.Contains(o, "in einer Zeile") {
		t.Errorf("eine Zeile: %s\n%s", got, o)
	}
	// 8) Rücknahme: nginx -t schlägt fehl -> Fehlercode, Site wie vorher, Sicherung da, keine Hilfsdateien
	for name, c := range map[string]struct {
		src  string
		args []string
	}{
		"nur Grenze":      {redirect + body, nil},
		"nur Blöcke":      {srv("100m"), []string{"--paths", "code"}},
		"beides":          {body, []string{"--paths", "code n8n"}},
		"nichts zu tun":   {srv("100m"), nil},
		"Grenze + Blöcke": {redirect + body, []string{"--paths", "code"}},
	} {
		site := write(c.src)
		got, o, rerr := runEnv(site, []string{"PDH_NGINX_TEST_FAIL=1"}, c.args...)
		if rerr == nil {
			t.Errorf("%s: nginx -t schlug fehl, aber Exit 0:\n%s", name, o)
		}
		if got != c.src {
			t.Errorf("%s: Site nach Fehler verändert:\n%s", name, got)
		}
		noLeftovers(site)
		if name != "nichts zu tun" {
			if _, serr := os.Stat(filepath.Join(filepath.Dir(site), "bak")); serr != nil {
				t.Errorf("%s: keine Sicherung angelegt", name)
			}
		}
		if _, serr := os.Stat(filepath.Join(filepath.Dir(site), "map.conf")); serr == nil {
			t.Errorf("%s: map.conf nach Fehler übrig", name)
		}
	}
	// 9) fehlerhaftes awk: Fehlercode, Site unverändert, keine Hilfsdateien
	for _, args := range [][]string{nil, {"--paths", "code"}} {
		site := write(redirect + body)
		got, o, rerr := runEnv(site, []string{"PDH_NGINX_AWK=false"}, args...)
		if rerr == nil || got != redirect+body {
			t.Errorf("awk-Fehler %v: Exit %v, Datei:\n%s\n%s", args, rerr, got, o)
		}
		noLeftovers(site)
	}
	// 10) WebSocket-Blöcke werden angelegt, wenn es sie noch nicht gibt (Erfolgsfall mit Pfaden)
	if got, _ := run(write(body), "--paths", "code"); !strings.Contains(got, "location ^~ /code/ {") || !strings.Contains(got, "client_max_body_size 64m;") {
		t.Errorf("WebSocket-Block fehlt:\n%s", got)
	}
}
