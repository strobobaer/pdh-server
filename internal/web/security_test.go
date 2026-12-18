package web

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func secTestHandler() (*Handler, http.Handler) {
	h := &Handler{}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	return h, h.CORSMiddleware(h.SecurityMiddleware(ok))
}

func secReq(method, target string, hdr map[string]string, cookie bool) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader("a=b"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "pdh.example.org"
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	if cookie {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "tok"})
	}
	return r
}

// CSRF: erlaubte und verweigerte Fälle.
func TestCSRFDecisions(t *testing.T) {
	const pub = "https://pdh.example.org"
	cases := []struct {
		name   string
		method string
		path   string
		hdr    map[string]string
		cookie bool
		want   bool // true = abgewiesen
	}{
		{"same-origin mit Cookie", "POST", "/tickets", map[string]string{"Sec-Fetch-Site": "same-origin"}, true, false},
		{"none (Adressleiste)", "POST", "/tickets", map[string]string{"Sec-Fetch-Site": "none"}, true, false},
		{"cross-site mit Cookie", "POST", "/tickets", map[string]string{"Sec-Fetch-Site": "cross-site"}, true, true},
		{"same-site (andere Unterdomäne) mit Cookie", "POST", "/tickets", map[string]string{"Sec-Fetch-Site": "same-site"}, true, true},
		{"cross-site ohne Cookie", "POST", "/login", map[string]string{"Sec-Fetch-Site": "cross-site"}, false, false},
		{"altes Gerät ohne Kopfzeilen", "POST", "/tickets", nil, true, false},
		{"Origin passt zum Host", "POST", "/tickets", map[string]string{"Origin": "https://pdh.example.org"}, true, false},
		{"Origin fremd", "POST", "/tickets", map[string]string{"Origin": "https://evil.example.com"}, true, true},
		{"Origin null", "POST", "/tickets", map[string]string{"Origin": "null"}, true, true},
		{"Referer fremd ohne Origin", "POST", "/tickets", map[string]string{"Referer": "https://evil.example.com/x"}, true, true},
		{"Referer passt", "POST", "/tickets", map[string]string{"Referer": "https://pdh.example.org/tickets"}, true, false},
		{"DELETE cross-site", "DELETE", "/api/v1/things/1", map[string]string{"Sec-Fetch-Site": "cross-site"}, true, true},
		{"Bearer ohne Cookie", "POST", "/api/v1/things", map[string]string{"Authorization": "Bearer abc", "Origin": "https://evil.example.com"}, false, false},
		{"Bearer mit Cookie bleibt geprüft", "POST", "/api/v1/things", map[string]string{"Authorization": "Bearer abc", "Sec-Fetch-Site": "cross-site"}, true, true},
		{"App-Schnittstelle ausgenommen", "POST", "/api/app/v1/x", map[string]string{"Sec-Fetch-Site": "cross-site"}, true, false},
		{"KI-Zugang ausgenommen", "POST", "/mcp", map[string]string{"Sec-Fetch-Site": "cross-site"}, true, false},
		{"CSP-Meldung ausgenommen", "POST", "/security/csp-report", map[string]string{"Sec-Fetch-Site": "cross-site"}, true, false},
		{"Host des Proxys (Loopback) lässt Origin gelten", "POST", "/tickets", map[string]string{"Origin": "https://pdh.example.org"}, true, false},
	}
	for _, c := range cases {
		r := secReq(c.method, c.path, c.hdr, c.cookie)
		if got := csrfRefused(r, pub, nil); got != c.want {
			t.Errorf("%s: abgewiesen = %v, erwartet %v", c.name, got, c.want)
		}
	}
	// weiterer Rechnername aus der Liste
	r := secReq("POST", "/tickets", map[string]string{"Origin": "https://alias.example.org"}, true)
	if !csrfRefused(r, pub, nil) {
		t.Error("unbekannter Name muss abgewiesen werden")
	}
	if csrfRefused(r, pub, []string{"alias.example.org"}) {
		t.Error("eingetragener Rechnername muss durchgehen")
	}
	// X-Forwarded-Host zählt nur von einem Proxy im eigenen Netz
	r = secReq("POST", "/tickets", map[string]string{"Origin": "https://fwd.example.org", "X-Forwarded-Host": "fwd.example.org"}, true)
	r.RemoteAddr = "203.0.113.9:4444"
	if !csrfRefused(r, pub, nil) {
		t.Error("X-Forwarded-Host von außen darf nicht vertraut werden")
	}
	r.RemoteAddr = "10.0.0.5:4444"
	if csrfRefused(r, pub, nil) {
		t.Error("X-Forwarded-Host vom eigenen Proxy muss gelten")
	}
}

func TestSecurityMiddlewareRefusesAndPasses(t *testing.T) {
	_, hnd := secTestHandler()
	w := httptest.NewRecorder()
	hnd.ServeHTTP(w, secReq("POST", "/tickets", map[string]string{"Sec-Fetch-Site": "cross-site"}, true))
	if w.Code != http.StatusForbidden {
		t.Fatalf("fremde Seite: %d, erwartet 403", w.Code)
	}
	w = httptest.NewRecorder()
	hnd.ServeHTTP(w, secReq("POST", "/tickets", map[string]string{"Sec-Fetch-Site": "same-origin"}, true))
	if w.Code != http.StatusOK {
		t.Fatalf("eigene Seite: %d, erwartet 200", w.Code)
	}
	w = httptest.NewRecorder()
	hnd.ServeHTTP(w, secReq("GET", "/tickets", map[string]string{"Sec-Fetch-Site": "cross-site"}, true))
	if w.Code != http.StatusOK {
		t.Fatalf("GET wird nie geprüft: %d", w.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := &Handler{}
	own := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/eigen" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
		}
	})
	hnd := h.SecurityMiddleware(own)

	w := httptest.NewRecorder()
	hnd.ServeHTTP(w, httptest.NewRequest("GET", "http://pdh.example.org/", nil))
	hd := w.Header()
	for k, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "same-origin"} {
		if hd.Get(k) != want {
			t.Errorf("%s = %q, erwartet %q", k, hd.Get(k), want)
		}
	}
	if !strings.Contains(hd.Get("Permissions-Policy"), "camera=(self)") {
		t.Errorf("Permissions-Policy lässt die Kamera nicht zu: %q", hd.Get("Permissions-Policy"))
	}
	if hd.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS nur über https")
	}
	// Vorgabe (seit 0.82.278): nur das Einbetten wird durchgesetzt, alles Übrige nur gemeldet
	if hd.Get("Content-Security-Policy") != "frame-ancestors 'self'" {
		t.Errorf("Vorgabe setzt nur frame-ancestors durch: %q", hd.Get("Content-Security-Policy"))
	}
	if hd.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("X-Frame-Options ohne fremde Einbetter: %q", hd.Get("X-Frame-Options"))
	}
	ro := hd.Get("Content-Security-Policy-Report-Only")
	if !strings.Contains(ro, "frame-ancestors 'self'") || !strings.Contains(ro, "report-uri /security/csp-report") || !strings.Contains(ro, "base-uri 'self'") || strings.Contains(ro, "script-src") {
		t.Errorf("Report-Only: %q", ro)
	}

	// HSTS ist nach Vorgabe aus (Terminals über http) und nur mit eigenem Schalter an
	r := httptest.NewRequest("GET", "http://pdh.example.org/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	hnd.ServeHTTP(w, r)
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS ist nach Vorgabe aus")
	}
	h.sec.cfg = parseSecConfig(map[string]string{keySecHSTS: "on"})
	h.sec.at = time.Now()
	// https über den eigenen Proxy
	r = httptest.NewRequest("GET", "http://pdh.example.org/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	hnd.ServeHTTP(w, r)
	if !strings.Contains(w.Header().Get("Strict-Transport-Security"), "max-age=") {
		t.Error("HSTS über https fehlt")
	}
	// X-Forwarded-Proto von außen zählt nicht
	r = httptest.NewRequest("GET", "http://pdh.example.org/", nil)
	r.RemoteAddr = "203.0.113.9:5000"
	r.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	hnd.ServeHTTP(w, r)
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Error("X-Forwarded-Proto von außen darf kein HSTS auslösen")
	}

	// eigene Kopfzeilen der Seite bleiben
	w = httptest.NewRecorder()
	hnd.ServeHTTP(w, httptest.NewRequest("GET", "http://pdh.example.org/eigen", nil))
	if w.Header().Get("Content-Security-Policy") != "default-src 'none'" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("eigene Kopfzeilen überschrieben: %v", w.Header())
	}
}

func TestSecurityConfigModes(t *testing.T) {
	h := &Handler{}
	h.sec.cfg = parseSecConfig(map[string]string{keySecCSP: "enforce", keySecFrame: "https://cloud.example.org\nunsinn", keySecHSTS: "off"})
	h.sec.at = time.Now()
	w := httptest.NewRecorder()
	h.SecurityMiddleware(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "object-src 'self'") || !strings.Contains(csp, "https://cloud.example.org") || strings.Contains(csp, "unsinn") {
		t.Errorf("enforce: %q", csp)
	}
	if w.Header().Get("Content-Security-Policy-Report-Only") != "" {
		t.Error("enforce schickt keinen Report-Only")
	}
	h.sec.cfg = parseSecConfig(map[string]string{keySecCSP: "off"})
	w = httptest.NewRecorder()
	h.SecurityMiddleware(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Header().Get("Content-Security-Policy") != "" || w.Header().Get("Content-Security-Policy-Report-Only") != "" {
		t.Error("aus: keine CSP-Kopfzeile")
	}
	// Notbremse: CSRF aus
	h.sec.cfg = parseSecConfig(map[string]string{keySecCSRF: "off"})
	w = httptest.NewRecorder()
	h.SecurityMiddleware(http.NotFoundHandler()).ServeHTTP(w, secReq("POST", "/tickets", map[string]string{"Sec-Fetch-Site": "cross-site"}, true))
	if w.Code == http.StatusForbidden {
		t.Error("CSRF aus: Anfrage darf nicht abgewiesen werden")
	}
}

func TestParseSecConfigDefaults(t *testing.T) {
	c := parseSecConfig(nil)
	if !c.CSRF || c.CSP != "frame" || c.HSTS || c.HealthAll || c.BodyMB != 5 || c.BoardPick != "" || c.BoardPublic != "" || c.BoardOutside != "" {
		t.Errorf("Vorgaben: %+v", c)
	}
	c = parseSecConfig(map[string]string{keySecBodyMB: "abc", keySecCSP: "quatsch"})
	if c.BodyMB != 5 || c.CSP != "frame" {
		t.Errorf("ungültige Werte fallen auf die Vorgabe: %+v", c)
	}
	if o := cleanOrigin("https://Cloud.Example.org:8443/"); o != "https://cloud.example.org:8443" {
		t.Errorf("cleanOrigin = %q", o)
	}
	for _, bad := range []string{"ftp://x", "https://x/pfad", "https://*.x", "https://u:p@x", "x", "https://x?y=1", "https://x;script"} {
		if cleanOrigin(bad) != "" {
			t.Errorf("cleanOrigin(%q) muss ungültig sein", bad)
		}
	}
}

func TestCORS(t *testing.T) {
	h := &Handler{}
	h.sec.cfg = parseSecConfig(map[string]string{keySecCORS: "https://tool.example.org"})
	h.sec.at = time.Now()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	hnd := h.CORSMiddleware(next)
	do := func(method, path, origin string, preflight bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if preflight {
			r.Header.Set("Access-Control-Request-Method", "POST")
		}
		w := httptest.NewRecorder()
		hnd.ServeHTTP(w, r)
		return w
	}
	// kein Stern mehr für normale Wege
	if v := do("GET", "/api/v1/faults", "https://evil.example.com", false).Header().Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("fremde Herkunft bekommt CORS: %q", v)
	}
	if v := do("GET", "/", "", false).Header().Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("ohne Origin keine CORS-Kopfzeile: %q", v)
	}
	// App-Schnittstelle offen (Zugangsschlüssel statt Cookie)
	w := do("GET", "/api/app/v1/me", "https://irgendwo.example.com", false)
	if w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("App: %v", w.Header())
	}
	// eingetragene Herkunft
	w = do("GET", "/api/v1/faults", "https://tool.example.org", false)
	if w.Header().Get("Access-Control-Allow-Origin") != "https://tool.example.org" || w.Header().Get("Vary") == "" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("eingetragen: %v", w.Header())
	}
	// Preflight: nur für erlaubte Herkünfte beantwortet
	if w = do("OPTIONS", "/api/v1/faults", "https://tool.example.org", true); w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Errorf("Preflight erlaubt: %d %v", w.Code, w.Header())
	}
	if w = do("OPTIONS", "/api/v1/faults", "https://evil.example.com", true); w.Header().Get("Access-Control-Allow-Origin") != "" || w.Code == http.StatusNoContent {
		t.Errorf("Preflight fremd: %d %v", w.Code, w.Header())
	}
	// ähnlicher Name ohne Eintrag
	if v := do("GET", "/api/v1/faults", "https://tool.example.org.evil.com", false).Header().Get("Access-Control-Allow-Origin"); v != "" {
		t.Errorf("Nachahmer bekommt CORS: %q", v)
	}
}

func TestBodyLimit(t *testing.T) {
	h := &Handler{}
	h.sec.cfg = parseSecConfig(map[string]string{keySecBodyMB: "1"})
	h.sec.at = time.Now()
	read := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4<<20)
		n := 0
		for {
			m, err := r.Body.Read(buf[n:])
			n += m
			if err != nil {
				if err.Error() == "EOF" {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusRequestEntityTooLarge)
				}
				return
			}
		}
	})
	hnd := h.SecurityMiddleware(read)
	do := func(path, ct string, size int) int {
		r := httptest.NewRequest("POST", path, strings.NewReader(strings.Repeat("a", size)))
		r.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		hnd.ServeHTTP(w, r)
		return w.Code
	}
	if c := do("/api/v1/things", "application/json", 2<<20); c != http.StatusRequestEntityTooLarge {
		t.Errorf("zu großes JSON: %d", c)
	}
	if c := do("/api/v1/things", "application/json", 100); c != http.StatusOK {
		t.Errorf("kleines JSON: %d", c)
	}
	if c := do("/inventory/1/photo", "multipart/form-data; boundary=x", 2<<20); c != http.StatusOK {
		t.Errorf("Uploads haben eigene Grenzen: %d", c)
	}
	if c := do("/terminal/assistent/stoerung", "application/x-www-form-urlencoded", 2<<20); c != http.StatusOK {
		t.Errorf("Terminal-Fotos ausgenommen: %d", c)
	}
}

func TestHealthDetailAllowed(t *testing.T) {
	h := &Handler{}
	h.sec.cfg = defaultSecConfig()
	h.sec.at = time.Now()
	mk := func(remote string, hdr map[string]string) *http.Request {
		r := httptest.NewRequest("GET", "/health", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return r
	}
	cases := []struct {
		name string
		r    *http.Request
		want bool
	}{
		{"pdh-ha lokal", mk("127.0.0.1:1000", nil), true},
		{"Update-Agent oder Zeuge im Firmennetz", mk("10.10.0.231:1000", nil), true},
		{"Docker-Netz", mk("172.18.0.4:1000", nil), true},
		{"Tailnet", mk("100.101.1.1:1000", nil), true},
		{"nginx mit Absender im Haus", mk("127.0.0.1:1000", map[string]string{"X-Forwarded-For": "192.168.1.20"}), true},
		{"nginx mit öffentlichem Absender", mk("127.0.0.1:1000", map[string]string{"X-Forwarded-For": "198.51.100.7"}), false},
		{"Cloudflare-Tunnel", mk("127.0.0.1:1000", map[string]string{"X-Forwarded-For": "10.0.0.3", "CF-Connecting-IP": "10.0.0.3"}), false},
		{"öffentlich direkt", mk("198.51.100.7:1000", nil), false},
		{"fremde Kopfzeilen", mk("10.0.0.2:1000", map[string]string{"X-Forwarded-For": "10.0.0.9"}), false},
	}
	for _, c := range cases {
		if got := h.HealthDetailAllowed(c.r); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
	h.sec.cfg = parseSecConfig(map[string]string{keySecHealth: "alle"})
	if !h.HealthDetailAllowed(mk("198.51.100.7:1000", nil)) {
		t.Error("Schalter „alle“ zeigt Details überall")
	}
}

func TestOpenRedirectsRefused(t *testing.T) {
	for _, bad := range []string{"//evil.example.com", "/\\evil.example.com", "https://evil.example.com", "/a\tb", "/a\nb", "\\\\evil", "javascript:alert(1)", "/x\\y"} {
		if got := safeBack(bad, "/ok"); got != "/ok" {
			t.Errorf("safeBack(%q) = %q", bad, got)
		}
		if _, ok := localPath(bad); ok {
			t.Errorf("localPath(%q) muss abweisen", bad)
		}
	}
	if got := safeBack("/inventory?tab=x", "/ok"); got != "/inventory?tab=x" {
		t.Errorf("gültiger Pfad: %q", got)
	}
}

func TestCSPReportParsing(t *testing.T) {
	legacy := `{"csp-report":{"document-uri":"https://pdh.example.org/x","effective-directive":"object-src","blocked-uri":"https://cdn.evil.example.com/a/b?c=d"}}`
	got := parseCSPReports([]byte(legacy))
	if len(got) != 1 || got[0].Directive != "object-src" || got[0].Blocked != "https://cdn.evil.example.com" {
		t.Errorf("altes Format: %+v", got)
	}
	modern := `[{"type":"csp-violation","body":{"effectiveDirective":"base-uri","blockedURL":"inline"}},{"type":"network-error","body":{}}]`
	got = parseCSPReports([]byte(modern))
	if len(got) != 1 || got[0].Directive != "base-uri" || got[0].Blocked != "inline" {
		t.Errorf("neues Format: %+v", got)
	}
	if len(parseCSPReports([]byte("kaputt"))) != 0 {
		t.Error("Unlesbares liefert nichts")
	}
	if cspDirective("Script-Src 'self'") != "script-src" || cspDirective("<b>") != "b" || cspDirective("") != "unbekannt" {
		t.Error("cspDirective")
	}
}

func TestSecurityPageRenders(t *testing.T) {
	for _, nf := range []bool{true, false} {
		d := SecurityData{Cfg: *defaultSecConfig(), OwnOrigins: "'self'", Exempt: csrfExemptPaths,
			Rows: []secStatusRow{{"ok", "A", "b"}, {"bad", "C", "d"}}, CSPTop: []secCSPRow{{"object-src", "inline", 3}}, CSPReports7: 3}
		d.Title = "Security"
		d.Look = d.Brand.DefaultLook()
		d.NewFrame = nf
		out := renderFrameForTest(t, "security", d)
		if !strings.Contains(out, `name="csrf"`) || !strings.Contains(out, "object-src") {
			t.Errorf("NewFrame=%v: Seite unvollständig", nf)
		}
		if got := strings.Contains(out, "data-settings-form"); got != nf {
			t.Errorf("NewFrame=%v: data-settings-form = %v", nf, got)
		}
		if got := strings.Contains(out, `<i class="ti ti-device-floppy"></i> Speichern</button>`); got == nf {
			t.Errorf("NewFrame=%v: eigener Speichern-Knopf = %v", nf, got)
		}
	}
}

func TestSecurityRoutePermission(t *testing.T) {
	found := false
	for _, r := range gateRules {
		if r.perm == permSecurity {
			found = true
		}
	}
	if !found {
		t.Error("die Schreibwege der Seite Security brauchen eine Regel im Gate")
	}
}

// W3: Meldungen werden nur im Speicher gesammelt; Begrenzung je /64 und insgesamt.
func TestCSPCollectorLimits(t *testing.T) {
	h := &Handler{}
	req := func(addr string) *http.Request {
		r := httptest.NewRequest("POST", secReportPath, nil)
		r.RemoteAddr = addr
		return r
	}
	// IPv6: alle Adressen eines /64 teilen sich die Grenze
	ok := 0
	for i := 0; i < 100; i++ {
		if h.cspRateOK(req("[2001:db8:1:2::" + strconv.Itoa(i+1) + "]:5000")) {
			ok++
		}
	}
	if ok != secCSPPerMinute {
		t.Errorf("je /64 %d erlaubt, erwartet %d", ok, secCSPPerMinute)
	}
	// insgesamt
	h = &Handler{}
	ok = 0
	for i := 0; i < secCSPGlobalPerMinute+200; i++ {
		if h.cspRateOK(req("[2001:db8:" + strconv.FormatInt(int64(i+1), 16) + "::1]:5000")) {
			ok++
		}
	}
	if ok != secCSPGlobalPerMinute {
		t.Errorf("insgesamt %d erlaubt, erwartet %d", ok, secCSPGlobalPerMinute)
	}
	// Sammeln im Speicher: ohne Datenbank bleibt alles im Puffer, höchstens secCSPMaxKeys Arten
	h = &Handler{}
	h.sec.cspFlushAt = time.Now()
	for i := 0; i < secCSPMaxKeys+50; i++ {
		h.cspStore("img-src", "https://h"+strconv.Itoa(i)+".example")
	}
	if n := len(h.sec.cspBuf); n != secCSPMaxKeys {
		t.Errorf("Puffer %d Arten, erwartet %d", n, secCSPMaxKeys)
	}
	h.cspStore("img-src", "https://h0.example")
	if h.sec.cspBuf[[2]string{"img-src", "https://h0.example"}] != 2 {
		t.Error("bekannte Art zählt weiter")
	}
}

// W2: Leitstand-Schalter kennen „nicht festgelegt“.
func TestBoardSwitchesTriState(t *testing.T) {
	c := parseSecConfig(map[string]string{keyBoardPick: "1", keyBoardPub: "0", keyBoardOuter: "on"})
	if c.BoardPick != "1" || c.BoardPublic != "0" || c.BoardOutside != "" {
		t.Errorf("%+v", c)
	}
}

// K1: Eine Abfrage hält andere Anfragen nicht auf.
func TestSecCfgDoesNotBlockWhileLoading(t *testing.T) {
	h := &Handler{}
	h.sec.cfg = defaultSecConfig()
	h.sec.at = time.Now().Add(-time.Hour)
	h.sec.loading = true
	done := make(chan struct{})
	go func() { _ = h.secCfg(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("secCfg wartet während einer laufenden Abfrage")
	}
}

// Die Leitstand-Schalter werden als "1"/"0" gespeichert und so gelesen wie appsettings.GetInt (strconv.Atoi);
// "nicht festgelegt" = kein Eintrag. Sobald Paket 2 gemergt ist, hier zusätzlich boardGuestMode und
// boardPickWithoutCardAllowed gegen dieselben Werte prüfen.
func TestBoardSwitchesReadLikeGetInt(t *testing.T) {
	for _, form := range []string{"1", "0"} {
		v := secTriState(form)
		n, err := strconv.Atoi(v) // der Leseweg von appsettings.GetInt
		if err != nil || strconv.Itoa(n) != form {
			t.Errorf("%q wird %q und liest sich nicht als Zahl", form, v)
		}
	}
	for _, form := range []string{"", "on", "off", "2", "ja"} {
		if secTriState(form) != "" {
			t.Errorf("%q muss „nicht festgelegt“ sein", form)
		}
	}
}

// Sicherheitspaket 6b: Vorgabe „frame“ setzt das Einbetten durch; eigene Wahl und fremde Einbetter bleiben
// unberührt.
func TestSecurityFrameDefaultAndChoice(t *testing.T) {
	serve := func(vals map[string]string) http.Header {
		h := &Handler{}
		h.sec.cfg = parseSecConfig(vals)
		h.sec.at = time.Now()
		w := httptest.NewRecorder()
		h.SecurityMiddleware(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "http://pdh.example.org/", nil))
		return w.Header()
	}
	// ein fremder Einbetter: frame-ancestors nennt ihn, X-Frame-Options würde ihn sperren und fehlt deshalb
	hd := serve(map[string]string{keySecFrame: "https://cloud.example.org"})
	if csp := hd.Get("Content-Security-Policy"); csp != "frame-ancestors 'self' https://cloud.example.org" {
		t.Errorf("Vorgabe mit Einbetter: %q", csp)
	}
	if hd.Get("X-Frame-Options") != "" {
		t.Errorf("X-Frame-Options sperrte den erlaubten Einbetter: %q", hd.Get("X-Frame-Options"))
	}
	// eigene Wahl „nur melden“ bleibt: nichts wird durchgesetzt
	hd = serve(map[string]string{keySecCSP: "report"})
	if hd.Get("Content-Security-Policy") != "" || hd.Get("X-Frame-Options") != "" || hd.Get("Content-Security-Policy-Report-Only") == "" {
		t.Errorf("gewählt „nur melden“: %v", hd)
	}
	// „Durchsetzen“ setzt auch X-Frame-Options, „Aus“ nichts
	if hd = serve(map[string]string{keySecCSP: "enforce"}); hd.Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(hd.Get("Content-Security-Policy"), "object-src") {
		t.Errorf("enforce: %v", hd)
	}
	if hd = serve(map[string]string{keySecCSP: "off"}); hd.Get("X-Frame-Options") != "" || hd.Get("Content-Security-Policy") != "" {
		t.Errorf("aus: %v", hd)
	}
}