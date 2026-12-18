package web

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// W1: Prozent-Kodierung darf den Pfadschutz der SQLite-Adresse nicht umgehen.
func TestSqliteURIEscapes(t *testing.T) {
	cases := map[string]string{
		"/data/a.db":                   "file:/data/a.db",
		"x%2f..%2f..%2fetc%2fpasswd":   "file:x%252f..%252f..%252fetc%252fpasswd",
		"/data/a?mode=rw.db":           "file:/data/a%3Fmode=rw.db",
		"/data/a#b.db":                 "file:/data/a%23b.db",
		"/data/%2e%2e/%2e%2e/etc/x.db": "file:/data/%252e%252e/%252e%252e/etc/x.db",
	}
	for in, want := range cases {
		if got := sqliteURI(in); got != want {
			t.Errorf("sqliteURI(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

func TestOpenSqliteDBPercentDoesNotEscape(t *testing.T) {
	dir := t.TempDir()
	// eine Datei außerhalb, die über %2f nicht erreichbar sein darf
	out := filepath.Join(dir, "outside.db")
	db, err := openSqliteDBWritable(out)
	if err != nil {
		t.Skip("kein Schreibzugriff in diesem Aufbau:", err)
	}
	db.Close()
	// sub/x gibt es wirklich: ohne Maskierung würde "sub/x%2f..%2foutside.db" als sub/x/../outside.db
	// auf die Datei oben zeigen und sich öffnen lassen
	if err := os.MkdirAll(filepath.Join(dir, "sub", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if odb, err := openSqliteDB(filepath.Join(dir, "sub", "x%2f..%2foutside.db")); err == nil {
		odb.Close()
		t.Error("Datei mit %2f im Namen darf nicht als Pfad nach oben gelesen werden")
	}
}

// W2: Proxy aus der Umgebung wird respektiert, das Ziel aber vorher geprüft.
func TestOutboundProxyRespectedAndTargetChecked(t *testing.T) {
	hit := ""
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = r.URL.String()
		w.WriteHeader(200)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	c := newOutboundClient(outboundPolicy{AllowPrivate: true}, 5e9, 0, false)
	// ein privates, erlaubtes Ziel geht über den Proxy
	resp, err := c.Get("http://10.255.255.1/x")
	if err != nil {
		t.Fatalf("über Proxy: %v", err)
	}
	resp.Body.Close()
	if hit != "http://10.255.255.1/x" {
		t.Errorf("Proxy hat %q gesehen", hit)
	}
	// Metadaten und Loopback bleiben auch mit Proxy gesperrt (Ziel wird vor dem Proxy geprüft)
	hit = ""
	for _, u := range []string{"http://169.254.169.254/latest", "http://203.0.113.9:1/", "http://[::1]/"} {
		if strings.Contains(u, "203.0.113") {
			continue
		}
		if r, err := c.Get(u); err == nil {
			r.Body.Close()
			t.Errorf("%s ging an den Proxy", u)
		}
	}
	if hit != "" {
		t.Errorf("gesperrtes Ziel erreichte den Proxy: %q", hit)
	}
	// das Ziel darf nicht der Proxy selbst sein
	if r, err := c.Get(proxy.URL + "/x"); err == nil {
		r.Body.Close()
		t.Error("Ziel = Proxy wurde zugelassen")
	}
}

// K6: keine Weiterleitung von https auf http (auch beim selben Rechner).
func TestRedirectHTTPSToHTTPRefused(t *testing.T) {
	f := outboundRedirect(outboundPolicy{AllowPrivate: true}, 3, true)
	first, _ := http.NewRequest("GET", "https://10.1.2.3/a", nil)
	next, _ := http.NewRequest("GET", "http://10.1.2.3/b", nil)
	if err := f(next, []*http.Request{first}); err == nil {
		t.Error("https -> http wurde zugelassen")
	}
	ok, _ := http.NewRequest("GET", "https://10.1.2.3/b", nil)
	if err := f(ok, []*http.Request{first}); err != nil {
		t.Errorf("https -> https: %v", err)
	}
}

// K5/K10: gemeinsamer Client je Richtlinie, Schalter in mehreren Schreibweisen.
func TestImportClientSharedAndEnvOff(t *testing.T) {
	if importClient() != importClient() {
		t.Error("importClient legt bei jedem Aufruf einen neuen Client an")
	}
	for _, v := range []string{"0", "false", "off", "aus", "FALSE"} {
		t.Setenv("PDH_IMPORT_ALLOW_PRIVATE", v)
		if importOutboundPolicy().AllowPrivate {
			t.Errorf("PDH_IMPORT_ALLOW_PRIVATE=%s sperrt das Firmennetz nicht", v)
		}
	}
	t.Setenv("PDH_IMPORT_ALLOW_PRIVATE", "")
	if !importOutboundPolicy().AllowPrivate {
		t.Error("Vorgabe: Firmennetz erlaubt")
	}
}

// K1: der Abfragepfad darf das Ziel der Verbindung nicht ersetzen.
func TestQueryTargetURLSameHostOnly(t *testing.T) {
	base := "https://erp.local/api"
	for _, p := range []string{"https://evil.example/x", "http://erp.local/x", "//evil.example/x", "https://user@erp.local/x", "https://erp.local.evil.example/x"} {
		if got, err := queryTargetURL(base, p); err == nil {
			t.Errorf("Pfad %q wurde zugelassen: %s", p, got)
		}
	}
	if got, err := queryTargetURL(base, "https://erp.local/x?a=1"); err != nil || got != "https://erp.local/x?a=1" {
		t.Errorf("gleicher Rechner: %q %v", got, err)
	}
	if _, err := url.Parse(base); err != nil {
		t.Fatal(err)
	}
}

// W3: das ganze Heimverzeichnis des Dienstkontos ist für Dateipfade gesperrt.
func TestFileDeniedHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fileDenied wirkt unter Windows nicht")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, n := range []string{".bashrc", ".profile", ".ssh/authorized_keys", "bin/x"} {
		p := filepath.Join(home, n)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if !fileDenied(p) {
			t.Errorf("%s im Heimverzeichnis ist nicht gesperrt", n)
		}
	}
}

// W4: gesättigte Summe, jeder Eintrag einzeln; Überlauf durch 4 × 2^62 greift.
func TestZipCheckSizeOverflow(t *testing.T) {
	mk := func(sizes ...uint64) *zip.Reader {
		zr := &zip.Reader{}
		for i, s := range sizes {
			zr.File = append(zr.File, &zip.File{FileHeader: zip.FileHeader{Name: "files/x/" + string(rune('a'+i)), UncompressedSize64: s}})
		}
		return zr
	}
	if err := zipCheckSize(mk(1<<62, 1<<62, 1<<62, 1<<62), "files/x/"); err == nil {
		t.Error("4 × 2^62 (Überlauf auf 0) wurde zugelassen")
	}
	if err := zipCheckSize(mk(^uint64(0)), ""); err == nil {
		t.Error("einzelner Riesen-Eintrag wurde zugelassen")
	}
	if err := zipCheckSize(mk(1<<20, 1<<20), ""); err != nil {
		t.Errorf("kleine Sicherung: %v", err)
	}
	// db/*.csv zählt beim Präfix "" mit
	if err := zipCheckSize(&zip.Reader{File: []*zip.File{{FileHeader: zip.FileHeader{Name: "db/t.csv", UncompressedSize64: 1 << 62}}}}, ""); err == nil {
		t.Error("riesige Datenbank-CSV wurde zugelassen")
	}
}

// Vollbreite- und IDNA-Schreibweisen dürfen weder die Zahlenform-Erkennung noch den Vergleich mit
// dem Proxy umgehen (auch bei NO_PROXY und über Weiterleitungen).
func TestFullwidthHostsNormalized(t *testing.T) {
	for in, want := range map[string]string{
		"１２７．０．０．１":         "127.0.0.1",
		"ｐｒｏｘｙ.firma.local": "proxy.firma.local",
		"EXAMPLE.com.":      "example.com",
	} {
		if got, err := hostASCII(in); err != nil || got != want {
			t.Errorf("hostASCII(%q) = %q, %v – erwartet %q", in, got, err, want)
		}
	}
	for _, u := range []string{"http://１２７．０．０．１/", "http://０ｘ７ｆ．１/", "http://ｌｏｃａｌｈｏｓｔ/", "http://２１３０７０６４３３/"} {
		if _, err := checkOutboundURL(u, outboundPolicy{AllowPrivate: true}); err == nil {
			t.Errorf("%s wurde zugelassen", u)
		}
	}
}

func TestProxyTargetFullwidthAndRedirect(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.firma.local:3128")
	t.Setenv("http_proxy", "http://proxy.firma.local:3128")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	for _, noProxy := range []string{"", "proxy.firma.local", "*"} {
		t.Setenv("NO_PROXY", noProxy)
		t.Setenv("no_proxy", noProxy)
		pf := outboundProxy(outboundPolicy{AllowPrivate: true})
		for _, u := range []string{"http://proxy.firma.local:3128/x", "http://ｐｒｏｘｙ.firma.local:3128/x", "http://PROXY.Firma.Local.:3128/x"} {
			req, _ := http.NewRequest("GET", u, nil)
			if p, err := pf(req); err == nil {
				t.Errorf("NO_PROXY=%q: Ziel %s zugelassen (Proxy %v)", noProxy, u, p)
			}
			if _, err := checkOutboundURL(u, outboundPolicy{AllowPrivate: true}); err == nil {
				t.Errorf("checkOutboundURL lässt %s zu", u)
			}
		}
		if !isProxyAddr("ｐｒｏｘｙ.firma.local:3128") || isProxyAddr("proxy.firma.local:3129") {
			t.Error("isProxyAddr normalisiert nicht richtig")
		}
	}
	// Weiterleitung auf die Proxy-Adresse
	f := outboundRedirect(outboundPolicy{AllowPrivate: true}, 3, false)
	first, _ := http.NewRequest("GET", "http://10.1.2.3/a", nil)
	next, _ := http.NewRequest("GET", "http://ｐｒｏｘｙ.firma.local:3128/b", nil)
	if err := f(next, []*http.Request{first}); err == nil {
		t.Error("Weiterleitung auf den Proxy wurde zugelassen")
	}
}

func TestSameHostASCII(t *testing.T) {
	a, _ := url.Parse("https://erp.local/x")
	b, _ := url.Parse("https://ＥＲＰ.local/y")
	if !sameHostASCII(a, b) {
		t.Error("gleicher Rechner in Vollbreite-Schreibweise nicht erkannt")
	}
	c, _ := url.Parse("https://erp.local:8443/y")
	if sameHostASCII(a, c) {
		t.Error("anderer Port gilt als gleicher Rechner")
	}
}

func TestUploadReserveSharesSpace(t *testing.T) {
	t.Setenv("PDH_BACKUP_DIR", t.TempDir())
	c1, rel1 := uploadReserve(1 << 20)
	c2, rel2 := uploadReserve(1 << 20)
	if c1 < 0 || c2 < 0 {
		t.Errorf("negative Grenze %d %d", c1, c2)
	}
	rel1()
	rel2()
	uploadMu.Lock()
	n := uploadInFlight
	uploadMu.Unlock()
	if n != 0 {
		t.Errorf("Platz nicht freigegeben: %d", n)
	}
}

// Legitime Namen mit Unterstrich oder ---: kein IDNA-Fehler, Import erlaubt; auch als Proxy-Name.
func TestHostASCIILegitNames(t *testing.T) {
	for _, h := range []string{"erp_server", "sql_01.firma.local", "r3---sn-x.example", "-edge.firma.local", "ERP_Server."} {
		got, err := hostASCII(h)
		if err != nil || got != strings.ToLower(strings.TrimSuffix(h, ".")) {
			t.Errorf("hostASCII(%q) = %q, %v", h, got, err)
		}
		if _, err := checkOutboundURL("http://"+h+"/x", outboundPolicy{AllowPrivate: true}); err != nil && !strings.Contains(h, "ERP") {
			t.Errorf("Import-Ziel %q abgelehnt: %v", h, err)
		}
	}
	// mit Nicht-ASCII weiter über IDNA
	if got, err := hostASCII("münchen.example"); err != nil || got != "xn--mnchen-3ya.example" {
		t.Errorf("IDNA: %q %v", got, err)
	}
	t.Setenv("HTTP_PROXY", "http://proxy_01.firma.local:3128")
	t.Setenv("http_proxy", "http://proxy_01.firma.local:3128")
	if !isProxyAddr("proxy_01.firma.local:3128") {
		t.Error("Proxy-Name mit Unterstrich wurde still verworfen")
	}
	t.Setenv("HTTP_PROXY", "socks5h://p.firma.local")
	t.Setenv("http_proxy", "socks5h://p.firma.local")
	if !isProxyAddr("p.firma.local:1080") {
		t.Error("socks5h ohne Port: Vorgabe 1080 fehlt")
	}
}

// K4: Weiterleitung nur auf denselben Rechner UND denselben Anschluss; http -> https ohne Ports ok.
func TestRedirectSameHostAndPort(t *testing.T) {
	f := outboundRedirect(outboundPolicy{AllowPrivate: true}, 3, true)
	first, _ := http.NewRequest("GET", "http://10.1.2.3:8080/a", nil)
	for u, ok := range map[string]bool{"http://10.1.2.3:8080/b": true, "http://10.1.2.3:9090/b": false, "http://10.1.2.4:8080/b": false, "http://10.1.2.3/b": false} {
		next, _ := http.NewRequest("GET", u, nil)
		if err := f(next, []*http.Request{first}); (err == nil) != ok {
			t.Errorf("%s: err=%v, erwartet ok=%v", u, err, ok)
		}
	}
	up, _ := http.NewRequest("GET", "http://10.1.2.3/a", nil)
	next, _ := http.NewRequest("GET", "https://10.1.2.3/a", nil)
	if err := f(next, []*http.Request{up}); err != nil {
		t.Errorf("http -> https am selben Rechner: %v", err)
	}
}

// K6: auch ein einzelner führender \ ist unter Linux kein gültiger Pfad.
func TestBackslashPathRefusedOnLinux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("nur Linux")
	}
	if _, err := resolveDataPathErr(`\etc\passwd`); err == nil {
		t.Error("Pfad mit führendem \\ angenommen")
	}
}
