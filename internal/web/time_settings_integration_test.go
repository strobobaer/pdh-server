//go:build integration

package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/pkg/appsettings"
)

// keepTimeRegular merkt die Zeile der Regelarbeitszeit und stellt sie wieder her.
func (e *atEnv) keepTimeRegular() {
	e.t.Helper()
	var old string
	had := true
	if err := e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes).Scan(&old); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			e.t.Fatal(err)
		}
		had = false
	}
	e.t.Cleanup(func() {
		if had {
			e.setting(appsettings.KeyTimeRegularDayMinutes, old)
			return
		}
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes)
	})
}

func (e *atEnv) timeValue() string {
	e.t.Helper()
	var v string
	if err := e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes).Scan(&v); err != nil {
		return ""
	}
	return v
}

func TestTimeSettingsWebIntegration(t *testing.T) {
	e := newATEnv(t)
	e.keepTimeRegular()
	e.exec(`DELETE FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes)
	e.setting(appsettings.KeyTimeRegularDayMinutes, "480")

	plain := e.user("tsp", "viewer", false)
	dept := e.user("tsd", "viewer", false)
	all := e.user("tsa", "viewer", false)
	d := e.dept("tsdept")
	e.grant(dept, permTimeAdmin, d, true)
	e.grant(all, permTimeAdmin, "", true)
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	post := func(uid, val string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/core/settings/time-web", strings.NewReader(url.Values{"regular_day": {val}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = withUser(req, &users.User{ID: uid, Role: users.Role("viewer")})
		w := httptest.NewRecorder()
		h.TimeSettingsWeb(w, req)
		return w
	}

	for name, uid := range map[string]string{"ohne Recht": plain, "nur in einer Abteilung": dept} {
		if w := post(uid, "7:30"); w.Code != http.StatusForbidden || e.timeValue() != "480" {
			t.Errorf("%s: %d, Wert %q", name, w.Code, e.timeValue())
		}
	}

	w := post(all, "7:30")
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/core/settings?abschnitt=zeiterfassung&notice=") || !strings.HasSuffix(loc, "#time") || e.timeValue() != "450" {
		t.Errorf("7:30: %d %q Wert %q", w.Code, loc, e.timeValue())
	}

	w = post(all, "17")
	loc = w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.Contains(loc, url.QueryEscape(errRegularDayRange.Error())) || e.timeValue() != "450" {
		t.Errorf("17: %d %q Wert %q", w.Code, loc, e.timeValue())
	}
}
