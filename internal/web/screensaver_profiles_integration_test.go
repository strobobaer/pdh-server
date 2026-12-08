//go:build integration

package web

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// saverH: Handler mit Datenbank, Rechten, Benutzerdienst und Vorlagen für die Schoner-Tests.
func (e *atEnv) saverH() *Handler {
	return &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim",
		users: users.NewService(users.NewRepository(e.pool), "test-geheim", 1), tmpl: loadTestTemplates(e.t)}
}

// saverCleanup: Profil samt Benutzer, Geräten und Verlauf aus der Prüfdatenbank entfernen.
func (e *atEnv) saverCleanup(p saverProfile) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_devices WHERE profile_id = $1::uuid`, p.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_profiles WHERE id = $1::uuid`, p.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'screensaver_profile' AND ref_id = $1::uuid`, p.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, p.SystemUserID)
	})
}

func TestSaverProfileLifecycle(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("spadm", "admin", false)
	d1, d2 := e.dept("SchonerA"), e.dept("SchonerB")
	p, err := h.createSaverProfile(e.ctx, "Halle 2 "+e.sfx, d1, admin)
	e.must(err)
	e.saverCleanup(p)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	// Systembenutzer: System, nicht anmeldbar, genau die neun Ansichtsrechte in d1
	if n := mustInt(e, `SELECT count(*) FROM users WHERE id = $1::uuid AND is_system_user AND role = 'bildschirmschoner' AND password_hash = '!'`, p.SystemUserID); n != 1 {
		t.Fatal("Schoner-Benutzer fehlt oder anmeldbar")
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions up JOIN permissions pe ON pe.id = up.permission_id
		WHERE up.user_id = $1::uuid AND up.granted AND up.department_id = $2::uuid AND pe.key = ANY($3)`, p.SystemUserID, d1, saverViewPerms); n != 9 {
		t.Fatalf("Ansichtsrechte in d1: %d, want 9", n)
	}
	// Ein Verbot bleibt beim Umhängen, die Erlaubnisse wandern nach d2
	e.exec(`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
		AND permission_id = (SELECT id FROM permissions WHERE key = 'statistics.view')`, p.SystemUserID)
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, d2, admin))
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted AND department_id = $2::uuid`, p.SystemUserID, d2); n != 8 {
		t.Fatalf("Erlaubnisse in d2: %d, want 8", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted AND (department_id IS NULL OR department_id <> $2::uuid)`, p.SystemUserID, d2); n != 0 {
		t.Fatalf("%d Erlaubnisse außerhalb von d2", n)
	}
	// Ohne Abteilung: keine Erlaubnisse
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, "", admin))
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted`, p.SystemUserID); n != 0 {
		t.Fatalf("Profil ohne Abteilung hat %d Erlaubnisse", n)
	}
	// Löschen: Geräte auf die Vorgabe, Benutzer deaktiviert
	def, err := h.defaultSaverProfile(e.ctx)
	e.must(err)
	dev := e.id(`INSERT INTO screensaver_devices (profile_id, name, secret_hash) VALUES ($1::uuid, 'PC', md5(random()::text)) RETURNING id::text`, p.ID)
	t.Cleanup(func() { e.exec(`DELETE FROM screensaver_devices WHERE id = $1::uuid`, dev) })
	e.must(h.deleteSaverProfile(e.ctx, p.ID, admin))
	if got := e.id(`SELECT profile_id::text FROM screensaver_devices WHERE id = $1::uuid`, dev); got != def.ID {
		t.Fatalf("Gerät hängt an %s, want Vorgabe %s", got, def.ID)
	}
	if n := mustInt(e, `SELECT count(*) FROM users WHERE id = $1::uuid AND NOT active`, p.SystemUserID); n != 1 {
		t.Fatal("Schoner-Benutzer nach dem Löschen noch aktiv")
	}
	if err := h.deleteSaverProfile(e.ctx, def.ID, admin); !errors.Is(err, errSaverDefault) {
		t.Fatalf("Vorgabe löschen: %v, want errSaverDefault", err)
	}
	// Vorgabe: nie eine Abteilung (vom Anwender entschieden), Umbenennen erlaubt
	if err := h.updateSaverProfile(e.ctx, def.ID, def.Name, d1, admin); !errors.Is(err, errSaverDefaultDept) {
		t.Fatalf("Vorgabe mit Abteilung: %v, want errSaverDefaultDept", err)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE id = $1::uuid AND department_id IS NULL`, def.ID); n != 1 {
		t.Fatal("Vorgabe hat eine Abteilung bekommen")
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid`, def.SystemUserID); n != 0 {
		t.Fatalf("Schoner-Benutzer der Vorgabe hat %d Rechte", n)
	}
	e.must(h.updateSaverProfile(e.ctx, def.ID, "Allgemein "+e.sfx, "", admin))
	e.must(h.updateSaverProfile(e.ctx, def.ID, def.Name, "", admin))
}

func TestSaverUserGuard(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sgadm", "admin", false)
	d := e.dept("SchonerG")
	p, err := h.createSaverProfile(e.ctx, "Guard "+e.sfx, d, admin)
	e.must(err)
	e.saverCleanup(p)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	au, _ := h.users.GetByID(e.ctx, admin)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, path := range []string{
		"/users/" + p.SystemUserID + "/role-web", "/users/" + p.SystemUserID + "/terminal-code",
		"/api/v1/users/" + p.SystemUserID + "/password", "/users/" + p.SystemUserID + "/delete",
		"/users/" + strings.ToUpper(p.SystemUserID) + "/role-web",
	} {
		rec := httptest.NewRecorder()
		h.saverUserGuard(next).ServeHTTP(rec, withUser(httptest.NewRequest("POST", path, nil), au))
		if rec.Code != http.StatusConflict {
			t.Errorf("POST %s: %d, want 409", path, rec.Code)
		}
	}
	// /users/save-web mit der Kennung des Schoner-Benutzers
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/users/save-web", strings.NewReader("id="+p.SystemUserID+"&role=admin"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.saverUserGuard(next).ServeHTTP(rec, withUser(req, au))
	if rec.Code != http.StatusConflict {
		t.Errorf("save-web: %d, want 409", rec.Code)
	}
	// Kennung ohne Bindestriche und in Klammern: dieselbe Sperre
	bare := strings.ReplaceAll(p.SystemUserID, "-", "")
	groups := p.SystemUserID[:8] + "-" + p.SystemUserID[9:13] + p.SystemUserID[14:18] + "-" + bare[16:20] + "-" + bare[20:]
	fours := strings.Join([]string{bare[:4], bare[4:8], bare[8:12], bare[12:16], bare[16:20], bare[20:24], bare[24:28], bare[28:]}, "-")
	for _, path := range []string{"/users/" + bare + "/role-web", "/api/v1/users/" + bare + "/password", "/users/{" + p.SystemUserID + "}/role-web",
		"/users/" + groups + "/terminal-code", "/users/" + fours + "/role-web", "/api/v1/users/" + fours + "/password"} {
		rec := httptest.NewRecorder()
		h.saverUserGuard(next).ServeHTTP(rec, withUser(httptest.NewRequest("POST", path, nil), au))
		if rec.Code != http.StatusConflict {
			t.Errorf("POST %s: %d, want 409", path, rec.Code)
		}
	}
	// echter Weg: multipart mit user_id (auch ohne Bindestriche); Neuanlage ohne Kennung und /users/me bleiben offen
	multi := func(path string, fields map[string]string) int {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		rq := httptest.NewRequest("POST", path, &buf)
		rq.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		h.saverUserGuard(next).ServeHTTP(w, withUser(rq, au))
		return w.Code
	}
	if c := multi("/users/save-web", map[string]string{"user_id": p.SystemUserID, "role": "admin"}); c != http.StatusConflict {
		t.Errorf("save-web multipart user_id: %d, want 409", c)
	}
	if c := multi("/users/save-web", map[string]string{"user_id": bare}); c != http.StatusConflict {
		t.Errorf("save-web multipart user_id ohne Bindestriche: %d, want 409", c)
	}
	for _, form := range []string{groups, fours} {
		if c := multi("/users/save-web", map[string]string{"user_id": form}); c != http.StatusConflict {
			t.Errorf("save-web multipart user_id %s: %d, want 409", form, c)
		}
	}
	if c := multi("/users/save-web", map[string]string{"username": "neu"}); c != http.StatusOK {
		t.Errorf("save-web ohne Kennung: %d, want 200", c)
	}
	if c := multi("/users/me/role-web", nil); c != http.StatusOK {
		t.Errorf("/users/me: %d, want 200", c)
	}
	// Rechte: Ansichtsrecht in der Profil-Abteilung ja, überall nein, Schreibrecht nein
	set := func(perm, dept string) int {
		form := url.Values{"permission_id": {e.id(`SELECT id::text FROM permissions WHERE key = $1`, perm)}, "mode": {"allow"}, "department_id": {dept}}
		r := httptest.NewRequest("POST", "/users/"+p.SystemUserID+"/permissions", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", p.SystemUserID)
		r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), au)
		w := httptest.NewRecorder()
		h.UserPermissionSetWeb(w, r)
		return w.Code
	}
	if c := set("faults.view", d); c != http.StatusOK {
		t.Errorf("faults.view in Profil-Abteilung: %d, want 200", c)
	}
	if c := set("faults.view", ""); c != http.StatusConflict {
		t.Errorf("faults.view überall: %d, want 409", c)
	}
	if c := set("faults.edit", d); c != http.StatusConflict {
		t.Errorf("faults.edit: %d, want 409", c)
	}
	// Andere Benutzer bleiben unberührt
	other := e.user("sgother", "viewer", false)
	rec = httptest.NewRecorder()
	h.saverUserGuard(next).ServeHTTP(rec, withUser(httptest.NewRequest("POST", "/users/"+other+"/role-web", nil), au))
	if rec.Code != http.StatusOK {
		t.Errorf("anderer Benutzer: %d, want 200", rec.Code)
	}
}
