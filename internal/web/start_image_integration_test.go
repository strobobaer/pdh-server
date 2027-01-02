//go:build integration

// Startbild der App gegen die Labor-Datenbank: Vorgaben, hochladen, Zeiten mit Grenzen, Auslieferung, entfernen.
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

func TestStartImageIntegration(t *testing.T) {
	e := newSREnv(t)
	uid := e.newFrameUser("sti", "system.server_config")
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, uid)
	e.warm()
	e.inRepoRoot()
	ctx := context.Background()
	old := map[string]string{}
	for _, k := range []string{keyStartImage, keyStartFit, keyStartTransp, keyStartIn, keyStartHold, keyStartOut, keyWorkBG, keyLoginBG} {
		old[k] = e.h.appSetting(ctx, k, "")
		_ = e.h.setAppSetting(ctx, k, "")
	}
	resetBrandingCache()
	t.Cleanup(func() {
		if u := e.h.appSetting(ctx, keyStartImage, ""); u != "" {
			_ = os.Remove(brandFile(u))
		}
		for k, v := range old {
			_ = e.h.setAppSetting(ctx, k, v)
		}
		resetBrandingCache()
	})
	send := func(fn http.HandlerFunc, r *http.Request, role string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		u := &users.User{ID: uid, Role: users.Role(role)}
		fn(w, r.WithContext(context.WithValue(r.Context(), "user", u)))
		return w
	}
	save := func(v url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/x", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return send(e.h.BrandingStartImageSaveWeb, r, "admin")
	}

	b := e.h.branding()
	if b.StartURL() != "" || b.Start != (StartImage{In: 300, Hold: 200, Out: 400}) {
		t.Fatalf("Vorgaben: %q %+v", b.StartURL(), b.Start)
	}
	if s := b.startHead(); strings.Contains(s, "--pdh-start:") || !strings.Contains(s, "--pdh-start-in:300ms") {
		t.Errorf("ohne Bild: %s", s)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	f, _ := mw.CreateFormFile("logo", "bild.png")
	_, _ = f.Write(testPNG(t, 640, 480))
	_ = mw.Close()
	up := httptest.NewRequest("POST", "/admin/branding/start-image/upload", &body)
	up.Header.Set("Content-Type", mw.FormDataContentType())
	if w := send(e.h.BrandingStartImageUploadWeb, up, "admin"); w.Code >= 400 || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("hochladen: %d %s", w.Code, w.Header().Get("Location"))
	}
	b = e.h.branding()
	if !strings.HasPrefix(b.Start.Own, "/uploads/branding/start-image-") || b.StartURL() != b.Start.Own || b.WorkImage() != "" {
		t.Fatalf("nach Hochladen: %+v", b.Start)
	}
	file, rev := brandFile(b.Start.Own), e.h.appBrandingView()["rev"]

	good := url.Values{"in": {"0.5"}, "hold": {"0,1"}, "out": {"2"}, "transp": {"25"}, "fit": {"contain"}}
	save(good)
	want := StartImage{Own: b.Start.Own, Fit: true, Transp: 25, In: 500, Hold: 100, Out: 2000}
	if b = e.h.branding(); b.Start != want {
		t.Fatalf("gespeichert: %+v", b.Start)
	}
	for k, v := range map[string]string{"in": "2.1", "hold": "-1", "out": "NaN", "transp": "101", "fit": "quer"} {
		bad := url.Values{"in": {"1"}, "hold": {"1"}, "out": {"1"}, "transp": {"1"}, "fit": {"cover"}}
		bad.Set(k, v)
		if w := save(bad); !strings.Contains(w.Header().Get("Location"), "err=") {
			t.Errorf("%s=%s: keine Meldung (%s)", k, v, w.Header().Get("Location"))
		}
		if got := e.h.branding().Start; got != want {
			t.Errorf("%s=%s hat etwas geändert: %+v", k, v, got)
		}
	}
	m := e.h.appBrandingView()
	if m["start_image"] != want.Own || m["start_in"] != "500" || m["start_hold"] != "100" || m["start_out"] != "2000" || m["start_transparency"] != "25" || m["start_fit"] != "contain" || m["rev"] == rev {
		t.Errorf("Auslieferung: %v (alt %s)", m, rev)
	}
	if s := b.startHead(); !strings.Contains(s, `--pdh-start:url("`+want.Own+`")`) || !strings.Contains(s, "--pdh-start-alpha:0.75") {
		t.Errorf("Startseite: %s", s)
	}

	r := httptest.NewRequest("POST", "/x", strings.NewReader(good.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := send(e.h.BrandingStartImageSaveWeb, r, "technician"); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
	send(e.h.BrandingStartImageDeleteWeb, httptest.NewRequest("POST", "/x", nil), "admin")
	if e.h.branding().Start.Own != "" {
		t.Error("nicht entfernt")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("Datei nicht gelöscht")
	}
}
