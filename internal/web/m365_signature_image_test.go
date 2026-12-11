package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestM365SignatureImage(t *testing.T) {
	t.Chdir(t.TempDir())
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	send := func(allowed bool, name string, data []byte) *httptest.ResponseRecorder {
		h := &Handler{hasPermHook: func(*http.Request, string) bool { return allowed }}
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", name)
		_, _ = fw.Write(data)
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/m365/signatures/image", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u", Role: "technician"}))
		rec := httptest.NewRecorder()
		h.M365SignatureImageWeb(rec, req)
		return rec
	}

	if rec := send(false, "logo.png", small.Bytes()); rec.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", rec.Code)
	}
	// Art zählt nach Inhalt: SVG mit Endung .png bleibt draußen
	if rec := send(true, "logo.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("SVG: %d", rec.Code)
	}
	if rec := send(true, "x.png", make([]byte, sigImageMax+1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("zu groß: %d", rec.Code)
	}
	rec := send(true, "logo.exe", small.Bytes())
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `/uploads/signatures/`) || !strings.Contains(rec.Body.String(), `"width":40`) {
		t.Fatalf("PNG: %d %s", rec.Code, rec.Body.String())
	}
	files, _ := filepath.Glob(filepath.Join("uploads", "signatures", "*.png"))
	if len(files) != 1 {
		t.Fatalf("gespeichert: %v", files)
	}
	if b, _ := os.ReadFile(files[0]); !bytes.Equal(b, small.Bytes()) {
		t.Fatal("Inhalt verändert")
	}
	// Ordner nicht anlegbar: kein Erfolg melden
	if err := os.RemoveAll(filepath.Join("uploads", "signatures")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("uploads", "signatures"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := send(true, "logo.png", small.Bytes()); rec.Code != http.StatusInternalServerError {
		t.Fatalf("Schreibfehler: %d %s", rec.Code, rec.Body.String())
	}
}
