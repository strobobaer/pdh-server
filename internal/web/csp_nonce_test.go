package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func nonceServe(t *testing.T, mode string, write func(w http.ResponseWriter), req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	h := &Handler{}
	h.sec.cfg = defaultSecConfig()
	h.sec.cfg.CSPScript = mode
	h.sec.at = time.Now()
	rec := httptest.NewRecorder()
	h.SecurityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { write(w) })).ServeHTTP(rec, req)
	return rec
}

func TestNonceWriterRewritesScriptTags(t *testing.T) {
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Accept", "text/html")
	rec := nonceServe(t, cspScriptReport, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "99")
		// absichtlich in Stücken, die mitten im Stichwort enden
		for _, p := range []string{"<p>a</p><scr", "ipt>var a=1;</scr", "ipt><SCRIPT src=\"/a.js\"></script><scri", "pt\n>x</script><scripts-no>", "<script"} {
			_, _ = w.Write([]byte(p))
		}
	}, req)
	body := rec.Body.String()
	pol := rec.Header().Values("Content-Security-Policy-Report-Only")
	var nonce string
	for _, p := range pol {
		if i := strings.Index(p, "'nonce-"); i >= 0 {
			nonce = p[i+len("'nonce-") : i+len("'nonce-")+22]
		}
	}
	if nonce == "" {
		t.Fatalf("keine Nonce in der Regel: %v", pol)
	}
	if got := strings.Count(body, ` nonce="`+nonce+`"`); got != 3 {
		t.Errorf("%d Nonces im Text, will 3: %q", got, body)
	}
	if strings.Contains(body, "<scripts-no nonce") {
		t.Errorf("fremdes Tag mit Nonce versehen: %q", body)
	}
	if !strings.HasSuffix(body, "<script") {
		t.Errorf("zurückgehaltenes Ende fehlt: %q", body)
	}
	if rec.Header().Get("Content-Length") != "" {
		t.Error("Content-Length bleibt stehen")
	}
	if !strings.Contains(strings.Join(pol, "|"), "script-src-elem 'self'") || strings.Contains(strings.Join(pol, "|"), "script-src-attr") {
		t.Errorf("Regel im Modus report: %v", pol)
	}
}

func TestNonceWriterModes(t *testing.T) {
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Accept", "text/html")
	html := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<script>1</script>"))
	}
	if rec := nonceServe(t, cspScriptReportAll, html, req); !strings.Contains(strings.Join(rec.Header().Values("Content-Security-Policy-Report-Only"), "|"), "script-src-attr 'none'") {
		t.Errorf("report-all ohne script-src-attr: %v", rec.Header())
	}
	rec := nonceServe(t, cspScriptOff, html, req)
	if strings.Contains(rec.Body.String(), "nonce") || strings.Contains(strings.Join(rec.Header().Values("Content-Security-Policy-Report-Only"), "|"), "script-src-elem") {
		t.Errorf("aus: trotzdem umgeschrieben: %v %q", rec.Header(), rec.Body.String())
	}
	// die Regel wird nie durchgesetzt: keine Content-Security-Policy mit script-src
	rec = nonceServe(t, cspScriptReportAll, html, req)
	for _, p := range rec.Header().Values("Content-Security-Policy") {
		if strings.Contains(p, "script-src") {
			t.Errorf("Skript-Regel wird durchgesetzt: %q", p)
		}
	}
}

func TestNonceWriterLeavesOtherResponsesAlone(t *testing.T) {
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Accept", "*/*")
	cases := map[string]func(w http.ResponseWriter){
		"json": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"a":"<script>"}`))
		},
		"eigene Regel": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
			_, _ = w.Write([]byte("<script>1</script>"))
		},
		"komprimiert": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write([]byte("<script>1</script>"))
		},
		"ohne Typ, Text": func(w http.ResponseWriter) { _, _ = w.Write([]byte("plain <script>")) },
	}
	for name, fn := range cases {
		rec := nonceServe(t, cspScriptReport, fn, req)
		if strings.Contains(rec.Body.String(), "nonce") {
			t.Errorf("%s: umgeschrieben: %q", name, rec.Body.String())
		}
		if strings.Contains(strings.Join(rec.Header().Values("Content-Security-Policy-Report-Only"), "|"), "script-src-elem") {
			t.Errorf("%s: Regel gesetzt", name)
		}
	}
	// ohne Typ, aber HTML erkannt (Sniffing)
	rec := nonceServe(t, cspScriptReport, func(w http.ResponseWriter) { _, _ = w.Write([]byte("<!DOCTYPE html><html><script>1</script></html>")) }, req)
	if !strings.Contains(rec.Body.String(), "<script nonce=") {
		t.Errorf("HTML ohne Typ nicht umgeschrieben: %q", rec.Body.String())
	}
}

func TestNonceWanted(t *testing.T) {
	mk := func(method, path string, hd map[string]string) *http.Request {
		r := httptest.NewRequest(method, path, nil)
		for k, v := range hd {
			r.Header.Set(k, v)
		}
		return r
	}
	for _, c := range []struct {
		r    *http.Request
		want bool
	}{
		{mk("GET", "/tickets", map[string]string{"Accept": "text/html,application/xhtml+xml"}), true},
		{mk("GET", "/tickets/1", map[string]string{"HX-Request": "true", "Accept": "*/*"}), true},
		{mk("GET", "/uploads/a.html", map[string]string{"Accept": "text/html"}), false},
		{mk("GET", "/api/v1/x", nil), false},
		{mk("GET", "/grafana/d/1", map[string]string{"Accept": "text/html"}), false},
		{mk("GET", "/events", map[string]string{"Accept": "text/event-stream"}), false},
		{mk("GET", "/ws", map[string]string{"Upgrade": "websocket", "Accept": "*/*"}), false},
		{mk("DELETE", "/x", map[string]string{"Accept": "text/html"}), false},
		{mk("GET", "/chat/api/bootstrap", map[string]string{"Accept": "text/html"}), false},
	} {
		if got := cspNonceWanted(c.r); got != c.want {
			t.Errorf("%s %s: %v, will %v", c.r.Method, c.r.URL.Path, got, c.want)
		}
	}
}

func TestSecParseCSPScript(t *testing.T) {
	if got := parseSecConfig(nil).CSPScript; got != cspScriptReport {
		t.Errorf("Vorgabe %q", got)
	}
	for _, v := range []string{cspScriptOff, cspScriptReportAll} {
		if got := parseSecConfig(map[string]string{keySecScript: v}).CSPScript; got != v {
			t.Errorf("%q gelesen als %q", v, got)
		}
	}
	// „enforce“ gibt es für die Skript-Regel nicht: ungültige Werte fallen auf die Vorgabe zurück
	if got := parseSecConfig(map[string]string{keySecScript: "enforce"}).CSPScript; got != cspScriptReport {
		t.Errorf("enforce gelesen als %q", got)
	}
}

// Sicherheitspaket 8 (Dateien): Startfall, Notbremse, Kopfzeilen der Ablehnungen.
func TestSecFallbackEnforcesUploads(t *testing.T) {
	if got := secFallbackConfig().Uploads; got != "enforce" {
		t.Errorf("Startfall ohne lesbare Einstellung: %q, will enforce", got)
	}
}

func TestUploadsOffStillPrivateCache(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ticket", "x", "a.png")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("x"), 0o644)
	h := &Handler{}
	h.sec.cfg = defaultSecConfig()
	h.sec.cfg.Uploads = "off"
	h.sec.at = time.Now()
	rec := httptest.NewRecorder()
	h.UploadsHandler(dir).ServeHTTP(rec, httptest.NewRequest("GET", "/uploads/ticket/x/a.png", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("Notbremse: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestUploadsEnforceDeniesWithoutCache(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ticket", "x", "a.png")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("x"), 0o644)
	h := &Handler{} // ohne Datenbank: nicht prüfbar
	h.sec.cfg = defaultSecConfig()
	h.sec.cfg.Uploads = "enforce"
	h.sec.at = time.Now()
	rec := httptest.NewRecorder()
	h.UploadsHandler(dir).ServeHTTP(rec, httptest.NewRequest("GET", "/uploads/ticket/x/a.png", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Cache-Control") != "private, no-store" || rec.Header().Get("Retry-After") == "" {
		t.Errorf("nicht prüfbar: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}
