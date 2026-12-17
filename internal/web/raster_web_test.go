package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func rasterReq(path, page, body string, u *users.User) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	rc := chi.NewRouteContext()
	rc.URLParams.Add("page", page)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	if u != nil {
		r = withUserCtx(r, u)
	}
	return r
}

// Schreibwege des Rastermodus: nur mit eigener Anmeldung, nur bekannte Seiten, nur gültige
// Anordnungen (der Inhalt muss dabei sein), Firmenvorgabe nur mit dem Recht überall.
func TestRasterWebGuards(t *testing.T) {
	h := &Handler{} // ohne Datenbank: Prüfungen vor dem Schreiben, danach 500
	person := &users.User{ID: "00000000-0000-0000-0000-000000000001", Role: users.RoleTechnician}
	system := &users.User{ID: "00000000-0000-0000-0000-000000000002", Role: users.RoleTechnician, IsSystemUser: true}
	good := `{"blocks":[{"key":"detail","col":1,"row":1,"span":12,"height":6},{"key":"tree","hidden":true}]}`
	for _, c := range []struct {
		name, page, body string
		u                *users.User
		want             int
	}{
		{"ohne Anmeldung", "faults", good, nil, http.StatusForbidden},
		{"Systembenutzer", "faults", good, system, http.StatusForbidden},
		{"unbekannte Seite", "gibt-es-nicht", good, person, http.StatusBadRequest},
		{"Seite in anderer Schreibweise", "Faults", good, person, http.StatusBadRequest},
		{"ohne Inhalt", "faults", `{"blocks":[{"key":"tree","col":1,"row":1,"span":3,"height":6}]}`, person, http.StatusBadRequest},
		{"kein JSON", "faults", `blocks=1`, person, http.StatusBadRequest},
		{"zu groß", "faults", `{"blocks":[` + strings.Repeat(`{"key":"tree"},`, 700) + `{"key":"detail"}]}`, person, http.StatusBadRequest},
		{"zu viele Bausteine", "faults", `{"blocks":[` + strings.Repeat(`{"key":"tree"},`, 16) + `{"key":"detail"}]}`, person, http.StatusBadRequest},
		{"gültig (ohne Datenbank)", "faults", good, person, http.StatusInternalServerError},
		{"zurücksetzen (ohne Datenbank)", "faults", `{"reset":true}`, person, http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		h.RasterSaveWeb(w, rasterReq("/ui/raster/"+c.page, c.page, c.body, c.u))
		if w.Code != c.want {
			t.Errorf("%s: %d, erwartet %d (%s)", c.name, w.Code, c.want, w.Body.String())
		}
	}

	allowed := false
	h.hasPermHook = func(_ *http.Request, p string) bool { return allowed && p == permUIDefaults }
	w := httptest.NewRecorder()
	h.RasterFirmWeb(w, rasterReq("/ui/raster/faults/firm", "faults", `{"action":"set","blocks":[{"key":"detail"}]}`, person))
	if w.Code != http.StatusForbidden {
		t.Errorf("Firmenvorgabe ohne Recht: %d", w.Code)
	}
	allowed = true
	for body, want := range map[string]int{
		`{"action":"set","blocks":[{"key":"tree"}]}`:   http.StatusBadRequest, // ohne Inhalt
		`{"action":"weg"}`:                             http.StatusBadRequest,
		`{"action":"reset"}`:                           http.StatusInternalServerError, // ohne Datenbank
		`{"action":"set","blocks":[{"key":"detail"}]}`: http.StatusInternalServerError,
	} {
		w := httptest.NewRecorder()
		h.RasterFirmWeb(w, rasterReq("/ui/raster/faults/firm", "faults", body, person))
		if w.Code != want {
			t.Errorf("Firmenvorgabe %s: %d, erwartet %d", body, w.Code, want)
		}
	}
	w = httptest.NewRecorder()
	h.RasterFirmWeb(w, rasterReq("/ui/raster/faults/firm", "faults", `{"action":"reset"}`, system))
	if w.Code != http.StatusForbidden {
		t.Errorf("Firmenvorgabe am Terminal: %d", w.Code)
	}
}

// Gate: die Firmenvorgabe verlangt system.ui_defaults überall; die eigene Anordnung hat keine Regel
// (jede angemeldete Person ordnet nur für sich an).
func TestRasterGateRule(t *testing.T) {
	found := false
	for _, g := range gateRules {
		if g.re.MatchString("/ui/raster/faults/firm") {
			found = true
			if g.perm != permUIDefaults || g.refType != gateEverywhere || !strings.Contains(g.methods, "POST") {
				t.Errorf("Regel: %+v", g)
			}
		}
		if g.re.MatchString("/ui/raster/faults") {
			t.Errorf("eigene Anordnung braucht keine Regel: %+v", g)
		}
	}
	if !found {
		t.Error("keine Gate-Regel für /ui/raster/{seite}/firm")
	}
}
