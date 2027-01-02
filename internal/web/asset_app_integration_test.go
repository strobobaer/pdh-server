//go:build integration

package web

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAssetApp ./internal/web/

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pdh/internal/core/users"
)

func TestAssetAppURL(t *testing.T) {
	s := newAppStartEnv(t)
	s.h.rbac = s.rb
	s.h.mailCfg.PublicURL, s.h.mailCfg.AppURL = "https://pdh.example", "https://app.pdh.example"
	t.Chdir(t.TempDir())
	old := s.h.appSetting(t.Context(), keyAppWeb, "")
	t.Cleanup(func() { s.exec(`UPDATE app_settings SET value = $2 WHERE key = $1`, keyAppWeb, old) })
	store := func(version string) {
		t.Helper()
		files := testWebBuild()
		files["version.json"] = `{"package_name":"pdh_app","version":"` + version + `"}`
		b, err := appWebStore(bytes.NewReader(testWebZIP(t, files)))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(b)
		if err := s.h.setAppSetting(t.Context(), keyAppWeb, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	const (
		pc, phone = "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X)"
		id        = "0190aaaa-0000-7000-8000-00000000000A"
		app       = "/app/web/?a=0190aaaa-0000-7000-8000-00000000000a"
		pub, web  = "pdh.example", "app.pdh.example"
	)
	get := func(role users.Role, host, query, ua, referer string) string {
		r := httptest.NewRequest("GET", "/a/"+id+query, nil)
		r.Host = host
		r.Header.Set("User-Agent", ua)
		r.Header.Set("Sec-Fetch-Dest", "document")
		if referer != "" {
			r.Header.Set("Referer", referer)
		}
		return s.h.assetAppURL(withUser(r, &users.User{ID: s.uid, Role: role}), id)
	}
	if err := s.h.setAppSetting(t.Context(), keyAppWeb, ""); err != nil {
		t.Fatal(err)
	}
	if got := get("viewer", pub, "", phone, ""); got != "" {
		t.Errorf("ohne web-app: %q", got)
	}
	store("1.9.0")
	if got := get("viewer", pub, "", phone, ""); got != "" {
		t.Errorf("zu alte web-app: %q", got)
	}
	store(appWebAssetFrom)
	if got := get("viewer", pub, "", phone, ""); got != "" {
		t.Errorf("Bediener: %q", got)
	}
	if got := get(users.RoleAdmin, pub, "", phone, ""); got != app {
		t.Errorf("Administrator: %q", got)
	}
	var dept string
	made := false
	if err := s.pool.QueryRow(t.Context(), `SELECT id::text FROM departments WHERE lower(name) = 'instandhaltung' LIMIT 1`).Scan(&dept); err != nil {
		made = true
		if err := s.pool.QueryRow(t.Context(), `INSERT INTO departments (name) VALUES ('Instandhaltung') RETURNING id::text`).Scan(&dept); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		s.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, s.uid)
		if made {
			s.exec(`DELETE FROM departments WHERE id = $1::uuid`, dept)
		}
		scanTeamForget()
	})
	s.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, s.uid, dept)
	scanTeamForget()
	for _, c := range []struct {
		name                 string
		role                 users.Role
		host, query, ua, ref string
		want                 string
	}{
		{"Handykamera", "viewer", pub, "", phone, "", app},
		{"nach der Anmeldung", "viewer", pub, "", phone, "https://pdh.example/login?next=/a/x", app},
		{"nach dem zweiten Faktor", "viewer", pub, "", phone, "https://pdh.example/login/2fa", app},
		{"von der Meldeseite", "viewer", pub, "", phone, "https://pdh.example/e/x", app},
		{"Scannen im PDH", "viewer", pub, "?scan=1", phone, "https://pdh.example/", app},
		{"Verweis im PDH", "viewer", pub, "", phone, "https://pdh.example/infrastructure", ""},
		{"PC", "viewer", pub, "", pc, "", ""},
		{"Alles im PDH", "viewer", pub, "?ansicht=pdh", phone, "https://pdh.example/app/web/", ""},
		{"Fertigmelden", "viewer", pub, "?fertig=fault:x", phone, "", ""},
		{"Rüsten", "viewer", pub, "?setup=1", phone, "", ""},
		{"App-Adresse, ohne Recht am PC", "viewer", web, "", pc, "", app},
		{"App-Adresse, ohne Recht zum PDH", "viewer", web, "?ansicht=pdh", phone, "", app},
		{"App-Adresse, mit Recht am PC", users.RoleAdmin, web, "", pc, "", ""},
		{"App-Adresse, mit Recht zum PDH", users.RoleAdmin, web, "?ansicht=pdh", phone, "", ""},
		{"App-Adresse, mit Recht am Handy", users.RoleAdmin, web, "", phone, "", app},
	} {
		if got := get(c.role, c.host, c.query, c.ua, c.ref); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
	// „Zum PDH-Server“ aus der Web-App unter der normalen Adresse: für alle offen, ohne etwas zu merken
	r := withUser(httptest.NewRequest("POST", "/ansicht?to=pdh", nil), &users.User{ID: s.uid, Role: "viewer"})
	r.Host = pub
	rec := httptest.NewRecorder()
	if s.h.AppViewWeb(rec, r); rec.Code != http.StatusSeeOther || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("wechsel: %d %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
}
