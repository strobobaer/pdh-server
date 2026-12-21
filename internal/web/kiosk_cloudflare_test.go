package web

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Kiosk-Terminals über Cloudflare (0.82.309): Adressen, Formular, Schlüsselpflicht beim Wechsel,
// Kopfzeilen des Service-Tokens, kein Pinning, Unterscheidung Access/Tunnel, nie Token in Meldungen.

const (
	testCFID     = "abc123def456.access"
	testCFSecret = "s3cr3t-0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab"
)

// cfServer: TLS-Testserver als „Cloudflare“; Loopback ist für den Test erlaubt, die Wurzel des Testservers wird vertraut.
type cfServer struct {
	*httptest.Server
	mu   sync.Mutex
	hdr  http.Header
	hits int
}

func startCFServer(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *cfServer {
	t.Helper()
	cs := &cfServer{}
	cs.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cs.mu.Lock()
		cs.hdr, cs.hits = r.Header.Clone(), cs.hits+1
		cs.mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		h(w, r)
	}))
	oldPol, oldTLS := kioskCFPolicy, kioskCFTestTLS
	kioskCFPolicy = outboundPolicy{allowLoopback: true}
	kioskCFTestTLS = cs.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	t.Cleanup(func() {
		kioskCFPolicy, kioskCFTestTLS = oldPol, oldTLS
		cs.Close()
	})
	return cs
}

func (cs *cfServer) header(k string) string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.hdr.Get(k)
}

func (cs *cfServer) count() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.hits
}

func reply(code int, ctype, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ctype)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func TestKioskNormalizeCFURL(t *testing.T) {
	ok := map[string]string{
		"https://terminal-halle.example.com":      "https://terminal-halle.example.com",
		"  HTTPS://Terminal-Halle.Example.COM/ ":  "https://terminal-halle.example.com",
		"https://terminal.example.com:443":        "https://terminal.example.com",
		"https://terminal.example.com:8443/":      "https://terminal.example.com:8443",
		"https://a.b.example.org":                 "https://a.b.example.org",
	}
	for in, want := range ok {
		got, err := normalizeKioskCFURL(in)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v (erwartet %q)", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "http://terminal.example.com", "terminal.example.com", "ftp://terminal.example.com",
		"https://terminal", "https://localhost", "https://localhost.localdomain", "https://x.localhost",
		"https://127.0.0.1", "https://10.1.2.3:8443", "https://192.168.1.5", "https://[::1]", "https://[fe80::1]:8443",
		"https://2130706433", "https://0x7f.1", "https://169.254.169.254",
		"https://drucker.local", "https://nas.lan", "https://srv.internal", "https://srv.fritz.home.arpa",
		"https://user:pw@terminal.example.com", "https://terminal.example.com/pfad", "https://terminal.example.com?x=1",
		"https://terminal.example.com#frag", "https://terminal.example.com:0", "https://terminal.example.com:99999",
	} {
		if got, err := normalizeKioskCFURL(in); err == nil {
			t.Errorf("%q angenommen: %q", in, got)
		}
	}
}

func cfForm(mod func(v url.Values)) url.Values {
	v := url.Values{
		"name": {"Terminal Halle 3"}, "link_mode": {"cloudflare"}, "base_url": {"https://terminal-halle.example.com"},
		"api_key": {testKioskKey}, "cf_client_id": {testCFID}, "cf_client_secret": {testCFSecret}, "active": {"on"},
	}
	if mod != nil {
		mod(v)
	}
	return v
}

func TestKioskCFFormValidation(t *testing.T) {
	in, err := parseKioskTerminalForm(cfForm(func(v url.Values) { v.Set("pubkey_sha256", "kein-fingerabdruck") }))
	if err != nil {
		t.Fatalf("gültiges Cloudflare-Formular abgewiesen: %v", err)
	}
	if in.LinkMode != kioskLinkCloudflare || in.BaseURL != "https://terminal-halle.example.com" || in.Fingerprint != "" ||
		in.CFClientID != testCFID || in.CFClientSecret != testCFSecret || in.APIKey != testKioskKey {
		t.Errorf("Eingabe: %+v", in)
	}
	cases := map[string]struct {
		mod  func(v url.Values)
		code string
	}{
		"http":                  {func(v url.Values) { v.Set("base_url", "http://terminal-halle.example.com") }, "cf_url_invalid"},
		"IP-Adresse":            {func(v url.Values) { v.Set("base_url", "https://10.1.2.3:8443") }, "cf_url_invalid"},
		"Loopback":              {func(v url.Values) { v.Set("base_url", "https://127.0.0.1") }, "cf_url_invalid"},
		"ohne Terminal-Schlüssel": {func(v url.Values) { v.Del("api_key") }, "key_missing"},
		"Schlüssel ungültig":    {func(v url.Values) { v.Set("api_key", "hmik_kurz") }, "key_invalid"},
		"ohne Token":            {func(v url.Values) { v.Del("cf_client_id"); v.Del("cf_client_secret") }, "cf_missing"},
		"nur Client-ID":         {func(v url.Values) { v.Del("cf_client_secret") }, "cf_incomplete"},
		"nur Secret":            {func(v url.Values) { v.Del("cf_client_id") }, "cf_incomplete"},
		"Leerzeichen im Secret": {func(v url.Values) { v.Set("cf_client_secret", "ab cd") }, "cf_invalid"},
		"Zeilenumbruch in ID":   {func(v url.Values) { v.Set("cf_client_id", "ab\r\nX-Evil: 1") }, "cf_invalid"},
		"Modus unbekannt":       {func(v url.Values) { v.Set("link_mode", "tailscale") }, "mode_invalid"},
	}
	for name, c := range cases {
		_, err := parseKioskTerminalForm(cfForm(c.mod))
		if got := kioskErrCode(err); err == nil || got != c.code {
			t.Errorf("%s: Code %q (Fehler %v), erwartet %q", name, got, err, c.code)
		}
	}
	// Ändern: Token leer = unverändert (beide leer erlaubt), Schlüssel leer = unverändert
	edit, err := parseKioskTerminalForm(cfForm(func(v url.Values) {
		v.Set("terminal_id", "6f1c0b8e-2d7a-4c1e-9f3b-0a1b2c3d4e5f")
		v.Del("api_key")
		v.Del("cf_client_id")
		v.Del("cf_client_secret")
	}))
	if err != nil || edit.CFClientID != "" || edit.CFClientSecret != "" {
		t.Errorf("Ändern ohne Token: %+v, %v", edit, err)
	}
	// Direktmodus unverändert: ohne link_mode, mit Fingerabdruck, Token wird ignoriert
	pin := strings.Repeat("ab", 32)
	d, err := parseKioskTerminalForm(url.Values{"name": {"T"}, "base_url": {"https://10.1.2.3:8443"}, "api_key": {testKioskKey},
		"pubkey_sha256": {withColons(pin)}, "cf_client_id": {testCFID}, "cf_client_secret": {testCFSecret}})
	if err != nil || d.LinkMode != kioskLinkDirect || d.Fingerprint != pin || d.CFClientID != "" || d.BaseURL != "https://10.1.2.3:8443" {
		t.Errorf("Direktmodus: %+v, %v", d, err)
	}
	if _, err := parseKioskTerminalForm(url.Values{"name": {"T"}, "base_url": {"https://10.1.2.3:8443"}, "api_key": {testKioskKey}}); kioskErrCode(err) != "fp_invalid" {
		t.Errorf("Direktmodus ohne Fingerabdruck: %v", err)
	}
	if _, err := parseKioskTerminalForm(url.Values{"name": {"T"}, "link_mode": {"direct"}, "base_url": {"https://terminal-halle.example.com"}, "api_key": {testKioskKey}, "pubkey_sha256": {pin}}); kioskErrCode(err) != "url_invalid" {
		t.Errorf("Direktmodus ohne Port: %v", err)
	}
}

// Wechsel von Adresse oder Kopplungsart: Schlüssel und Token müssen neu eingegeben werden.
func TestKioskCFKeyRequiredOnChange(t *testing.T) {
	const old = "https://terminal-halle.example.com"
	base := kioskTerminalInput{LinkMode: kioskLinkCloudflare, BaseURL: old}
	if err := kioskKeyRequiredMode(old, "", kioskLinkCloudflare, base); err != nil {
		t.Errorf("unverändert abgewiesen: %v", err)
	}
	moved := base
	moved.BaseURL = "https://anders.example.com"
	if got := kioskErrCode(kioskKeyRequiredMode(old, "", kioskLinkCloudflare, moved)); got != "key_required" {
		t.Errorf("neue Adresse ohne Schlüssel: %q", got)
	}
	moved.APIKey = testKioskKey
	if got := kioskErrCode(kioskKeyRequiredMode(old, "", kioskLinkCloudflare, moved)); got != "cf_required" {
		t.Errorf("neue Adresse mit Schlüssel, ohne Token: %q", got)
	}
	moved.CFClientID, moved.CFClientSecret = testCFID, testCFSecret
	if err := kioskKeyRequiredMode(old, "", kioskLinkCloudflare, moved); err != nil {
		t.Errorf("neue Adresse mit Schlüssel und Token abgewiesen: %v", err)
	}
	// direkt → Cloudflare, gleiche Adresse: trotzdem neu
	toCF := base
	if got := kioskErrCode(kioskKeyRequiredMode(old, strings.Repeat("ab", 32), kioskLinkDirect, toCF)); got != "key_required" {
		t.Errorf("direkt → Cloudflare ohne Schlüssel: %q", got)
	}
	toCF.APIKey = testKioskKey
	if got := kioskErrCode(kioskKeyRequiredMode(old, strings.Repeat("ab", 32), kioskLinkDirect, toCF)); got != "cf_required" {
		t.Errorf("direkt → Cloudflare ohne Token: %q", got)
	}
	// Cloudflare → direkt: neuer Schlüssel nötig (Fingerabdruck vom Formular)
	toDirect := kioskTerminalInput{LinkMode: kioskLinkDirect, BaseURL: old, Fingerprint: strings.Repeat("ab", 32)}
	if got := kioskErrCode(kioskKeyRequiredMode(old, "", kioskLinkCloudflare, toDirect)); got != "key_required" {
		t.Errorf("Cloudflare → direkt ohne Schlüssel: %q", got)
	}
	// alte Aufrufer ohne Kopplungsart verhalten sich wie vorher
	if err := kioskKeyRequired(old, "", kioskTerminalInput{BaseURL: old}); err != nil {
		t.Errorf("kioskKeyRequired unverändert: %v", err)
	}
}

// Kopfzeilen des Service-Tokens und der Terminal-Schlüssel gehen mit; kein Pinning.
func TestKioskCFClientSendsHeadersWithoutPinning(t *testing.T) {
	cs := startCFServer(t, reply(200, "application/json", `{"version":"0.1.9","terminal":"Halle 3","busy":false}`))
	c := newKioskCFClient(cs.URL, testKioskKey, testCFID, testCFSecret)
	st, err := c.status(context.Background())
	if err != nil || st.Terminal != "Halle 3" {
		t.Fatalf("status: %+v, %v", st, err)
	}
	if got := cs.header("CF-Access-Client-Id"); got != testCFID {
		t.Errorf("CF-Access-Client-Id: %q", got)
	}
	if got := cs.header("CF-Access-Client-Secret"); got != testCFSecret {
		t.Errorf("CF-Access-Client-Secret: %q", got)
	}
	if got := cs.header("Authorization"); got != "Bearer "+testKioskKey {
		t.Errorf("Terminal-Schlüssel zusätzlich: %q", got)
	}
	// Der Direktmodus schickt nie Token-Kopfzeilen und prüft weiter den Fingerabdruck
	f := &kioskFake{body: `{"version":"1","terminal":"x"}`}
	srv := startKioskFake(t, f)
	if _, err := newKioskClient(srv.URL, testKioskKey, kioskPin(srv)).status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := newKioskClient(srv.URL, testKioskKey, strings.Repeat("11", 32)).status(context.Background()); err == nil {
		t.Error("Direktmodus: falscher Fingerabdruck angenommen")
	}
}

// Ein unbekanntes Zertifikat wird im Cloudflare-Modus normal abgelehnt (keine Vertrauensausnahme).
func TestKioskCFClientVerifiesCertificateChain(t *testing.T) {
	cs := startCFServer(t, reply(200, "application/json", `{"version":"1"}`))
	kioskCFTestTLS = &tls.Config{MinVersion: tls.VersionTLS12} // Wurzel des Testservers nicht vertraut
	_, err := newKioskCFClient(cs.URL, testKioskKey, testCFID, testCFSecret).status(context.Background())
	if err == nil {
		t.Fatal("unbekanntes Zertifikat angenommen")
	}
	msg, ok := kioskStatusMessage(kioskStatus{}, err)
	if ok || !strings.Contains(msg, "Cloudflare ist nicht erreichbar") || !strings.Contains(msg, "Zertifikat") {
		t.Errorf("Meldung: %q", msg)
	}
	if cs.count() != 0 {
		t.Error("Anfrage trotz ungültigem Zertifikat gesendet")
	}
}

// Ohne Testausnahme sind Loopback und Firmennetz auch bei richtig eingetragener Adresse gesperrt (DNS-Rebinding).
func TestKioskCFClientBlocksPrivateTargets(t *testing.T) {
	cs := startCFServer(t, reply(200, "application/json", `{"version":"1"}`))
	kioskCFPolicy = outboundPublic
	_, err := newKioskCFClient(cs.URL, testKioskKey, testCFID, testCFSecret).status(context.Background())
	if err == nil || cs.count() != 0 {
		t.Fatalf("Loopback-Ziel erreicht: %v, %d Anfragen", err, cs.count())
	}
	msg, ok := kioskStatusMessage(kioskStatus{}, err)
	if ok || !strings.Contains(msg, "nicht erlaubt") {
		t.Errorf("Meldung: %q", msg)
	}
}

func TestKioskCFClassify(t *testing.T) {
	loc := func(l string) http.Header { return http.Header{"Location": {l}} }
	cases := []struct {
		name string
		code int
		hdr  http.Header
		body string
		want string
	}{
		{"403 Access", 403, nil, `<html>Forbidden</html>`, kioskCFAccess},
		{"403 auch mit JSON", 403, nil, `{"error":"x"}`, kioskCFAccess},
		{"401 ohne JSON", 401, nil, `Unauthorized`, kioskCFAccess},
		{"401 vom Terminal", 401, nil, `{"error":"unauthorized"}`, ""},
		{"302 zur Anmeldung", 302, loc("https://team.cloudflareaccess.com/cdn-cgi/access/login/x"), "", kioskCFAccess},
		{"302 Access-Pfad", 302, loc("/cdn-cgi/access/login"), "", kioskCFAccess},
		{"302 sonst", 302, loc("https://example.com/"), "", ""},
		{"200 Anmeldeseite", 200, nil, `<!DOCTYPE html><title>Sign in</title>`, kioskCFAccess},
		{"200 Terminal", 200, nil, `{"version":"1"}`, ""},
		{"502", 502, nil, `<html>Bad gateway</html>`, kioskCFTunnel},
		{"504", 504, nil, ``, kioskCFTunnel},
		{"520", 520, nil, ``, kioskCFTunnel},
		{"530 1033", 530, nil, `error code: 1033`, kioskCFTunnel},
		{"503 Cloudflare", 503, nil, `error code: 1015`, kioskCFTunnel},
		{"503 Terminal nicht bereit", 503, nil, `{"error":"Wartung"}`, ""},
		{"409 belegt", 409, nil, `{"status":"busy"}`, ""},
		{"422", 422, nil, `{"error":"x"}`, ""},
		{"429 Terminal", 429, nil, `{"error":"x"}`, ""},
	}
	for _, c := range cases {
		if got := kioskCFClass(c.code, c.hdr, []byte(c.body)); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

// „Verbindung prüfen“ und Befehle über Cloudflare: Meldungen unterscheiden Access, Tunnel und Terminal.
func TestKioskCFMessagesDistinguishAccessAndTunnel(t *testing.T) {
	type tc struct {
		name, ctype, body, loc string
		code                   int
		wantStatus             string
		wantKind               string
	}
	cases := []tc{
		{"Access 403", "text/html", `<html>Forbidden</html>`, "", 403, "Cloudflare Access hat die Anfrage abgewiesen", "cf_access"},
		{"Access Anmeldeseite", "text/html", `<html>Sign in</html>`, "", 200, "Cloudflare Access hat die Anfrage abgewiesen", "cf_access"},
		{"Access Umleitung", "text/html", ``, "https://x.cloudflareaccess.com/cdn-cgi/access/login/x", 302, "Cloudflare Access hat die Anfrage abgewiesen", "cf_access"},
		{"Tunnel 530", "text/plain", `error code: 1033`, "", 530, "Cloudflare erreicht das Terminal nicht", "cf_tunnel"},
		{"Tunnel 502", "text/html", `Bad gateway`, "", 502, "Cloudflare erreicht das Terminal nicht", "cf_tunnel"},
		{"Terminal-Schlüssel abgelehnt", "application/json", `{"error":"unauthorized"}`, "", 401, "Das Terminal hat den Schlüssel abgelehnt", "unauthorized"},
		{"Terminal belegt", "application/json", `{"status":"busy","hmi":"Presse 1"}`, "", 409, "", "busy"},
	}
	for _, c := range cases {
		cs := startCFServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", c.ctype)
			if c.loc != "" {
				w.Header().Set("Location", c.loc)
			}
			w.WriteHeader(c.code)
			_, _ = io.WriteString(w, c.body)
		})
		cl := newKioskCFClient(cs.URL, testKioskKey, testCFID, testCFSecret)
		if c.wantStatus != "" {
			msg, ok := kioskStatusMessage(cl.status(context.Background()))
			if ok || !strings.Contains(msg, c.wantStatus) {
				t.Errorf("%s: Prüfmeldung %q", c.name, msg)
			}
			for _, secret := range []string{testCFID, testCFSecret, testKioskKey} {
				if strings.Contains(msg, secret) {
					t.Errorf("%s: Prüfmeldung enthält ein Geheimnis", c.name)
				}
			}
		}
		out := cl.open(context.Background(), kioskOpenRequest{Mode: "view", Host: "10.9.8.7", Port: 5900}, "Halle 3")
		if out.OK || out.Kind != c.wantKind {
			t.Errorf("%s: Befehl Kind %q (Meldung %q), erwartet %q", c.name, out.Kind, out.Message, c.wantKind)
		}
		for _, secret := range []string{testCFID, testCFSecret, testKioskKey} {
			if strings.Contains(out.Message, secret) {
				t.Errorf("%s: Befehlsmeldung enthält ein Geheimnis", c.name)
			}
		}
	}
}

// Befehl „öffnen“ über Cloudflare klappt mit den Kopfzeilen und liefert „geöffnet“.
func TestKioskCFOpenOK(t *testing.T) {
	cs := startCFServer(t, reply(200, "application/json", `{"status":"opened"}`))
	out := newKioskCFClient(cs.URL, testKioskKey, testCFID, testCFSecret).open(context.Background(),
		kioskOpenRequest{Host: "10.9.8.7", Port: 5900, Password: "vnc", Mode: "view", Label: "A / B", User: "Maria"}, "Halle 3")
	if !out.OK || out.Kind != "opened" {
		t.Fatalf("Ergebnis: %+v", out)
	}
	if cs.header("CF-Access-Client-Id") != testCFID || cs.header("CF-Access-Client-Secret") != testCFSecret {
		t.Error("Token-Kopfzeilen fehlen beim Befehl")
	}
}

// Weiterleitungen werden nie verfolgt (Token bleibt beim eingetragenen Rechner).
func TestKioskCFNoRedirect(t *testing.T) {
	var other int
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other++ }))
	defer target.Close()
	cs := startCFServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	})
	_, _ = newKioskCFClient(cs.URL, testKioskKey, testCFID, testCFSecret).status(context.Background())
	if other != 0 {
		t.Error("Weiterleitung verfolgt")
	}
}

// Löschen: ungültige Kennung, laufender Befehl und htmx-Anfrage (ohne Datenbank bis zur Abweisung).
func TestKioskDeleteGuards(t *testing.T) {
	allow := func(string, string) bool { return true }
	h := kioskTestHandler(allow)
	r := chi.NewRouter()
	h.kioskRoutes(r)
	post := func(path string, hdr map[string]string) *httptest.ResponseRecorder {
		req := mwReq(path, url.Values{})
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	if rec := post("/core/settings/kiosk-terminals/kein-uuid/delete", nil); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=not_found") {
		t.Errorf("ungültige Kennung: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	tid := "6f1c0b8e-2d7a-4c1e-9f3b-0a1b2c3d4e5f"
	release, ok := kioskAcquire(tid)
	if !ok {
		t.Fatal("Sperre nicht frei")
	}
	rec := post("/core/settings/kiosk-terminals/"+tid+"/delete", nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=delete_busy") {
		t.Errorf("laufender Befehl: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// htmx: kein Redirect-Inhalt in den Teilbereich, sondern HX-Redirect auf die ganze Seite
	rec = post("/core/settings/kiosk-terminals/"+tid+"/delete", map[string]string{"HX-Request": "true"})
	if rec.Code != http.StatusNoContent || !strings.HasPrefix(rec.Header().Get("HX-Redirect"), "/core/settings/kiosk-terminals?err=delete_busy") {
		t.Errorf("htmx: %d %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	release()
	if kioskMessages["delete_busy"] == "" || kioskMessages["delete_in_use"] == "" {
		t.Error("Meldungstexte fehlen")
	}
}

func TestKioskCFMessageCodes(t *testing.T) {
	for _, code := range []string{"cf_url_invalid", "mode_invalid", "cf_missing", "cf_incomplete", "cf_invalid", "cf_required", "cf_unreadable", "delete_busy", "delete_in_use"} {
		if kioskMessages[code] == "" {
			t.Errorf("Meldung %q fehlt", code)
		}
	}
}

// Verwaltungsseite: Cloudflare-Terminal ohne Fingerabdruck, Token nur als „gesetzt“.
func TestKioskTerminalsPageRendersCloudflare(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	d := KioskTerminalsPageData{Terminals: []kioskTerminalView{
		{ID: "6f1c0b8e-2d7a-4c1e-9f3b-0a1b2c3d4e5f", Name: "Terminal Außenstelle", BaseURL: "https://terminal-halle.example.com", LinkMode: kioskLinkCloudflare, Cloudflare: true, HasCFToken: true, HasKey: true, Active: true},
		{ID: "7f1c0b8e-2d7a-4c1e-9f3b-0a1b2c3d4e5f", Name: "Terminal Ohne Token", BaseURL: "https://terminal-x.example.com", LinkMode: kioskLinkCloudflare, Cloudflare: true, HasKey: true, Active: true},
		{ID: "8f1c0b8e-2d7a-4c1e-9f3b-0a1b2c3d4e5f", Name: "Terminal Direkt", BaseURL: "https://10.1.2.3:8443", LinkMode: kioskLinkDirect, Fingerprint: pin, FingerprintColons: kioskColons(pin), HasKey: true, Active: true},
	}}
	out := renderPage(t, loadTestTemplates(t), "kiosk_terminals", d)
	for _, want := range []string{"Cloudflare", "Access-Token gesetzt", "Access-Token <span", "data-mode=\"cloudflare\"", "data-mode=\"direct\"",
		"name=\"link_mode\"", "name=\"cf_client_id\"", "name=\"cf_client_secret\"", "Client-Secret"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Count(out, "SHA-256 des öffentlichen Schlüssels") != 1 {
		t.Error("Fingerabdruck muss nur beim Direkt-Terminal stehen")
	}
	for _, secret := range []string{testCFID, testCFSecret, "hmik_A"} {
		if strings.Contains(out, secret) {
			t.Errorf("Seite zeigt ein Geheimnis: %s", secret)
		}
	}
}

// Migration 431: Spalten, Vorgabe „direct“, Prüfregel je Kopplungsart.
func TestKioskCFMigration(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "431_kiosk_cloudflare.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"ADD COLUMN IF NOT EXISTS link_mode TEXT NOT NULL DEFAULT 'direct'",
		"ADD COLUMN IF NOT EXISTS cf_client_id_enc TEXT NOT NULL DEFAULT ''",
		"ADD COLUMN IF NOT EXISTS cf_client_secret_enc TEXT NOT NULL DEFAULT ''",
		"CHECK (link_mode IN ('direct', 'cloudflare'))",
		"DROP CONSTRAINT IF EXISTS kiosk_terminals_pubkey_sha256_check",
		"link_mode = 'cloudflare' AND pubkey_sha256 = ''",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("Migration 431: %q fehlt", want)
		}
	}
}

// Die neuen Spalten sind als Geheimnisspalten eingetragen (Umschreiben auf das neue Verschlüsselungsformat).
func TestKioskCFSecretColumnsListed(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range secretColumns {
		if c.table == "kiosk_terminals" {
			seen[c.col] = true
		}
	}
	for _, col := range []string{"api_key_enc", "cf_client_id_enc", "cf_client_secret_enc"} {
		if !seen[col] {
			t.Errorf("secretColumns ohne kiosk_terminals.%s", col)
		}
	}
}
