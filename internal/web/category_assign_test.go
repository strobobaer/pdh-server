package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/extsync"
	"pdh/pkg/database"
)

// Zuständigkeit an der Kategorie (0.82.101, Entwurf Abschnitt 4): Personen und
// Gruppen nur aus Abteilungen, in denen die Person „Tickets bearbeiten“ oder
// „Störungen bearbeiten“ hat; Speichern mit einer fremden Gruppe → 403.
func TestCategoryFormOptionsByDept(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skip("Labor-Datenbank nicht erreichbar: ", err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(database.RunMigrations(ctx, pool, "../../migrations"))
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		must(pool.QueryRow(ctx, q, args...).Scan(&s))
		return s
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	deptA := id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "Zust A "+sfx)
	deptB := id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "Zust B "+sfx)
	newUser := func(name string, dept any) string {
		return id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, department_id)
			VALUES ($1::text, $1::text || '@x', 'x', $2, 'Zust', 'viewer', '', '', $3::uuid) RETURNING id::text`, name+sfx, name, dept)
	}
	actor := newUser("kati", nil)
	uA, uB := newUser("anton", deptA), newUser("berta", deptB)
	gA := id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "Gruppe A "+sfx, deptA)
	gB := id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "Gruppe B "+sfx, deptB)
	cat := id(`INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, "Zust"+sfx)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM categories WHERE id = $1::uuid`, cat)
		_, _ = pool.Exec(ctx, `DELETE FROM user_groups WHERE id IN ($1::uuid, $2::uuid)`, gA, gB)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1::uuid, $2::uuid, $3::uuid)`, actor, uA, uB)
		_, _ = pool.Exec(ctx, `DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid)`, deptA, deptB)
	}()
	grant := func(perm string, dept any) {
		_, err := pool.Exec(ctx, `INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
			SELECT $1::uuid, p.id, true, $2::uuid FROM permissions p WHERE p.key = $3`, actor, dept, perm)
		must(err)
	}
	grant("categories.manage", nil)
	grant("tickets.edit", deptA)
	rb := rbac.NewService(rbac.NewRepository(pool))
	must(rb.Warm(ctx))
	h := &Handler{db: pool, rbac: rb}
	asActor := func(req *http.Request) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: actor, FirstName: "Kati", Role: "viewer"}))
	}

	us, gs := h.assignOptions(asActor(httptest.NewRequest(http.MethodGet, "/categories", nil)))
	has := func(ids map[string]bool, want string) bool { return ids[want] }
	uids, gids := map[string]bool{}, map[string]bool{}
	for _, u := range us {
		uids[u.ID] = true
	}
	for _, g := range gs {
		gids[g.ID] = true
	}
	if !has(uids, uA) || has(uids, uB) || has(uids, actor) {
		t.Errorf("Personen: A %v, B %v, ohne Abteilung %v – erwartet nur A", uids[uA], uids[uB], uids[actor])
	}
	if !has(gids, gA) || has(gids, gB) {
		t.Errorf("Gruppen: A %v, B %v – erwartet nur A", gids[gA], gids[gB])
	}

	save := func(vals url.Values) *httptest.ResponseRecorder {
		vals.Set("id", cat)
		vals.Set("name", "Zust"+sfx)
		vals.Set("color", "#6366f1")
		vals.Set("icon", "ti-hash")
		req := httptest.NewRequest(http.MethodPost, "/categories", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.CategorySaveWeb(w, asActor(req))
		return w
	}
	stored := func() (g, u, r string) {
		must(pool.QueryRow(ctx, `SELECT COALESCE(assign_group_id::text, ''), COALESCE(assign_user_id::text, ''),
			COALESCE(responsible_user_id::text, '') FROM categories WHERE id = $1::uuid`, cat).Scan(&g, &u, &r))
		return
	}
	if w := save(url.Values{"assign_group_id": {gB}}); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Gruppe: %d, erwartet 403", w.Code)
	}
	if w := save(url.Values{"assign_user_id": {uB}}); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Person: %d, erwartet 403", w.Code)
	}
	if g, u, _ := stored(); g != "" || u != "" {
		t.Fatalf("abgelehnt, aber gespeichert: %q %q", g, u)
	}
	if w := save(url.Values{"assign_group_id": {gA}, "assign_user_id": {uA}, "responsible_user_id": {uA}}); w.Code != http.StatusSeeOther {
		t.Fatalf("eigene Abteilung: %d %s", w.Code, w.Body.String())
	}
	if g, u, r := stored(); g != gA || u != uA || r != uA {
		t.Fatalf("gespeichert %q %q %q", g, u, r)
	}
	// Eine gespeicherte fremde Gruppe (von jemand mit mehr Rechten) bleibt beim
	// Speichern ohne Änderung erhalten.
	_, err = pool.Exec(ctx, `UPDATE categories SET assign_group_id = $2::uuid WHERE id = $1::uuid`, cat, gB)
	must(err)
	if w := save(url.Values{"assign_group_id": {gB}, "assign_user_id": {uA}, "responsible_user_id": {uA}}); w.Code != http.StatusSeeOther {
		t.Fatalf("unveränderte fremde Gruppe: %d", w.Code)
	}
	if g, _, _ := stored(); g != gB {
		t.Fatalf("fremde Gruppe verloren: %q", g)
	}
	// Entfernen der fremden Gruppe darf nur, wer sie auch wählen dürfte.
	if w := save(url.Values{"assign_group_id": {""}, "assign_user_id": {uA}, "responsible_user_id": {uA}}); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Gruppe entfernen: %d, erwartet 403", w.Code)
	}
}

// Formular der Kategorie und Zeile der Liste „Kategorie“ zeigen die drei
// Auswahlen; ein gespeicherter Wert außerhalb der Auswahl bleibt gewählt.
func TestCategoryAssignRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	h := &Handler{}
	const gid, uid = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	picks := h.assignPicks(context.Background(), categoryAssignNames, assignValues{Group: gid, User: "33333333-3333-4333-8333-333333333333"},
		[]UserOption{{ID: uid, Name: "Anton Zust"}}, []groupView{{ID: gid, Name: "Schlosser", DepartmentName: "Halle A"}})
	sel := &categoryView{ID: "c1", Name: "Energie", Color: "#f59e0b", Icon: "ti-bolt", Active: true, GroupID: gid}
	out := renderPage(t, tmpl, "categories", CategoriesPageData{CanManage: true, Icons: categoryIcons,
		Categories: []categoryView{*sel}, Selected: sel, Assign: picks})
	for _, want := range []string{`name="assign_group_id"`, `name="assign_user_id"`, `name="responsible_user_id"`,
		`<option value="` + gid + `" selected>Schlosser (Halle A)</option>`, "Anton Zust", "Zuständigkeit",
		"nicht in deiner Auswahl – bleibt erhalten", "– keine Vorgabe –"} {
		if !strings.Contains(out, want) {
			t.Errorf("Kategorien ohne %q", want)
		}
	}
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{Kind: extsync.KindCategory, Label: "Kategorie", Count: 1, Assign: true,
		Rows: []syncMapEntryRow{{Foreign: "E1", Target: "c1", Current: "c1",
			Assign: h.assignPicks(context.Background(), syncMapAssignNames(extsync.KindCategory, 0), assignValues{User: uid},
				[]UserOption{{ID: uid, Name: "Anton Zust"}}, nil)}}}}
	out = renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true, TargetLabel: "Störmeldung", Maps: mv})
	for _, want := range []string{`name="m_ag_category_0"`, `name="m_au_category_0"`, `name="m_ar_category_0"`,
		`<option value="` + uid + `" selected>Anton Zust</option>`, "Zuständigkeit für diese Nummer", "<details class=\"sy-map-tr\" style=\"margin-top:6px\" open>"} {
		if !strings.Contains(out, want) {
			t.Errorf("Liste „Kategorie“ ohne %q", want)
		}
	}
}
