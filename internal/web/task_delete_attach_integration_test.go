//go:build integration

// Anhang wartet beim Speichern, die Aufgabe wird gleichzeitig gelöscht: nichts darf verwaist bleiben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TaskDelete" ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/attachments"
	"pdh/pkg/middleware"
)

func (e *mcpDelEnv) apiUpload(task, uid string) (int, string) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", "notiz.txt")
	e.must(err)
	_, err = fw.Write([]byte("x"))
	e.must(err)
	e.must(mw.Close())
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", "task")
	rc.URLParams.Add("refID", task)
	req := httptest.NewRequest("POST", "/api/v1/attachments/task/"+task, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	req = req.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
	rec := httptest.NewRecorder()
	h := attachments.NewHandler(attachments.NewService(attachments.NewRepository(e.pool)))
	h.WriteAllowed = func(*http.Request, string, string) (int, string) { return 0, "" } // Rechte prüft api_guard.go
	h.Upload(rec, req)
	return rec.Code, rec.Body.String()
}

func TestTaskDeleteAttachmentUploadWaits(t *testing.T) {
	e := newMCPDelEnv(t)
	uid := e.id(`SELECT id::text FROM users ORDER BY created_at LIMIT 1`)
	files := func(task string) int {
		m, err := filepath.Glob(filepath.Join(attachments.UploadDir, "task", task, "*"))
		e.must(err)
		return len(m)
	}
	rows := func(task string) string {
		return e.id(`SELECT count(*)::text FROM attachments WHERE ref_id = $1::uuid`, task)
	}

	kept := e.task("Anhang bleibt", uid, "")
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(attachments.UploadDir, "task", kept)) })
	if code, body := e.apiUpload(kept, uid); code != http.StatusCreated || rows(kept) != "1" || files(kept) != 1 {
		t.Fatalf("Aufgabe vorhanden: %d %s (Zeilen %s, Dateien %d)", code, body, rows(kept), files(kept))
	}

	gone := e.task("Anhang zu spät", uid, "")
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(attachments.UploadDir, "task", gone)) })
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	e.must(err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, _, err = e.h.tasks.DeleteIn(ctx, tx, gone)
	e.must(err)

	type res struct {
		code int
		body string
	}
	done := make(chan res, 1)
	go func() {
		code, body := e.apiUpload(gone, uid)
		done <- res{code, body}
	}()
	select {
	case r := <-done:
		t.Fatalf("Upload hat nicht auf das Löschen gewartet: %d %s", r.code, r.body)
	case <-time.After(700 * time.Millisecond):
	}
	e.must(tx.Commit(ctx))
	r := <-done
	if r.code != http.StatusConflict {
		t.Errorf("Antwort %d %s, erwartet 409", r.code, r.body)
	}
	if n, f := rows(gone), files(gone); n != "0" || f != 0 {
		t.Errorf("verwaist: %s Zeilen, %d Dateien", n, f)
	}
}
