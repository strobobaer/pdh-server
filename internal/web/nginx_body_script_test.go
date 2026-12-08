package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scripts/configure-pdh-nginx-websockets.sh trägt client_max_body_size (0.82.127) auf Serverebene vor
// „location / {“ ein – nur im Server mit diesem Block, nur wenn dort noch keine Grenze steht; eine Grenze
// innerhalb eines location-Blocks (n8n, pgAdmin) zählt nicht. Der Lauf ist wiederholbar.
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
	run := func(site string, extra ...string) string {
		t.Helper()
		dir := filepath.Dir(site)
		args := append([]string{filepath.ToSlash(script), "--pdh-site", filepath.ToSlash(site), "--paths", ""}, extra...)
		cmd := exec.Command(bash, args...)
		cmd.Env = append(os.Environ(), "PDH_NGINX_TEST=1", "PDH_NGINX_BACKUP_DIR="+filepath.ToSlash(filepath.Join(dir, "bak")),
			"PDH_NGINX_MAP_FILE="+filepath.ToSlash(filepath.Join(dir, "map.conf")))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		b, err := os.ReadFile(site)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "pdh")
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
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
	// 1) fehlt: nur im Server mit „location /“, mit Einrückung, vor dem Block
	out := run(write(redirect + body))
	if n := strings.Count(out, "client_max_body_size 64m;"); n != 1 {
		t.Fatalf("64m %d-mal eingetragen:\n%s", n, out)
	}
	if i, j := strings.Index(out, "client_max_body_size 64m;"), strings.Index(out, "    location / {"); i < 0 || j < 0 || i > j {
		t.Errorf("Grenze nicht vor location /:\n%s", out)
	}
	if strings.Index(out, "client_max_body_size 64m;") < strings.Index(out, "listen 443") {
		t.Errorf("Grenze im Server mit der Weiterleitung statt im 443-Server:\n%s", out)
	}
	if !strings.Contains(out, "\n    client_max_body_size 64m;\n    location / {") && !strings.Contains(out, "\n    client_max_body_size 64m;\n    location / {") {
		t.Errorf("Einrückung stimmt nicht:\n%s", out)
	}
	// 2) zweiter Lauf ändert nichts
	site := write(redirect + body)
	first := run(site)
	if again := run(site); again != first {
		t.Errorf("zweiter Lauf ändert die Datei:\n%s", again)
	}
	// 3) eigene Grenze auf Serverebene bleibt, auch eine kleinere
	own := strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    client_max_body_size 8m;\n", 1)
	if got := run(write(own)); got != own {
		t.Errorf("vorhandene Grenze wurde angefasst:\n%s", got)
	}
	// 4) andere Größe über die Option
	if got := run(write(body), "--max-body", "128m"); !strings.Contains(got, "client_max_body_size 128m;") {
		t.Errorf("--max-body wirkt nicht:\n%s", got)
	}
	// 5) Klammern in Anführungszeichen stören die Zählung nicht, der Block geht nicht verloren
	quoted := strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    add_header X-Test \"{\";\n", 1)
	if got := run(write(quoted)); !strings.Contains(got, "client_max_body_size 64m;") || !strings.Contains(got, "location / {") {
		t.Errorf("Klammer in Anführungszeichen:\n%s", got)
	}
}