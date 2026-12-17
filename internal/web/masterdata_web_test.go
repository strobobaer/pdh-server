package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Ohne Recht: Seite, Zusammenführen und Anlegen antworten 403, die Menüband-Gruppe fehlt.
func TestMasterDataNeedsRight(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}

	rec := httptest.NewRecorder()
	h.MasterDataPage(rec, httptest.NewRequest("GET", "/admin/stammdaten", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Seite ohne Recht: HTTP %d", rec.Code)
	}

	withArt := func(method, path, art string) *http.Request {
		r := httptest.NewRequest(method, path, strings.NewReader("name=X&grund=g&bestaetigt=1"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := chi.NewRouteContext()
		rc.URLParams.Add("art", art)
		return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	}
	for _, art := range []string{"partner", "kostenstelle"} {
		rec = httptest.NewRecorder()
		h.MasterDataMerge(rec, withArt("POST", "/admin/stammdaten/"+art+"/zusammenfuehren", art))
		if rec.Code != http.StatusForbidden {
			t.Errorf("Zusammenführen %s ohne Recht: HTTP %d", art, rec.Code)
		}
		rec = httptest.NewRecorder()
		h.MasterDataAdd(rec, withArt("POST", "/stammdaten/neu/"+art, art))
		if rec.Code != http.StatusForbidden {
			t.Errorf("Anlegen %s ohne Recht: HTTP %d", art, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	h.MasterDataAdd(rec, withArt("POST", "/stammdaten/neu/unbekannt", "unbekannt"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unbekannte Art: HTTP %d", rec.Code)
	}

	// Menüband: ohne Recht grau mit Grund (gleiche Tasten wie mit Recht), mit Recht frei
	if _, ok := masterDataGroup(&BaseData{Page: "infrastructure", navCan: func(string) bool { return true }}); ok {
		t.Error("Gruppe Stammdaten im klassischen Rahmen")
	}
	none := &BaseData{Page: "infrastructure", NewFrame: true, navCan: func(string) bool { return false }}
	g, ok := masterDataGroup(none)
	if !ok || len(g.Items) != 3 {
		t.Fatalf("Menüband-Gruppe ohne Recht: %v %+v", ok, g.Items)
	}
	for _, it := range g.Items {
		if it.Why == "" {
			t.Errorf("%s ohne Recht nicht grau", it.Key)
		}
	}
	both := &BaseData{Page: "infrastructure", NewFrame: true, navCan: func(string) bool { return true }}
	g, ok = masterDataGroup(both)
	if !ok || len(g.Items) != 3 {
		t.Fatalf("Menüband-Gruppe mit Recht: %v %+v", ok, g.Items)
	}
	for _, it := range g.Items {
		if it.Why != "" {
			t.Errorf("%s mit Recht grau: %s", it.Key, it.Why)
		}
	}
	sys := &BaseData{Page: "infrastructure", NewFrame: true, IsSystemUser: true, navCan: func(string) bool { return true }}
	if _, ok := masterDataGroup(sys); ok {
		t.Error("Menüband-Gruppe Stammdaten am Systembenutzer sichtbar")
	}
	if g, _ := masterDataGroup(&BaseData{Page: "tickets", NewFrame: true, navCan: func(string) bool { return false }}); len(g.Items) != 2 || g.Items[0].Key != "md-add-cost" {
		t.Errorf("Tickets: nur Kostenstelle und Zusammenführen erwartet, %+v", g.Items)
	}
	if _, ok := masterDataGroup(&BaseData{Page: "dashboard", NewFrame: true, navCan: func(string) bool { return true }}); ok {
		t.Error("Gruppe Stammdaten auf einer Seite ohne Auswahlfeld")
	}
	if _, ok := masterDataGroup(&BaseData{Page: "inventory", NewFrame: true, Stock: &stockFrame{Page: "moves"}, navCan: func(string) bool { return true }}); ok {
		t.Error("Gruppe Stammdaten in den Lagerbewegungen")
	}
	d, ok := navDefByKey("masterdata")
	if !ok || d.show(&BaseData{navCan: func(string) bool { return false }}) || !d.show(&BaseData{navCan: func(p string) bool { return p == permDirectoryAdmin }}) {
		t.Error("Menüeintrag Stammdaten zusammenführen hängt nicht an den Rechten")
	}
}

// Kostenstellen zusammenführen: Die Rechte-Sperre nimmt dieselbe Ersatzregel wie die Seite an
// („Rollen verwalten“ überall genügt) – sonst sähe man die Vorschau und bekäme dann 403.
func TestMasterDataMergeGateAltPerm(t *testing.T) {
	_, perm, refType, _, ok := matchGate("POST", "/admin/stammdaten/kostenstelle/zusammenfuehren")
	if !ok || perm != permCostCenters || refType != gateEverywhere {
		t.Fatalf("Regel Kostenstellen zusammenführen: %v %q %q", ok, perm, refType)
	}
	set := func(ps ...string) func(string) bool {
		return func(p string) bool {
			for _, x := range ps {
				if x == p {
					return true
				}
			}
			return false
		}
	}
	cases := []struct {
		name            string
		admin           bool
		has, everywhere func(string) bool
		want            bool
	}{
		{"Rollen verwalten überall", false, set("system.manage_roles"), set("system.manage_roles"), true},
		{"Kostenstellen überall", false, set(permCostCenters), set(permCostCenters), true},
		{"Kostenstellen nur in Abteilung", false, set(permCostCenters), set(), false},
		{"Rollen verwalten nur in Abteilung", false, set("system.manage_roles"), set(), false},
		{"ohne Recht", false, set(), set(permCostCenters, "system.manage_roles"), false},
		{"Administrator", true, set(), set(), true},
	}
	for _, c := range cases {
		if got := gateEverywhereOK(perm, c.admin, c.has, c.everywhere); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
	// Seite und Sperre urteilen gleich
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == "system.manage_roles" }}
	if !h.mayMergeMaster(httptest.NewRequest("GET", "/admin/stammdaten", nil), "cost_center") {
		t.Error("Seite lässt „Rollen verwalten“ überall nicht zusammenführen")
	}
}
