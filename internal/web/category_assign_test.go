package web

import (
	"context"
	"fmt"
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
	uA, uB, uA2 := newUser("anton", deptA), newUser("berta", deptB), newUser("anna", deptA)
	gA := id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "Gruppe A "+sfx, deptA)
	gB := id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "Gruppe B "+sfx, deptB)
	cat := id(`INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, "Zust"+sfx)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM categories WHERE id = $1::uuid`, cat)
		_, _ = pool.Exec(ctx, `DELETE FROM user_groups WHERE id IN ($1::uuid, $2::uuid)`, gA, gB)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1::uuid, $2::uuid, $3::uuid, $4::uuid)`, actor, uA, uB, uA2)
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

	saveAs := func(catID string, hx bool, vals url.Values) *httptest.ResponseRecorder {
		vals.Set("id", catID)
		vals.Set("name", "Zust"+sfx)
		vals.Set("color", "#6366f1")
		vals.Set("icon", "ti-hash")
		req := httptest.NewRequest(http.MethodPost, "/categories", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if hx {
			req.Header.Set("HX-Request", "true")
		}
		w := httptest.NewRecorder()
		h.CategorySaveWeb(w, asActor(req))
		return w
	}
	// Abgelehnt: als htmx-Anfrage 403, sonst Rücksprung mit Meldung (?err=).
	save := func(vals url.Values) *httptest.ResponseRecorder {
		w := saveAs(cat, false, vals)
		if loc := w.Header().Get("Location"); w.Code == http.StatusSeeOther && strings.Contains(loc, "err=") {
			if hw := saveAs(cat, true, vals); hw.Code != http.StatusForbidden {
				t.Fatalf("abgelehnt mit Meldung %s, aber htmx-Anfrage: %d", loc, hw.Code)
			}
			w.Code = http.StatusForbidden
		}
		return w
	}
	// Schlusskorrektur A8: unbekannte oder ungültige Kennung speichert nichts.
	for _, bad := range []string{"aaaaaaaa-1111-4111-8111-111111111111", "kaputt"} {
		w := saveAs(bad, false, url.Values{})
		if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "err=") || strings.Contains(loc, "msg=") {
			t.Fatalf("Kennung %q: %d %s", bad, w.Code, loc)
		}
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
	// Ausgeschiedene Person (deaktiviert) sperrt das Feld nicht: ersetzen und leeren geht.
	_, err = pool.Exec(ctx, `UPDATE categories SET assign_group_id = $2::uuid WHERE id = $1::uuid`, cat, gA)
	must(err)
	_, err = pool.Exec(ctx, `UPDATE users SET active = false WHERE id = $1::uuid`, uA)
	must(err)
	if w := save(url.Values{"assign_group_id": {gA}, "assign_user_id": {uA2}, "responsible_user_id": {uA}}); w.Code != http.StatusSeeOther {
		t.Fatalf("deaktivierte Person ersetzen: %d %s", w.Code, w.Body.String())
	}
	if w := save(url.Values{"assign_group_id": {gA}, "assign_user_id": {uA2}, "responsible_user_id": {""}}); w.Code != http.StatusSeeOther {
		t.Fatalf("deaktivierte Person leeren: %d %s", w.Code, w.Body.String())
	}
	if _, u, r := stored(); u != uA2 || r != "" {
		t.Fatalf("nach Ersetzen/Leeren: %q %q", u, r)
	}
	// Eine deaktivierte Person neu wählen geht nicht.
	if w := save(url.Values{"assign_group_id": {gA}, "assign_user_id": {uA}, "responsible_user_id": {""}}); w.Code != http.StatusForbidden {
		t.Fatalf("deaktivierte Person neu wählen: %d, erwartet 403", w.Code)
	}
	// Auch eine aufgelöste Gruppe lässt sich entfernen.
	_, err = pool.Exec(ctx, `UPDATE user_groups SET active = false WHERE id = $1::uuid`, gA)
	must(err)
	if w := save(url.Values{"assign_group_id": {""}, "assign_user_id": {uA2}, "responsible_user_id": {""}}); w.Code != http.StatusSeeOther {
		t.Fatalf("aufgelöste Gruppe entfernen: %d %s", w.Code, w.Body.String())
	}

	// Zusatzrunde (Codex): die Rechteprüfung läuft über dieselbe Transaktion –
	// mit nur einer Verbindung im Pool wartet das Speichern nicht auf eine zweite.
	cfg, err := pgxpool.ParseConfig(dsn)
	must(err)
	cfg.MaxConns = 1
	pool1, err := pgxpool.NewWithConfig(ctx, cfg)
	must(err)
	defer pool1.Close()
	gA2 := id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "Gruppe A2 "+sfx, deptA)
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM user_groups WHERE id = $1::uuid`, gA2) }()
	h1 := &Handler{db: pool1, rbac: rb}
	vals := url.Values{"id": {cat}, "name": {"Zust" + sfx}, "color": {"#6366f1"}, "icon": {"ti-hash"},
		"assign_group_id": {gA2}, "assign_user_id": {uA2}, "responsible_user_id": {""}}
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/categories", strings.NewReader(vals.Encode())).WithContext(tctx)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h1.CategorySaveWeb(w, asActor(req))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "msg=") {
		t.Fatalf("eine Verbindung im Pool: %d %s", w.Code, loc)
	}
	if g, _, _ := stored(); g != gA2 {
		t.Fatalf("Gruppe nicht gespeichert: %q", g)
	}
}

// Formular der Kategorie und Zeile der Liste „Kategorie“ zeigen die drei
// Auswahlen; ein gespeicherter Wert außerhalb der Auswahl bleibt gewählt.
func TestCategoryAssignRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const gid, uid, gone = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	set := newAssignOptionSet([]UserOption{{ID: uid, Name: "Anton Zust"}}, []groupView{{ID: gid, Name: "Schlosser", DepartmentName: "Halle A"}})
	picks := assignPicks(categoryAssignNames, assignValues{Group: gid, User: gone}, set, map[string]string{gone: "Otto Weg"}, false)
	sel := &categoryView{ID: "c1", Name: "Energie", Color: "#f59e0b", Icon: "ti-bolt", Active: true, GroupID: gid}
	out := renderPage(t, tmpl, "categories", CategoriesPageData{CanManage: true, Icons: categoryIcons,
		Categories: []categoryView{*sel}, Selected: sel, Assign: picks})
	for _, want := range []string{`name="assign_group_id"`, `name="assign_user_id"`, `name="responsible_user_id"`,
		`<option value="` + gid + `" selected>Schlosser (Halle A)</option>`, "Anton Zust", "Zuständigkeit",
		"Otto Weg (nicht in deiner Auswahl – bleibt erhalten)", "– keine Vorgabe –"} {
		if !strings.Contains(out, want) {
			t.Errorf("Kategorien ohne %q", want)
		}
	}
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{Kind: extsync.KindCategory, Label: "Kategorie", Count: 1, Assign: true,
		AssignGroups: set.Groups, AssignUsers: set.Users,
		Rows: []syncMapEntryRow{{Foreign: "E1", Target: "c1", Current: "c1",
			Assign: assignPicks(syncMapAssignNames(extsync.KindCategory, 0), assignValues{User: uid}, set, nil, true)}}}}
	out = renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true, TargetLabel: "Störmeldung", Maps: mv})
	for _, want := range []string{`name="m_ag_category_0"`, `name="m_au_category_0"`, `name="m_ar_category_0"`,
		`<option value="` + uid + `" selected>Anton Zust</option>`, "Zuständigkeit für diese Nummer", " open>",
		`data-assign-list="user"`, `<template id="sy-assign-user">`, "pdhSyncAssignFill"} {
		if !strings.Contains(out, want) {
			t.Errorf("Liste „Kategorie“ ohne %q", want)
		}
	}
}

// Seitengröße: die Personen-Liste steht im Reiter Zuordnungen EINMAL, egal wie
// viele Nummern die Liste „Kategorie“ hat – und ohne Bearbeiten-Recht gar nicht.
func TestSyncMapsAssignOptionsOnce(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	var cat, uid string
	if err := h.db.QueryRow(ctx, `INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, "Einmal"+sfx).Scan(&cat); err != nil {
		t.Fatal(err)
	}
	name := "Optionella" + sfx
	if err := h.db.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', $2, 'Einmal', '', '') RETURNING id::text`, "einmal"+sfx, name).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = h.db.Exec(c, `DELETE FROM sync_map_entries WHERE profile_id = $1::uuid`, id)
		_, _ = h.db.Exec(c, `DELETE FROM categories WHERE id = $1::uuid`, cat)
		_, _ = h.db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	for i := 0; i < 6; i++ {
		if err := h.syncStore().SetMapEntry(ctx, id, extsync.KindCategory, fmt.Sprintf("K%d", i), cat); err != nil {
			t.Fatal(err)
		}
	}
	p := &extsync.Profile{ID: id, TargetType: extsync.RefFault, SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	render := func(canEdit bool) string {
		r := httptest.NewRequest("GET", "/sync/"+id+"?tab=maps", nil)
		mv := syncMapsView(p, nil, nil, nil, nil, false)
		mv.Kinds = h.syncMapKinds(ctx, r, p, canEdit)
		return renderPage(t, h.tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: canEdit, TargetLabel: "Störmeldung", Maps: mv})
	}
	out := render(true)
	if n := strings.Count(out, name); n != 1 {
		t.Errorf("Person steht %d-mal auf der Seite, erwartet einmal (9 Zeilen)", n)
	}
	if n := strings.Count(out, `data-assign-list="user"`); n != 2*9 {
		t.Errorf("%d Personen-Felder, erwartet %d", n, 2*9)
	}
	out = render(false)
	if strings.Contains(out, name) || strings.Contains(out, `id="sy-assign-user"`) {
		t.Error("ohne Bearbeiten-Recht steht die Personen-Liste auf der Seite")
	}
}
