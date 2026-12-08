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
			"PDH_NGINX_DIR="+filepath.ToSlash(dir), "PDH_NGINX_MAP_FILE="+filepath.ToSlash(filepath.Join(dir, "map.conf")))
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
	// Grenze auf server-Ebene: nichts schreiben (auch keine WebSocket-Blöcke), Wert nennen, Exit ungleich 0
	for _, v := range []string{"8m", "100m", "0"} {
		s := srv(v)
		got, o, rerr := runEnv(write(s), nil, "--paths", "code")
		if rerr == nil || got != s || !strings.Contains(o, "server-Ebene") || !strings.Contains(o, "client_max_body_size "+v) {
			t.Errorf("server-Ebene %s: err=%v\n%s\n%s", v, rerr, got, o)
		}
	}
	// include auf server-Ebene: ebenso nichts schreiben
	incSrv := strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    include snippets/pdh-extra.conf;\n", 1)
	if got, o, rerr := runEnv(write(incSrv), nil, "--paths", "code"); rerr == nil || got != incSrv || !strings.Contains(o, "include") {
		t.Errorf("include auf server-Ebene: err=%v\n%s\n%s", rerr, got, o)
	}
	// ein include in einer fremden location (nicht server-Ebene) zählt nicht
	for name, mk := range map[string]func(string) string{"location": loc} {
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
	// include in „location /“: gar nichts schreiben (auch keine WebSocket-Blöcke, keine Map), Exit ungleich 0 –
	// mit und ohne Pfade (ohne Pfade bleibt auch die Grenze unberührt)
	for _, args := range [][]string{nil, {"--paths", "code n8n pgadmin"}} {
		incSite := write(inc)
		got, o, rerr := runEnv(incSite, nil, args...)
		if rerr == nil || got != inc || !strings.Contains(o, "WARNUNG") || !strings.Contains(o, "include") {
			t.Errorf("include %v: err=%v\n%s\n%s", args, rerr, got, o)
		}
		if _, serr := os.Stat(filepath.Join(filepath.Dir(incSite), "map.conf")); serr == nil {
			t.Errorf("include %v: Map angelegt", args)
		}
		if _, serr := os.Stat(filepath.Join(filepath.Dir(incSite), "bak")); serr == nil {
			t.Errorf("include %v: Sicherung angelegt, obwohl nichts geschrieben wird", args)
		}
		noLeftovers(incSite)
	}
	// include als Direktive an beliebiger Stelle der Zeile (nach „;“ bzw. „{“), nicht nur am Zeilenanfang
	for name, mk := range map[string]string{
		"location nach proxy_pass": strings.Replace(body, "        proxy_pass http://127.0.0.1:8090;\n    }\n}\n", "        proxy_pass http://127.0.0.1:8090; include snippets/pdh-limits.conf;\n    }\n}\n", 1),
		"server nach server_name":  strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test; include snippets/pdh-extra.conf;\n", 1),
		"server nach {":            strings.Replace(body, "server {\n", "server { include snippets/pdh-extra.conf;\n", 1),
		// Direktivenname in Anführungszeichen
		"include in doppelten Anführungszeichen": strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    \"include\" snippets/pdh-extra.conf;\n", 1),
		"include in einfachen Anführungszeichen": strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    'include' snippets/pdh-extra.conf;\n", 1),
		// Pfad erst in der nächsten Zeile
		"Pfad in der nächsten Zeile": strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    include\n        snippets/pdh-extra.conf;\n", 1),
		// nach einer anderen location in derselben Zeile
		"} include nach fremder location": strings.Replace(body, "        client_max_body_size 200m;\n    }\n", "        client_max_body_size 200m;\n    } include snippets/pdh-extra.conf;\n", 1),
		// in einer anderen location
		"include in anderer location": strings.Replace(body, "        client_max_body_size 200m;\n", "        client_max_body_size 200m;\n        include snippets/n8n.conf;\n", 1),
	} {
		got, o, rerr := runEnv(write(mk), nil, "--paths", "code")
		if rerr == nil || got != mk || !strings.Contains(o, "WARNUNG") || !strings.Contains(o, "include") {
			t.Errorf("include in der Zeile (%s): err=%v\n%s\n%s", name, rerr, got, o)
		}
	}
	// ein include nur im Kommentar (oder als Wort in einem Wert) bricht nicht ab: die Grenze wird eingetragen
	for name, mk := range map[string]string{
		"Kommentar":         strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test;\n    # include snippets/pdh-extra.conf;\n", 1),
		"Kommentar am Ende": strings.Replace(body, "    server_name pdh.example.test;\n", "    server_name pdh.example.test; # include snippets/pdh-extra.conf;\n", 1),
		"Wort in einem Wert": strings.Replace(body, "        proxy_pass http://127.0.0.1:8090;\n    }\n}\n", "        proxy_pass http://127.0.0.1:8090;\n        proxy_set_header X-Include include;\n    }\n}\n", 1),
	} {
		got, _ := run(write(mk))
		if !strings.Contains(got, "client_max_body_size 64m;") {
			t.Errorf("include im Fall %q bricht ab:\n%s", name, got)
		}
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
		"nur Blöcke":      {loc("100m"), []string{"--paths", "code"}},
		"beides":          {body, []string{"--paths", "code n8n"}},
		"nichts zu tun":   {loc("100m"), nil},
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

// Port, Block und Map-Datei: nur der server-Block, dessen „location /“ auf den PDH-Port zeigt, wird geändert (auch
// für die WebSocket-Blöcke, mit dem Ziel aus genau diesem Block); mehrere oder keine passenden Blöcke: Fehler,
// nichts geändert; eine vorhandene Map-Datei bleibt erhalten; eine Fassung, die Zeilen entfernt, wird verworfen.
func TestNginxScriptBlockSelection(t *testing.T) {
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
	slash := filepath.ToSlash
	run := func(dir, site string, env []string, args ...string) (string, string, error) {
		t.Helper()
		all := append([]string{slash(script), "--pdh-site", slash(site)}, args...)
		cmd := exec.Command(bash, all...)
		cmd.Env = append(os.Environ(), "PDH_NGINX_TEST=1", "PDH_NGINX_BACKUP_DIR="+slash(filepath.Join(dir, "bak")),
			"PDH_NGINX_DIR="+slash(dir), "PDH_NGINX_MAP_FILE="+slash(filepath.Join(dir, "map.conf")))
		cmd.Env = append(cmd.Env, env...)
		out, rerr := cmd.CombinedOutput()
		b, err := os.ReadFile(site)
		if err != nil {
			t.Fatal(err)
		}
		return string(b), string(out), rerr
	}
	mkSite := func(s string) (string, string) {
		dir := t.TempDir()
		p := filepath.Join(dir, "pdh")
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir, p
	}
	pdh := "server {\n    listen 443 ssl;\n    server_name pdh.example.test;\n    location / {\n        proxy_pass http://127.0.0.1:8090;\n    }\n}\n"
	other := "server {\n    listen 443 ssl;\n    server_name grafana.example.test;\n    location / {\n        proxy_pass http://127.0.0.1:3000;\n    }\n}\n"

	// 1) zwei Blöcke, einer zeigt auf 8090: nur dieser wird geändert, Ziel aus ihm
	dir, site := mkSite(other + pdh)
	got, _, err := run(dir, site, nil, "--paths", "code")
	if err != nil {
		t.Fatal(err)
	}
	i8090, iCode, iGraf := strings.Index(got, "pdh.example.test"), strings.Index(got, "location ^~ /code/ {"), strings.Index(got, "grafana.example.test")
	if iCode < i8090 || i8090 < iGraf {
		t.Errorf("WebSocket-Block nicht im PDH-Block:\n%s", got)
	}
	if strings.Count(got, "client_max_body_size 64m;") != 1 || strings.Count(got, "location ^~ /code/ {") != 1 {
		t.Errorf("Grenze oder Block nicht genau einmal:\n%s", got)
	}
	if !strings.HasPrefix(got, other) {
		t.Errorf("fremder Block verändert:\n%s", got)
	}
	if !strings.Contains(got[iCode:], "proxy_pass http://127.0.0.1:8090;") {
		t.Errorf("Ziel nicht aus dem PDH-Block:\n%s", got)
	}
	// 2) --pdh-port wählt den anderen Block
	dir, site = mkSite(other + pdh)
	got, _, err = run(dir, site, nil, "--paths", "", "--pdh-port", "3000")
	if err != nil || strings.Index(got, "client_max_body_size 64m;") > strings.Index(got, "pdh.example.test") || strings.Count(got, "client_max_body_size") != 1 {
		t.Errorf("Port 3000: %v\n%s", err, got)
	}
	// 3) zwei Blöcke auf 8090: nichts ändern, Fehler
	dir, site = mkSite(pdh + pdh)
	got, out, err := run(dir, site, nil, "--paths", "code")
	if err == nil || got != pdh+pdh || !strings.Contains(out, "nicht eindeutig") {
		t.Errorf("zwei Blöcke: err=%v\n%s\n%s", err, got, out)
	}
	// 4) kein Block auf dem Port: Fehler, nichts geändert
	dir, site = mkSite(other)
	got, out, err = run(dir, site, nil, "--paths", "code")
	if err == nil || got != other || !strings.Contains(out, "keinen server-Block") {
		t.Errorf("kein Block: err=%v\n%s\n%s", err, got, out)
	}
	// 5) vorhandenes WebSocket im PDH-Block zählt, im anderen Block nicht
	withCode := other + strings.Replace(pdh, "    location / {", "    location ^~ /code/ {\n        proxy_pass http://127.0.0.1:8090;\n    }\n    location / {", 1)
	dir, site = mkSite(withCode)
	got, _, err = run(dir, site, nil, "--paths", "code")
	if err != nil || strings.Count(got, "location ^~ /code/ {") != 1 {
		t.Errorf("vorhandener Block doppelt: %v\n%s", err, got)
	}
	// 6) vorhandene Map-Datei: nie überschrieben – mit Map unverändert, ohne Map ergänzt, bei Fehler wiederhergestellt
	const mapOwn = "# eigene Datei\nmap $http_upgrade $connection_upgrade {\n    default up;\n}\n"
	dir, site = mkSite(pdh)
	mp := filepath.Join(dir, "map.conf")
	os.WriteFile(mp, []byte(mapOwn), 0o644)
	if _, _, err = run(dir, site, nil, "--paths", "code"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(mp); string(b) != mapOwn {
		t.Errorf("Map-Datei verändert:\n%s", b)
	}
	const other2 = "# nichts mit map\nlog_format x '$remote_addr';\n"
	dir, site = mkSite(pdh)
	mp = filepath.Join(dir, "map.conf")
	os.WriteFile(mp, []byte(other2), 0o644)
	if _, _, err = run(dir, site, nil, "--paths", "code"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(mp); !strings.HasPrefix(string(b), other2) || !strings.Contains(string(b), "map $http_upgrade $connection_upgrade") {
		t.Errorf("Map-Datei nicht ergänzt oder Inhalt verloren:\n%s", b)
	}
	dir, site = mkSite(pdh)
	mp = filepath.Join(dir, "map.conf")
	os.WriteFile(mp, []byte(other2), 0o644)
	got, _, err = run(dir, site, []string{"PDH_NGINX_TEST_FAIL=1"}, "--paths", "code")
	if err == nil || got != pdh {
		t.Errorf("Rücknahme: err=%v\n%s", err, got)
	}
	if b, _ := os.ReadFile(mp); string(b) != other2 {
		t.Errorf("Map-Datei nach Rücknahme nicht wiederhergestellt:\n%s", b)
	}
	// ohne vorhandene Map-Datei: angelegt, nach Fehler wieder entfernt
	dir, site = mkSite(pdh)
	if _, _, err = run(dir, site, []string{"PDH_NGINX_TEST_FAIL=1"}, "--paths", "code"); err == nil {
		t.Error("Fehler erwartet")
	}
	if _, serr := os.Stat(filepath.Join(dir, "map.conf")); serr == nil {
		t.Error("neu angelegte Map-Datei nach Rücknahme übrig")
	}
	// 7) eine Fassung, die Zeilen entfernt, wird verworfen (Hilfsprogramm statt awk entfernt die erste Zeile)
	dir, site = mkSite(pdh)
	fake := filepath.Join(dir, "fake-awk.sh")
	os.WriteFile(fake, []byte("#!/usr/bin/env bash\nfor a in \"$@\"; do [[ \"$a\" == mode=report ]] && exec awk \"$@\"; done\ntail -n +2 \"${@: -1}\"\n"), 0o755)
	got, out, err = run(dir, site, []string{"PDH_NGINX_AWK=" + slash(fake)}, "--paths", "code")
	if err == nil || got != pdh || !strings.Contains(out, "Zeilen entfernen") {
		t.Errorf("Löschen nicht verhindert: err=%v\n%s\n%s", err, got, out)
	}
	// 8) Map: gesucht wird nur in nginx.conf, conf.d/*.conf und sites-enabled/*; eine Map in einer Sicherung
	//    (hier bak/…) oder in einem Kommentar zählt nicht
	dir, site = mkSite(pdh)
	os.MkdirAll(filepath.Join(dir, "bak"), 0o755)
	os.WriteFile(filepath.Join(dir, "bak", "alt.bak"), []byte("map $http_upgrade $connection_upgrade { default upgrade; }\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "conf.d"), 0o755)
	os.WriteFile(filepath.Join(dir, "conf.d", "x.conf"), []byte("# map $http_upgrade $connection_upgrade {\n"), 0o644)
	if _, _, err = run(dir, site, nil, "--paths", "code"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "map.conf")); !strings.Contains(string(b), "map $http_upgrade $connection_upgrade") {
		t.Errorf("Map nicht angelegt, obwohl nur Sicherung/Kommentar sie nennen:\n%s", b)
	}
	if ents, _ := os.ReadDir(dir); true {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				t.Errorf("Hilfsdatei übrig: %s", e.Name())
			}
		}
	}
	dir, site = mkSite(pdh)
	os.MkdirAll(filepath.Join(dir, "conf.d"), 0o755)
	os.WriteFile(filepath.Join(dir, "conf.d", "x.conf"), []byte("map $http_upgrade $connection_upgrade {\n    default upgrade;\n}\n"), 0o644)
	if _, _, err = run(dir, site, nil, "--paths", "code"); err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(filepath.Join(dir, "map.conf")); serr == nil {
		t.Error("Map doppelt angelegt, obwohl conf.d sie schon hat")
	}
	// 9) Symlink sites-enabled → sites-available: die Zieldatei wird geändert, der Link bleibt; Rücknahme ebenso
	t.Run("Symlink", func(st *testing.T) { // auf Windows ohne Symlink-Recht übersprungen (läuft unter Linux)
	for _, fail := range []bool{false, true} {
		dir = st.TempDir()
		avail, enabled := filepath.Join(dir, "sites-available"), filepath.Join(dir, "sites-enabled")
		os.MkdirAll(avail, 0o755)
		os.MkdirAll(enabled, 0o755)
		target := filepath.Join(avail, "pdh")
		os.WriteFile(target, []byte(pdh), 0o644)
		link := filepath.Join(enabled, "pdh")
		if lerr := os.Symlink(filepath.Join("..", "sites-available", "pdh"), link); lerr != nil {
			st.Skipf("Symlink nicht möglich: %v", lerr)
		}
		var env []string
		if fail {
			env = []string{"PDH_NGINX_TEST_FAIL=1"}
		}
		_, out, rerr := run(dir, link, env, "--paths", "code")
		if (rerr != nil) != fail {
			t.Fatalf("fail=%v: %v\n%s", fail, rerr, out)
		}
		if fi, serr := os.Lstat(link); serr != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("fail=%v: der Symlink wurde ersetzt: %v", fail, serr)
		}
		b, _ := os.ReadFile(target)
		if fail && string(b) != pdh {
			t.Errorf("Rücknahme: Zieldatei verändert:\n%s", b)
		}
		if !fail && !strings.Contains(string(b), "location ^~ /code/ {") {
			t.Errorf("Zieldatei nicht geändert:\n%s", b)
		}
		for _, d := range []string{avail, enabled} {
			ents, _ := os.ReadDir(d)
			for _, e := range ents {
				if strings.HasPrefix(e.Name(), ".") {
					t.Errorf("Hilfsdatei übrig: %s/%s", d, e.Name())
				}
			}
		}
	}
	})
}