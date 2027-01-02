//go:build integration

package web

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppView ./internal/web/

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestAppViewRight(t *testing.T) {
	s := newAppStartEnv(t)
	s.h.rbac = s.rb
	s.h.mailCfg.PublicURL, s.h.mailCfg.AppURL = "https://pdh.example", "https://app.pdh.example"
	const pc, phone = "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X)"
	req := func(role users.Role, host, path, ua, cookie string) *http.Request {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = host
		r.Header.Set("User-Agent", ua)
		r.Header.Set("Sec-Fetch-Dest", "document")
		if cookie != "" {
			r.Header.Set("Cookie", viewCookie+"="+cookie)
		}
		return withUser(r, &users.User{ID: s.uid, Role: role})
	}
	for _, c := range []struct {
		name               string
		role               users.Role
		host, ua, cookie   string
		app, may, projects bool // projects: eine Seite des vollen PDH öffnet
	}{
		{"ohne Recht am PC", "viewer", "app.pdh.example", pc, "", true, false, false},
		{"ohne Recht, Cookie gefälscht", "viewer", "app.pdh.example", pc, viewPDH, true, false, false},
		{"ohne Recht, öffentliche Adresse", "viewer", "pdh.example", pc, "", false, false, true},
		{"mit Recht am PC", users.RoleAdmin, "app.pdh.example", pc, "", false, true, true},
		{"mit Recht am Handy", users.RoleAdmin, "app.pdh.example", phone, "", true, true, true},
		{"mit Recht am Handy, PDH gewählt", users.RoleAdmin, "app.pdh.example", phone, viewPDH, false, true, true},
		{"mit Recht am PC, App gewählt", users.RoleAdmin, "app.pdh.example", pc, viewApp, true, true, true},
	} {
		r := req(c.role, c.host, "/projects", c.ua, c.cookie)
		if app, may := s.h.appViewFor(r); app != c.app || may != c.may {
			t.Errorf("%s: app %v, wechsel %v", c.name, app, may)
		}
		rec := httptest.NewRecorder()
		if stopped := s.h.appViewGate(rec, r); stopped == c.projects || stopped && rec.Header().Get("Location") != startURL {
			t.Errorf("%s: gesperrt %v, %q", c.name, stopped, rec.Header().Get("Location"))
		}
	}
	choose := func(role users.Role, to string) *httptest.ResponseRecorder {
		r := req(role, "app.pdh.example", "/ansicht", phone, "")
		r.Method, r.PostForm, r.Form = "POST", url.Values{"to": {to}}, url.Values{"to": {to}}
		rec := httptest.NewRecorder()
		s.h.AppViewWeb(rec, r)
		return rec
	}
	if rec := choose("viewer", viewPDH); rec.Code != http.StatusForbidden || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("Wechsel ohne Recht: %d", rec.Code)
	}
	if rec := choose(users.RoleAdmin, viewPDH); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Set-Cookie"), viewCookie+"="+viewPDH) {
		t.Errorf("Wechsel mit Recht: %d %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	if rec := choose(users.RoleAdmin, "x"); rec.Code != http.StatusBadRequest {
		t.Errorf("unbekannte Ansicht: %d", rec.Code)
	}
}
