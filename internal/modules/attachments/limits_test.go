package attachments

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func uploadRequest(t *testing.T, size int, name string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", name)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(make([]byte, size))
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/ticket/abc", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", "ticket")
	rc.URLParams.Add("refID", "abc")
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
}

// Zu große Dateien kommen nicht mehr stumm durch: 413 mit klarem Satz (0.82.127). Kein Datenbankzugriff nötig,
// weil nichts gespeichert wird.
func TestUploadTooLargeIs413(t *testing.T) {
	t.Chdir(t.TempDir())
	h := NewHandler(NewService(nil))
	h.WriteAllowed = func(*http.Request, string, string) (int, string) { return 0, "" }

	// eine Datei über 20 MB
	w := httptest.NewRecorder()
	h.Upload(w, uploadRequest(t, MaxFileBytes+1, "gross.pdf"))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("Status %d: %s", w.Code, w.Body)
	}
	var got struct{ Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if !strings.Contains(got.Error, "gross.pdf") || !strings.Contains(got.Error, "20 MB") {
		t.Errorf("Text: %q", got.Error)
	}

	// die ganze Anfrage über 65 MB
	w = httptest.NewRecorder()
	h.Upload(w, uploadRequest(t, MaxRequestBytes+(2<<20), "riesig.pdf"))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("Status %d: %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if !strings.Contains(got.Error, "64 MB") {
		t.Errorf("Text: %q", got.Error)
	}
}
