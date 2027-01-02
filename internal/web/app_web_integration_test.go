//go:build integration

package web

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppWeb ./internal/web/

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func TestAppWebLogin(t *testing.T) {
	s := newAppStartEnv(t)
	s.h.rbac = s.rb
	s.h.jwtSecret = "test-geheim"
	s.h.users = users.NewService(users.NewRepository(s.pool), s.h.jwtSecret, 1)
	r := s.router.(chi.Router)
	srv := s.h.AppWebMiddleware(r)
	tok, err := s.h.users.IssueToken(&users.User{ID: s.uid, Role: "viewer"}, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(path, cookie string) (*httptest.ResponseRecorder, map[string]any) {
		q := httptest.NewRequest("GET", path, nil)
		q.Header.Set("X-PDH-App-Version", "9.0.0")
		if cookie != "" {
			q.AddCookie(&http.Cookie{Name: "pdh_token", Value: cookie})
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, q)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec, m
	}
	if rec, m := call("/app/web/v1/cockpit", tok); rec.Code != 200 || m["tiles"] == nil {
		t.Errorf("angemeldet: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := call("/app/web/v1/cockpit", ""); rec.Code != 401 {
		t.Errorf("ohne Anmeldung: %d", rec.Code)
	}
	if rec, _ := call("/app/web/v1/cockpit", tok+"x"); rec.Code != 401 {
		t.Errorf("gefälschte Sitzung: %d", rec.Code)
	}
	// Das Cookie öffnet den Weg der Geräte nicht: Dort gibt es keine Herkunftsprüfung.
	if rec, _ := call("/api/app/v1/cockpit", tok); rec.Code != 401 {
		t.Errorf("Cookie am Geräteweg: %d", rec.Code)
	}
}

func TestAppWebPage(t *testing.T) {
	s := newAppStartEnv(t)
	s.h.rbac = s.rb
	t.Chdir(t.TempDir())
	old := s.h.appSetting(t.Context(), keyAppWeb, "")
	t.Cleanup(func() { s.exec(`UPDATE app_settings SET value = $2 WHERE key = $1`, keyAppWeb, old) })
	get := func(path string, role users.Role) *httptest.ResponseRecorder {
		q := withUser(httptest.NewRequest("GET", path, nil), &users.User{ID: s.uid, Username: `a"<b`, Role: role})
		q.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		s.h.AppWebPage(rec, q)
		return rec
	}
	if err := s.h.setAppSetting(t.Context(), keyAppWeb, ""); err != nil {
		t.Fatal(err)
	}
	if rec := get(appWebBase, "viewer"); rec.Header().Get("Location") != startURL || s.h.appHome(t.Context()) != startURL {
		t.Errorf("ohne Bau: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	b, err := appWebStore(bytes.NewReader(testWebZIP(t, testWebBuild())))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	if err := s.h.setAppSetting(t.Context(), keyAppWeb, string(raw)); err != nil {
		t.Fatal(err)
	}
	if s.h.appHome(t.Context()) != appWebBase {
		t.Error("startseite ist nicht die web-app")
	}
	page := get(appWebBase, "viewer")
	if !strings.Contains(page.Body.String(), `<base href="`+appWebBuildPath+b.ID+`/">`) || strings.Contains(page.Body.String(), `a"<b`) ||
		!strings.Contains(page.Header().Get("Cache-Control"), "no-store") {
		t.Errorf("seite: %s", page.Body)
	}
	js := get(appWebBuildPath+b.ID+"/main.dart.js", "viewer")
	if js.Code != 200 || js.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(js.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("datei: %d %v", js.Code, js.Header())
	}
	for path, want := range map[string]int{
		appWebBuildPath + b.ID + "/../../../x":       404,
		appWebBuildPath + b.ID + "/fehlt.js":         404,
		appWebBuildPath + b.ID + "/assets":           404,
		appWebBuildPath + "0000000000000000/main.js": 404,
		appWebBase + "irgendwo":                      302,
	} {
		if rec := get(path, "viewer"); rec.Code != want {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	q := withUser(httptest.NewRequest("POST", "/app/web-package", nil), &users.User{ID: s.uid, Role: "viewer"})
	rec := httptest.NewRecorder()
	if s.h.AppWebPackageSaveWeb(rec, q); rec.Code != 403 {
		t.Errorf("ablegen ohne recht: %d", rec.Code)
	}
}
