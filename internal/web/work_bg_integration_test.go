//go:build integration

// Arbeitsflächen-Hintergrund gegen die Labor-Datenbank: hochladen, Transparenz, Anmeldebild als Ersatz, entfernen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestWorkBGIntegration ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestWorkBGIntegration(t *testing.T) {
	e := newSREnv(t)
	uid := e.newFrameUser("wbg", "system.server_config")
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, uid)
	e.warm()
	e.inRepoRoot()
	admin := func(r *http.Request) *http.Request {
		u := &users.User{ID: uid, Role: users.Role("admin")}
		return r.WithContext(context.WithValue(r.Context(), "user", u))
	}
	old := map[string]string{}
	for _, k := range []string{keyWorkBG, keyWorkBGTransp, keyLoginBG} {
		old[k] = e.h.appSetting(context.Background(), k, "")
		_ = e.h.setAppSetting(context.Background(), k, "")
	}
	resetBrandingCache()
	t.Cleanup(func() {
		if u := e.h.appSetting(context.Background(), keyWorkBG, ""); u != "" {
			_ = os.Remove(brandFile(u))
		}
		for k, v := range old {
			_ = e.h.setAppSetting(context.Background(), k, v)
		}
		resetBrandingCache()
	})
	post := func(name string, fn http.HandlerFunc, path string, r *http.Request) {
		t.Helper()
		w := e.serve(path, fn, admin(r))
		if w.Code >= 400 || strings.Contains(w.Header().Get("Location"), "err=") {
			t.Fatalf("%s: HTTP %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	f, _ := mw.CreateFormFile("logo", "bild.png")
	_, _ = f.Write(testPNG(t, 640, 480))
	_ = mw.Close()
	up := httptest.NewRequest("POST", "/admin/branding/work-bg/upload", &body)
	up.Header.Set("Content-Type", mw.FormDataContentType())
	post("hochladen", e.h.BrandingWorkBGUploadWeb, "/admin/branding/work-bg/upload", up)
	b := e.h.branding()
	if !strings.HasPrefix(b.WorkBG, "/uploads/branding/work-bg-") || b.WorkImage() != b.WorkBG || b.WorkBGTransp != 85 {
		t.Fatalf("nach Hochladen: %q %d", b.WorkBG, b.WorkBGTransp)
	}
	file := brandFile(b.WorkBG)
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}

	tr := httptest.NewRequest("POST", "/admin/branding/work-bg/transparency", strings.NewReader(url.Values{"transp": {"40"}}.Encode()))
	tr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post("transparenz", e.h.BrandingWorkBGTranspWeb, "/admin/branding/work-bg/transparency", tr)
	if n := e.h.branding().WorkBGTransp; n != 40 {
		t.Errorf("Transparenz: %d", n)
	}

	post("entfernen", e.h.BrandingWorkBGDeleteWeb, "/admin/branding/work-bg/delete", httptest.NewRequest("POST", "/admin/branding/work-bg/delete", nil))
	if e.h.branding().WorkBG != "" {
		t.Error("Bild nicht entfernt")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("Datei nicht gelöscht")
	}
}
