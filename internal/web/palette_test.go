package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Befehlszeile Strg+K (0.90.0 Teil 2): Aktionen, Seiten, Anlagen – nur Erlaubtes.

func paletteKinds(items []paletteItem) map[string]int {
	out := map[string]int{}
	for _, it := range items {
		out[it.Kind]++
	}
	return out
}

func paletteHas(items []paletteItem, kind, label string) bool {
	for _, it := range items {
		if it.Kind == kind && it.Label == label {
			return true
		}
	}
	return false
}

func TestPaletteSearch(t *testing.T) {
	assets := []paletteAsset{{ID: "a1", Name: "Netzpresse 4"}}
	net := &BaseData{Page: "dashboard", navCan: func(p string) bool { return p == permNetwork || p == "faults.edit" }}
	items := paletteItems(net, buildAreas(net, uiAreaPrefs{}), "netz", assets)
	if !paletteHas(items, "page", "Netzwerk") {
		t.Errorf("Seite Netzwerk fehlt: %+v", items)
	}
	if paletteKinds(items)["asset"] != 0 {
		t.Error("Anlagen ohne Ansichtsrecht der Infrastruktur")
	}
	none := &BaseData{Page: "dashboard", navCan: func(string) bool { return false }}
	if paletteHas(paletteItems(none, buildAreas(none, uiAreaPrefs{}), "netz", assets), "page", "Netzwerk") {
		t.Error("Seite ohne Recht gefunden")
	}
	infra := &BaseData{Page: "dashboard", CanViewInfra: true, navCan: func(string) bool { return false }}
	items = paletteItems(infra, buildAreas(infra, uiAreaPrefs{}), "netz", assets)
	if !paletteHas(items, "asset", "Netzpresse 4") {
		t.Errorf("Anlage fehlt: %+v", items)
	}
	for _, it := range items {
		if it.Kind == "asset" && it.Href != "/infrastructure/a1" {
			t.Errorf("Anlage verlinkt %q", it.Href)
		}
	}
	short := paletteItems(net, buildAreas(net, uiAreaPrefs{Favorites: []string{"network"}}), "n", assets)
	k := paletteKinds(short)
	if k["asset"] != 0 || !paletteHas(short, "action", "Störung melden") || !paletteHas(short, "page", "Netzwerk") {
		t.Errorf("kurze Eingabe: nur Aktionen und Favoriten erwartet: %+v", short)
	}
	if paletteHas(short, "action", "Aufgabe anlegen") {
		t.Error("Aktion ohne Anlegen-Recht")
	}
	for _, it := range paletteItems(net, buildAreas(net, uiAreaPrefs{}), "", nil) {
		if it.Kind == "action" && !strings.HasPrefix(it.Href, "#create:") {
			t.Errorf("Aktion %q ohne Anlegen-Verweis: %q", it.Label, it.Href)
		}
	}
	b, err := json.Marshal(map[string]any{"items": []paletteItem{{Kind: "asset", Label: `<b>"x"</b>`}}})
	if err != nil || !json.Valid(b) || strings.Contains(string(b), "<b>") {
		t.Errorf("JSON nicht sicher: %s", b)
	}
	rec := httptest.NewRecorder()
	(&Handler{}).PaletteWeb(rec, httptest.NewRequest("GET", "/api/palette?q=netz", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("ohne Anmeldung: HTTP %d", rec.Code)
	}
}

func TestFramePaletteHooks(t *testing.T) {
	// seit 0.82.67 öffnet „Suchen“ im Band Start die Befehlszeile (Entwurf 11.5), die Suchzeile
	// in der Kopfleiste entfällt; Strg+K bleibt (pdh-frame.js)
	out := renderFrameForTest(t, "server_config", frameData(t, nil))
	if !strings.Contains(out, `data-ribbon-action="search"`) || strings.Contains(out, "data-palette-open") {
		t.Error("Suchen nicht im Band Start oder Suchzeile noch in der Kopfleiste")
	}
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "e.key === 'k'") {
		t.Error("Strg+K fehlt")
	}
	if strings.Contains(renderFrameForTest(t, "server_config", frameTestData(false)), "data-palette-open") {
		t.Error("Suchzeile im klassischen Rahmen")
	}
}

// Strg+K mit Vorgängen (0.82.87): Treffer mit Art und Status, Link zur Detailseite.
func TestPaletteRecords(t *testing.T) {
	b := &BaseData{Lang: "de", navCan: func(string) bool { return true }}
	items := paletteItems(b, areaView{}, "pumpe", nil,
		paletteRecord{Kind: "fault", ID: "f1", Title: "Pumpe undicht", Status: "detected"},
		paletteRecord{Kind: "ticket", ID: "t1", Title: "Pumpe tauschen", Status: "resolved"})
	var got []string
	for _, it := range items {
		if it.Kind == "record" {
			got = append(got, it.Href+"|"+it.Hint)
		}
	}
	if strings.Join(got, ",") != "/faults/f1|Störung · Offen,/tickets/t1|Ticket · Erledigt" {
		t.Errorf("Vorgänge: %v", got)
	}
	var more []string
	for _, it := range paletteItems(b, areaView{}, "pumpe", nil,
		paletteRecord{Kind: "task", ID: "a1", Title: "Pumpe prüfen", Status: "done"},
		paletteRecord{Kind: "maintenance", ID: "m1", Title: "Pumpe warten", Status: "open"},
		paletteRecord{Kind: "project", ID: "p1", Title: "Pumpenhaus", Status: "paused"},
		paletteRecord{Kind: "kvp", ID: "k1", Title: "Pumpe leiser", Status: "review"}) {
		if it.Kind == "record" {
			more = append(more, it.Href+"|"+it.Hint)
		}
	}
	if strings.Join(more, ",") != "/tasks/a1|Aufgabe · Erledigt,/maintenance/tasks/m1|Wartung · Offen,/projects/p1|Projekt · Pausiert,/kvp/k1|KVP · In Bewertung" {
		t.Errorf("weitere Arten: %v", more)
	}
	if (&Handler{}).paletteRecords(httptest.NewRequest("GET", "/", nil), "x") != nil {
		t.Error("ein Zeichen oder ohne Datenbank: keine Vorgänge")
	}
}

// Ersatzteile im Suchfeld (Entwurf 6.3 Baum und Detail): nur mit Recht am Teil.
func TestPalettePartsNeedView(t *testing.T) {
	parts := []palettePart{
		{ID: "p1", Number: "4711", Name: "Dichtung", Unit: "Stück", Stock: 3, Location: "Lager › Fach 7", Locations: 2},
		{ID: "p2", Number: "4712", Name: "Lager", Unit: "Stück", Stock: 1.5},
	}
	if got := palettePartItems("de", parts, func(string) bool { return false }); len(got) != 0 {
		t.Errorf("ohne Recht Treffer: %+v", got)
	}
	if got := palettePartItems("de", parts, nil); len(got) != 0 {
		t.Errorf("ohne Prüfung Treffer (fail-closed): %+v", got)
	}
	got := palettePartItems("de", parts, func(id string) bool { return id == "p1" })
	if len(got) != 1 || got[0].Kind != "part" || got[0].Href != "/inventory/p1" || got[0].Label != "Dichtung" ||
		got[0].Hint != "Ersatzteil 4711 · Lager › Fach 7 (+1)" {
		t.Errorf("nur erlaubtes Teil mit Lagerort erwartet: %+v", got)
	}
	got = palettePartItems("de", parts, func(string) bool { return true })
	if len(got) != 2 || got[1].Hint != "Ersatzteil 4712 · Bestand 1,5 Stück" {
		t.Errorf("Teil ohne Lagerort zeigt den Bestand: %+v", got)
	}
	many := make([]palettePart, 25)
	for i := range many {
		many[i] = palettePart{ID: "x" + string(rune('a'+i)), Name: "Teil"}
	}
	if n := len(palettePartItems("de", many, func(string) bool { return true })); n != paletteAssetMax {
		t.Errorf("höchstens %d Teile, erhalten %d", paletteAssetMax, n)
	}
	req := httptest.NewRequest("GET", "/api/palette?q=dichtung", nil)
	if (&Handler{}).paletteParts(req, "dichtung", "de") != nil {
		t.Error("ohne Datenbank und Rechtedienst: keine Teile")
	}
	if (&Handler{hasPermHook: func(*http.Request, string) bool { return false }}).paletteParts(req, "dichtung", "de") != nil {
		t.Error("ohne inventory.view: keine Teile")
	}
}

// Ersatzteile im Suchfeld gegen die Labor-Datenbank: Teil an einer Anlage einer fremden
// Abteilung fehlt, ohne inventory.view gibt es keine Teile.
func TestPalettePartsDeptScope(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		must(pool.QueryRow(ctx, q, args...).Scan(&s))
		return s
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	depA := id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "Lager A "+sfx)
	depB := id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "Lager B "+sfx)
	infraA := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'line', $2::uuid) RETURNING id::text`, "Presse "+sfx, depA)
	infraB := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'line', $2::uuid) RETURNING id::text`, "Fräse "+sfx, depB)
	role, noRole := "lagera"+sfx, "ohne"+sfx
	for _, k := range []string{role, noRole} {
		_, err = pool.Exec(ctx, `INSERT INTO roles (key, label, level) VALUES ($1, 'Lager', 40)`, k)
		must(err)
	}
	newUser := func(name, role string) string {
		return id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', 'L', 'S', $2, '', '') RETURNING id::text`, name+sfx, role)
	}
	user, other := newUser("pl", role), newUser("po", noRole)
	part := func(no string, infra any) string {
		return id(`INSERT INTO spare_parts (part_number, name, infrastructure_id, created_by)
			VALUES ($1, $2, $3::uuid, $4::uuid) RETURNING id::text`, no, "Dichtung PT"+sfx+" "+no, infra, user)
	}
	pA, pB, pN := part("A"+sfx, infraA), part("B"+sfx, infraB), part("N"+sfx, nil)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM spare_parts WHERE id IN ($1::uuid, $2::uuid, $3::uuid)`, pA, pB, pN)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1::uuid, $2::uuid)`, user, other)
		_, _ = pool.Exec(ctx, `DELETE FROM roles WHERE key IN ($1, $2)`, role, noRole)
		_, _ = pool.Exec(ctx, `DELETE FROM infrastructure WHERE id IN ($1::uuid, $2::uuid)`, infraA, infraB)
		_, _ = pool.Exec(ctx, `DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid)`, depA, depB)
	}()
	_, err = pool.Exec(ctx, `INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, $2::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'inventory.view'`, role, depA)
	must(err)
	rb := rbac.NewService(rbac.NewRepository(pool))
	must(rb.Warm(ctx))
	h := &Handler{db: pool, rbac: rb}
	as := func(uid, rk string) *http.Request {
		req := httptest.NewRequest("GET", "/api/palette", nil)
		return req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: uid, Role: users.Role(rk)}))
	}
	got := map[string]bool{}
	for _, it := range h.paletteParts(as(user, role), "PT"+sfx, "de") {
		got[it.Href] = true
	}
	if !got["/inventory/"+pA] || !got["/inventory/"+pN] || got["/inventory/"+pB] || len(got) != 2 {
		t.Errorf("Abteilung A: Teil A und Teil ohne Anlage erwartet, nicht Teil B: %v", got)
	}
	if n := len(h.paletteParts(as(other, noRole), "PT"+sfx, "de")); n != 0 {
		t.Errorf("ohne inventory.view %d Teile", n)
	}
	if n := len(h.paletteParts(as(user, role), "P", "de")); n != 0 {
		t.Errorf("ein Zeichen: %d Teile", n)
	}
}
