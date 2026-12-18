package web

import (
	"crypto/tls"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Anhänge unter /uploads: fester Typ je Endung, nosniff, Schutz-CSP, Download für alles außer Bilder und PDF.
func TestUploadsHeadersPerExtension(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		file, mime string
		inline     bool
	}{
		{"a.jpg", "image/jpeg", true}, {"a.JPEG", "image/jpeg", true}, {"a.png", "image/png", true},
		{"a.gif", "image/gif", true}, {"a.webp", "image/webp", true}, {"a.pdf", "application/pdf", true},
		{"a.txt", "text/plain; charset=utf-8", false}, {"a.csv", "text/plain; charset=utf-8", false},
		{"a.url", "application/octet-stream", false}, {"a.webloc", "application/octet-stream", false},
		{"a.svg", "application/octet-stream", false}, {"a.html", "application/octet-stream", false},
		{"a.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", false},
		{"a.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", false},
		{"noext", "application/octet-stream", false},
		{"x.jpg.html", "application/octet-stream", false}, {"A.HTML", "application/octet-stream", false}, {"B.PDF", "application/pdf", true},
	}
	h := UploadsHandler(dir)
	for _, c := range cases {
		// Inhalt sieht aus wie HTML: der Typ darf nie daraus geraten werden
		if err := os.WriteFile(filepath.Join(dir, "x", c.file), []byte("<html><script>alert(1)</script></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/uploads/x/"+c.file, nil))
		if w.Code != 200 {
			t.Fatalf("%s: Status %d", c.file, w.Code)
		}
		if got := w.Header().Get("Content-Type"); got != c.mime {
			t.Errorf("%s: Content-Type %q, erwartet %q", c.file, got, c.mime)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: nosniff fehlt", c.file)
		}
		csp := w.Header().Get("Content-Security-Policy")
		if c.mime == "application/pdf" {
			if csp != "" {
				t.Errorf("%s: PDF ohne eigene CSP erwartet, ist %q", c.file, csp)
			}
		} else if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "sandbox") {
			t.Errorf("%s: CSP fehlt oder ohne sandbox: %q", c.file, csp)
		}
		disp := w.Header().Get("Content-Disposition")
		if c.inline && disp != "" {
			t.Errorf("%s: sollte angezeigt werden, Disposition %q", c.file, disp)
		}
		if !c.inline && disp != "attachment" {
			t.Errorf("%s: sollte Download sein, Disposition %q", c.file, disp)
		}
	}
}

// HEAD und Range tragen dieselben Schutz-Kopfzeilen.
func TestUploadsHeadersHeadAndRange(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "x"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "x", "a.txt"), []byte("0123456789"), 0o644)
	h := UploadsHandler(dir)
	for _, m := range []string{"HEAD", "GET"} {
		r := httptest.NewRequest(m, "/uploads/x/a.txt", nil)
		if m == "GET" {
			r.Header.Set("Range", "bytes=0-3")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Disposition") != "attachment" ||
			w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: Kopfzeilen %v (Status %d)", m, w.Header(), w.Code)
		}
	}
}

func cookieByName(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Sitzungs-Cookie und Rückkehr-Token: immer HttpOnly; Secure nur bei Verschlüsselung (TLS oder Proxy auf Loopback).
func TestSessionCookieAttributes(t *testing.T) {
	cases := []struct {
		name   string
		remote string
		proto  string
		tls    bool
		secure bool
	}{
		{"http direkt", "10.10.0.5:5000", "", false, false},
		{"tls", "203.0.113.9:5000", "", true, true},
		{"proxy loopback https", "127.0.0.1:5000", "https", false, true},
		{"proxy loopback v6 https", "[::1]:5000", "HTTPS", false, true},
		{"proxy loopback http", "127.0.0.1:5000", "http", false, false},
		{"fremder Absender behauptet https", "203.0.113.9:5000", "https", false, false},
		{"privater Absender behauptet https", "10.10.0.5:5000", "https", false, false},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if got := requestIsHTTPS(r); got != c.secure {
			t.Errorf("%s: requestIsHTTPS = %v", c.name, got)
		}
		w := httptest.NewRecorder()
		setSessionCookie(w, r, &http.Cookie{Value: "tok", Path: "/", MaxAge: 60})
		ck := cookieByName(w, sessionCookieName)
		if ck == nil || !ck.HttpOnly || ck.Secure != c.secure {
			t.Errorf("%s: Sitzungs-Cookie %+v", c.name, ck)
		}
		w = httptest.NewRecorder()
		setReturnCookie(w, r, "rtok", 60)
		ck = cookieByName(w, "pdh_return_token")
		if ck == nil || !ck.HttpOnly || ck.Secure != c.secure || ck.Value != "rtok" {
			t.Errorf("%s: Rückkehr-Cookie %+v", c.name, ck)
		}
	}
}

// Wächter: Skripte und Vorlagen lesen das Sitzungs-Cookie nie (es ist HttpOnly); Rückkehr-Token wird nur über
// setReturnCookie gesetzt.
func TestNoScriptReadsSessionCookie(t *testing.T) {
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	re := regexp.MustCompile(`document\.cookie[^;\n]*pdh_(token|return_token|user_id)|pdh_(token|return_token)=|localStorage[^;\n]*pdh_token`)
	err := filepath.WalkDir(filepath.Join(root, "web"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".js") && !strings.HasSuffix(p, ".gohtml") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if m := re.Find(b); m != nil {
			t.Errorf("%s liest das Sitzungs-Cookie per Skript: %q – das Cookie ist HttpOnly, der Browser sendet es selbst", p, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReturnCookieOnlyViaHelper(t *testing.T) {
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	re := regexp.MustCompile(`Name:\s*"pdh_return_token",\s*Value:\s*[^"\s]`)
	_ = filepath.WalkDir(filepath.Join(root, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "session_cookie.go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		if re.Match(b) {
			t.Errorf("%s setzt pdh_return_token selbst – setReturnCookie nehmen (HttpOnly, Secure)", p)
		}
		return nil
	})
}

