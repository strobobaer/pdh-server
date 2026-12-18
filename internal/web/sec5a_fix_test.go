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
	sub := filepath.Join(dir, "sub")
	_ = os.MkdirAll(sub, 0o755)
	_, err = openSqliteDB(filepath.Join(sub, "x%2f..%2foutside.db"))
	if err == nil {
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
