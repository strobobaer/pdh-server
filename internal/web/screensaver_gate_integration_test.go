//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// saverGatePost: ein POST als Person uid durch die Rechte-Sperre (PermissionGateMiddleware). Kommt die Anfrage durch,
// antwortet der Platzhalter dahinter mit 418.
func saverGatePost(h *Handler, uid, path string) int {
	gate := h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	s, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(h.jwtSecret))
	r := httptest.NewRequest("POST", path, strings.NewReader("on=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: s})
	w := httptest.NewRecorder()
	gate.ServeHTTP(w, r)
	return w.Code
}

// Freigabe einer Folie: die Rechte-Sperre verlangt screensaver.release überall (Folien haben keine Abteilung).
func TestSaverReleaseGate(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	none := e.user("sgNone", "viewer", false)
	dept := e.user("sgDept", "viewer", false)
	e.grant(dept, permSaverRelease, e.dept("SGDept"), true)
	all := e.user("sgAll", "viewer", false)
	e.grant(all, permSaverRelease, "", true)
	e.warm()
	path := "/terminal-slides/01a18200-0000-7000-8000-0000000000aa/schoner"
	for _, c := range []struct {
		name, uid string
		want      int
	}{{"ohne Recht", none, http.StatusForbidden}, {"Recht nur in einer Abteilung", dept, http.StatusForbidden}, {"Recht überall", all, http.StatusTeapot}} {
		if got := saverGatePost(h, c.uid, path); got != c.want {
			t.Errorf("%s: HTTP %d, want %d", c.name, got, c.want)
		}
	}
}

// Gestaltungskarte „Bildschirmschoner“: alle fünf Wege verlangen system.ui_defaults überall.
func TestSaverSettingsGate(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	none := e.user("sgsNone", "viewer", false)
	dept := e.user("sgsDept", "viewer", false)
	e.grant(dept, permUIDefaults, e.dept("SGSDept"), true)
	all := e.user("sgsAll", "viewer", false)
	e.grant(all, permUIDefaults, "", true)
	e.warm()
	id := "01a18200-0000-7000-8000-0000000000aa"
	for _, path := range []string{"/admin/gestaltung/schoner", "/admin/gestaltung/schoner/profil",
		"/admin/gestaltung/schoner/profil/" + id + "/delete", "/admin/gestaltung/schoner/geraet/" + id,
		"/admin/gestaltung/schoner/geraet/" + id + "/delete"} {
		for _, c := range []struct {
			name, uid string
			want      int
		}{{"ohne Recht", none, http.StatusForbidden}, {"Recht nur in einer Abteilung", dept, http.StatusForbidden}, {"Recht überall", all, http.StatusTeapot}} {
			if got := saverGatePost(h, c.uid, path); got != c.want {
				t.Errorf("%s %s: HTTP %d, want %d", path, c.name, got, c.want)
			}
		}
	}
}
