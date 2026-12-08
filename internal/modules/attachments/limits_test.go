package attachments

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

// Zu große Dateien kommen nicht mehr stumm durch: 413 mit klarem Satz (0.82.129). Kein Datenbankzugriff nötig,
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

	// eine einzelne Datei sprengt schon den Rumpf der Anfrage (über 64 MB): Satz zur Anfragegröße
	w = httptest.NewRecorder()
	h.Upload(w, uploadRequest(t, MaxRequestBytes+(2<<20), "riesig.pdf"))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("Status %d: %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if !strings.Contains(got.Error, "60 MB") {
		t.Errorf("Text: %q", got.Error)
	}

	// vier Dateien zu je 15 MiB + 1 Byte: jede unter 20 MiB, zusammen knapp über 60 MiB (und noch im Rumpf von
	// 61 MiB): „zusammen“ und die Namen aller Einzeldateien im Satz
	w = httptest.NewRecorder()
	req := multipartRequest(15728641, 15728641, 15728641, 15728641)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", "ticket")
	rc.URLParams.Add("refID", "abc")
	h.Upload(w, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("Status %d: %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if !strings.Contains(got.Error, "zusammen zu groß") || !strings.Contains(got.Error, "60.0 MB") {
		t.Errorf("Text: %q", got.Error)
	}
	for _, n := range []string{"fa.pdf", "fb.pdf", "fc.pdf", "fd.pdf"} {
		if !strings.Contains(got.Error, n) {
			t.Errorf("Name %s fehlt: %q", n, got.Error)
		}
	}
}

// Zwei Dateien, beide über der Einzelgrenze, zusammen über 60 MB: es gilt der Satz zur Einzelgrenze
// (nicht „zusammen zu groß“), mit den Namen.
func TestUploadSingleLimitBeforeTotal(t *testing.T) {
	t.Chdir(t.TempDir())
	h := NewHandler(NewService(nil))
	h.WriteAllowed = func(*http.Request, string, string) (int, string) { return 0, "" }
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, n := range []string{"a.pdf", "b.pdf"} {
		fw, _ := mw.CreateFormFile("files", n)
		fw.Write(make([]byte, 25<<20))
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/ticket/abc", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", "ticket")
	rc.URLParams.Add("refID", "abc")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.Upload(w, req)
	s := w.Body.String()
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(s, "a.pdf") || !strings.Contains(s, "je Datei") {
		t.Fatalf("Status %d: %s", w.Code, s)
	}
}

// multipartRequest: eine Anfrage mit Dateien der angegebenen Größen (Byte).
func multipartRequest(sizes ...int) *http.Request {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for i, n := range sizes {
		fw, _ := mw.CreateFormFile("files", "f"+string(rune('a'+i))+".pdf")
		fw.Write(make([]byte, n))
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/ticket/abc", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// Genau 60 MiB Dateien passen (samt Multipart-Zuschlag), ein Byte mehr nicht – für beide Einstiege.
func TestSizeLimitBoundaryBothEntrances(t *testing.T) {
	t.Chdir(t.TempDir())
	const mib = 1 << 20
	if err := checkSize(multipartRequest(20*mib, 20*mib, 20*mib)); err != nil {
		t.Errorf("genau 60 MiB abgelehnt: %v", err)
	}
	var tl *ErrTooLarge
	if err := checkSize(multipartRequest(20*mib, 20*mib, 20*mib, 1)); !errors.As(err, &tl) || !strings.Contains(tl.Msg, "60 MB") {
		t.Errorf("60 MiB + 1 Byte nicht abgelehnt: %v", err)
	}
	// beide Einstiege des Dienstes lehnen mit *ErrTooLarge ab, bevor etwas gespeichert wird (kein Datenbankzugriff)
	svc := NewService(nil)
	if _, err := svc.Upload(context.Background(), "ticket", "abc", "u", multipartRequest(20*mib, 20*mib, 20*mib, 1)); !errors.As(err, &tl) {
		t.Errorf("Upload: %v", err)
	}
	if _, _, err := svc.UploadStrict(context.Background(), "ticket", "abc", "u", multipartRequest(20*mib, 20*mib, 20*mib, 1)); !errors.As(err, &tl) {
		t.Errorf("UploadStrict: %v", err)
	}
	// der Rumpf: weit über dem Zuschlag wird schon beim Lesen abgebrochen
	if err := checkSize(multipartRequest(62 * mib)); !errors.As(err, &tl) {
		t.Errorf("Rumpf über der Grenze: %v", err)
	}
	// Zuschlag deckt viele Teile: 60 kleine Dateien plus Rest bis genau 60 MiB gehen durch
	sizes := make([]int, 0, 61)
	rest := 60 * mib
	for i := 0; i < 60; i++ {
		sizes = append(sizes, 1000)
		rest -= 1000
	}
	for rest > 0 {
		n := 20 * mib
		if rest < n {
			n = rest
		}
		sizes = append(sizes, n)
		rest -= n
	}
	if err := checkSize(multipartRequest(sizes...)); err != nil {
		t.Errorf("60 MiB in vielen Teilen: %v", err)
	}
}

// Mehrere Dateien, je einzeln erlaubt, aber zusammen über 60 MB: 413 (nginx würde bis 64 MB durchlassen).
func TestUploadTotalOver60MB(t *testing.T) {
	t.Chdir(t.TempDir())
	h := NewHandler(NewService(nil))
	h.WriteAllowed = func(*http.Request, string, string) (int, string) { return 0, "" }
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, n := range []string{"a.pdf", "b.pdf", "c.pdf", "d.pdf"} {
		fw, _ := mw.CreateFormFile("files", n)
		fw.Write(make([]byte, 15<<20+(1<<19)))
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/ticket/abc", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", "ticket")
	rc.URLParams.Add("refID", "abc")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.Upload(w, req)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "60 MB") {
		t.Fatalf("Status %d: %s", w.Code, w.Body)
	}
}
// requestFields: Anfrage mit Dateien in mehreren Feldern (Feldname -> Größen).
func requestFields(fields map[string][]int) *http.Request {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for field, sizes := range fields {
		for i, n := range sizes {
			fw, _ := mw.CreateFormFile(field, field+string(rune('a'+i))+".pdf")
			fw.Write(make([]byte, n))
		}
	}
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/ticket/abc", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// Eine Einzeldatei über 20 MiB lehnt die ganze Anfrage ab (413, kein stilles Überspringen), die Summe zählt alle
// Dateiteile aller Felder – auf beiden Einstiegen.
func TestSingleOverLimitRejectsWholeRequest(t *testing.T) {
	t.Chdir(t.TempDir())
	const mib = 1 << 20
	svc := NewService(nil)
	cases := map[string]*http.Request{
		"3 x 21 MiB":                    multipartRequest(21*mib, 21*mib, 21*mib),
		"2 x 25 MiB + 11 MiB":           multipartRequest(25*mib, 25*mib, 11*mib),
		"eine Datei 21 MiB, eine klein": multipartRequest(21*mib, 100),
		"21 MiB in einem anderen Feld":  requestFields(map[string][]int{"files": {1000}, "attachment": {21 * mib}}),
		"Summe über mehrere Felder":     requestFields(map[string][]int{"files": {20 * mib, 20 * mib}, "other": {20 * mib, 1}}),
	}
	for name, req := range cases {
		var tl *ErrTooLarge
		if err := checkSize(req); !errors.As(err, &tl) {
			t.Errorf("%s: checkSize %v", name, err)
		}
	}
	// beide Einstiege (frische Anfragen)
	for _, mk := range []func() *http.Request{
		func() *http.Request { return multipartRequest(21*mib, 100) },
		func() *http.Request { return requestFields(map[string][]int{"files": {20 * mib, 20 * mib}, "other": {20 * mib, 1}}) },
	} {
		var tl *ErrTooLarge
		if _, err := svc.Upload(context.Background(), "ticket", "abc", "u", mk()); !errors.As(err, &tl) {
			t.Errorf("Upload: %v", err)
		}
		if _, _, err := svc.UploadStrict(context.Background(), "ticket", "abc", "u", mk()); !errors.As(err, &tl) {
			t.Errorf("UploadStrict: %v", err)
		}
	}
	// ein schon geparstes Formular wird trotzdem geprüft
	req := requestFields(map[string][]int{"files": {20 * mib, 20 * mib}, "other": {20 * mib, 1}})
	if err := req.ParseMultipartForm(32 << 20); err != nil {
		t.Fatal(err)
	}
	var tl *ErrTooLarge
	if err := checkSize(req); !errors.As(err, &tl) {
		t.Errorf("geparstes Formular: %v", err)
	}
	// echte Teile je unter 20 MiB, Dateidaten knapp über 60 MiB, der ganze Rumpf aber noch unter der Rumpfgrenze
	// (61 MiB): trifft den Pfad „Summe über alle Dateien“, nicht die Rumpfgrenze
	req = multipartRequest(15*mib, 15*mib, 15*mib, 15*mib+1024)
	if err := checkSize(req); !errors.As(err, &tl) || !strings.Contains(tl.Msg, "Die Dateien sind zusammen zu groß (") || strings.Contains(tl.Msg, "Die Anfrage ist zu groß") {
		t.Errorf("Summe: %v", err)
	}
}