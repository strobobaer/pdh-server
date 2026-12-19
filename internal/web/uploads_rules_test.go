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

// TestUploadsEveryAttachmentRefHasRule: jede Art, zu der Anhänge hochgeladen werden können, hat eine Sichtregel für
// die Datei unter /uploads. Sonst gälte sie als verwaist (nur Administratoren) – oder, schlimmer, bliebe unbedacht.
func TestUploadsEveryAttachmentRefHasRule(t *testing.T) {
	has := func(k string) bool {
		if _, ok := uploadRefTables[k]; ok {
			return true
		}
		for _, x := range uploadRefsWithoutRecord {
			if x == k {
				return true
			}
		}
		return false
	}
	for k := range apiAttachmentKinds {
		if !has(k) {
			t.Errorf("Art %q (apiAttachmentKinds) hat keine Regel in uploads_sight.go", k)
		}
	}
	for _, k := range []string{"display", "maint_check_result", "maint_check_item", "help", "inventory"} {
		if !has(k) {
			t.Errorf("Art %q hat keine Regel in uploads_sight.go", k)
		}
	}
	for _, wk := range workKinds {
		if !has(wk.Module) {
			t.Errorf("Vorgangsart %q hat keine Regel in uploads_sight.go", wk.Module)
		}
	}
}

// Pfadtricks: Jeder Pfad, den der Dateiserver anders versteht als die Klassenregel, wird abgewiesen.
func TestUploadsPathTricks(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"ticket/x/a.jpg", "branding/logo.png", "avatars/a.jpg"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	h := (&Handler{}).UploadsHandler(dir) // ohne Datenbank: nicht prüfbar (503), Pfadtricks schon vorher 404
	for _, p := range []string{
		"/uploads/branding%5Cx/../ticket/x/a.jpg",
		"/uploads/signatures%5Cq/../ticket/x/a.jpg",
		"/uploads/branding/../ticket/x/a.jpg",
		"/uploads/%2e%2e/ticket/x/a.jpg",
		"/uploads/a%5Cb/../avatars/a.jpg",
		"/uploads/Avatars/a.jpg",
		"/uploads/avatars./a.jpg",
		"/uploads/avatars%20/a.jpg",
		"/uploads/avatars::$DATA/a.jpg",
		"/uploads//avatars/a.jpg",
		"/uploads/./avatars/a.jpg",
		"/uploads/Branding/logo.png",
	} {
		req := httptest.NewRequest("GET", p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, will 404", p, rec.Code)
		}
		if body := rec.Body.String(); strings.Contains(body, "x") && rec.Code == http.StatusOK {
			t.Errorf("%s: Datei ausgeliefert", p)
		}
	}
	// die echte öffentliche Datei bleibt erreichbar
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/uploads/branding/logo.png", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "public") {
		t.Errorf("Logo: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	// HEAD, Teilabruf (Range) und bedingter Abruf laufen wie beim Dateiserver, mit denselben Kopfzeilen
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("HEAD", "/uploads/branding/logo.png", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("HEAD: %d, %d Byte", rec.Code, rec.Body.Len())
	}
	rq := httptest.NewRequest("GET", "/uploads/branding/logo.png", nil)
	rq.Header.Set("Range", "bytes=0-0")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, rq)
	if rec.Code != http.StatusPartialContent {
		t.Errorf("Range: %d, will 206", rec.Code)
	}
	rq = httptest.NewRequest("GET", "/uploads/branding/logo.png", nil)
	rq.Header.Set("If-Modified-Since", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, rq)
	if rec.Code != http.StatusNotModified {
		t.Errorf("If-Modified-Since: %d, will 304", rec.Code)
	}
	// gesperrte Ordner auch in der Notbremse „aus“
	h2 := &Handler{}
	h2.sec.cfg = defaultSecConfig()
	h2.sec.cfg.Uploads = "off"
	h2.sec.at = time.Now()
	rec = httptest.NewRecorder()
	h2.UploadsHandler(dir).ServeHTTP(rec, httptest.NewRequest("GET", "/uploads/avatars/a.jpg", nil))
	if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("avatars bei „aus“: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}
