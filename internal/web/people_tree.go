package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// Baum und Detail Paket 3b – Benutzer, Abteilungen, Organigramm (Plan
// docs/superpowers/plans/2026-12-05-baum-detail-paket3b-benutzer-rollen.md, Aufgabe 16):
// vierter Anbieter des gemeinsamen Baums links im neuen Rahmen. Abteilungen sind die
// Knoten, Personen die Blätter; „Abteilungen & Gruppen“ und „Organigramm“ stehen als feste
// Blätter oben. Die Sicht ist nie weiter als die Seite heute: Personen nur mit „Benutzer
// verwalten“ oder als Unterstellte. Der Rollenbaum (Art „roles“) folgt in roles_tree.go.

// Blatt-Kennungen der festen Blätter und der Knoten dieses Baums.
const (
	peopleLeafOrg   = "leaf-org"
	peopleLeafOver  = "leaf-overview"
	peopleLeafChart = "leaf-chart"
	peopleNodeStr   = "g:struktur"
	peopleNoneID    = "none"
)

// peopleFrame: Baum links und Angaben für Menüband und Mitte der Personenseiten.
type peopleFrame struct {
	Tree *treeView
	Kind string // "people" | "roles"
	Sel  string // gewähltes Blatt: "u:<id>", "org", "chart", "r:<key>"
	Dept string // gewählte Abteilung ("" = alle, "none" = ohne Abteilung)

	// Menüband (people_ribbon.go)
	Page   string     // users (Liste) | user (Person) | org | chart
	Person string     // gewählte Person: Detailseite oder aufgeklappte Zeile
	Acts   peopleActs // was die Person an dieser Person darf
	Role   *rolesSel  // Rollenseite (Art "roles"): gewählte Rolle, nil = keine
	// Editing: Rollenseite, der Stift (?edit=1) hat sie zum Bearbeiten geöffnet.
	Editing bool
}

// peopleRow: eine Person für den Baum.
type peopleRow struct {
	ID, Name, DeptID, Role string
	Active                 bool
}

// peopleSight: wen die Person im Baum sehen darf – all (Benutzer verwalten) oder die
// Unterstellten (ids). Die eigene Person zählt nicht mit: die Liste zeigt sie auch nicht.
func (h *Handler) peopleSight(r *http.Request) (all bool, ids map[string]bool) {
	if h.canManageUsers(r) {
		return true, nil
	}
	ids = map[string]bool{}
	if h.users == nil {
		return false, ids
	}
	list, err := h.users.SubordinateIDs(r.Context(), getUser(r).ID)
	if err != nil {
		componentLog("benutzer").Error().Err(err).Msg("personenbaum: unterstellte")
		return false, ids
	}
	for _, id := range list {
		ids[id] = true
	}
	return false, ids
}

// deptSubtree: die Abteilung samt Unterabteilungen (nur bekannte Kennungen).
func deptSubtree(depts []deptView, id string) map[string]bool {
	out := map[string]bool{}
	if id == "" {
		return out
	}
	known := false
	for _, d := range depts {
		if d.ID == id {
			known = true
		}
	}
	if !known {
		return out
	}
	out[id] = true
	for changed := true; changed; { // die Liste steht in Baumreihenfolge, der Durchlauf bleibt trotzdem sicher
		changed = false
		for _, d := range depts {
			if d.ParentID != "" && out[d.ParentID] && !out[d.ID] {
				out[d.ID] = true
				changed = true
			}
		}
	}
	return out
}

// peopleLeafFor: zu welchem Blatt gehört die Adresse? kind "people" (Benutzer, Person,
// Abteilungen & Gruppen, Organigramm) oder "roles"; ok = die Seite gehört zu einem der Bäume.
//   - /users: Liste ("" = kein Blatt); /users/<id>[/…]: Person "u:<id>" (me ausgenommen).
//   - /admin/org-units: "org", /admin/orgchart: "chart", /admin/roles: Art roles.
func peopleLeafFor(path string, q url.Values) (sel string, ok bool) {
	_, sel, ok = peoplePageFor(path, q)
	return sel, ok
}

func peoplePageFor(path string, q url.Values) (kind, sel string, ok bool) {
	switch {
	case path == "/users":
		return "people", "", true
	case path == overviewUsersURL:
		return "people", "overview", true
	case strings.HasPrefix(path, "/users/"):
		id, _, _ := strings.Cut(strings.TrimPrefix(path, "/users/"), "/")
		switch id {
		case "", "me", "save-web", "new", "bulk":
			return "", "", false
		}
		return "people", "u:" + id, true
	case path == "/admin/org-units" || strings.HasPrefix(path, "/admin/org-units/"):
		return "people", "org", true
	case path == "/admin/orgchart" || strings.HasPrefix(path, "/admin/orgchart/"):
		return "people", "chart", true
	case path == "/admin/roles" || strings.HasPrefix(path, "/admin/roles/"):
		return "roles", "r:" + q.Get("rolle"), true
	}
	return "", "", false
}

// peopleNodeURL: Adresse eines Abteilungsknotens – auf dem Organigramm bleibt man dort.
func peopleNodeURL(base string) func(id string) string {
	return func(id string) string { return base + "?abteilung=" + url.QueryEscape(id) }
}

// buildPeopleTree: der Baum der Personenseiten. Abteilungen (Baumreihenfolge) mit ihren
// Personen; mit all alle Abteilungen, sonst nur die mit sichtbaren Personen (G5).
// canOrg / canChart schalten die festen Blätter. base: Adresse der Knoten (/users,
// /admin/orgchart).
func buildPeopleTree(depts []deptView, people []peopleRow, sel peopleFrame, canOrg, canChart, all bool, base, lang string) treeView {
	in := treeAssembleInput{Leaves: map[string][]treeLeaf{}, LeafLimit: 500, KeepEmpty: all}
	if base == "" {
		base = "/users"
	}
	in.NodeURL = peopleNodeURL(base)
	selLeaf := ""
	switch {
	case strings.HasPrefix(sel.Sel, "u:"):
		selLeaf = strings.TrimPrefix(sel.Sel, "u:")
	case sel.Sel == "overview":
		selLeaf = peopleLeafOver
	case sel.Sel == "org":
		selLeaf = peopleLeafOrg
	case sel.Sel == "chart":
		selLeaf = peopleLeafChart
	}
	in.SelLeaf = selLeaf

	if canOrg || canChart {
		name := tr(lang, "Struktur")
		in.Nodes = append(in.Nodes, treeFlat{ID: peopleNodeStr, Name: name, Path: name, Icon: "ti-sitemap"})
		in.Keep = map[string]bool{peopleNodeStr: true}
		if canOrg { // canOrg = „Benutzer verwalten“
			in.Leaves[peopleNodeStr] = append(in.Leaves[peopleNodeStr], treeLeaf{ID: peopleLeafOver, Title: tr(lang, "Übersicht"), URL: overviewUsersURL, Icon: "ti-layout-dashboard"})
		}
		if canOrg {
			in.Leaves[peopleNodeStr] = append(in.Leaves[peopleNodeStr], treeLeaf{ID: peopleLeafOrg, Title: tr(lang, "Abteilungen & Gruppen"), URL: "/admin/org-units", Icon: "ti-users-group"})
		}
		if canChart {
			in.Leaves[peopleNodeStr] = append(in.Leaves[peopleNodeStr], treeLeaf{ID: peopleLeafChart, Title: tr(lang, "Organigramm"), URL: "/admin/orgchart", Icon: "ti-hierarchy"})
		}
	}
	for _, d := range depts {
		in.Nodes = append(in.Nodes, treeFlat{ID: d.ID, ParentID: d.ParentID, Name: d.Name, Path: d.Name, Icon: "ti-users-group"})
	}
	known := map[string]bool{}
	for _, d := range depts {
		known[d.ID] = true
	}
	n := 0
	for _, p := range people {
		leaf := treeLeaf{ID: p.ID, Title: p.Name, URL: "/users/" + url.PathEscape(p.ID), Direct: true, Icon: "ti-user", Note: p.Role}
		if !p.Active {
			leaf.IconTone = "muted"
			leaf.URL += "?inactive=1" // der Baum zeigt Deaktivierte nur so – der Link behält den Filter
		}
		n++
		if p.DeptID != "" && known[p.DeptID] {
			in.Leaves[p.DeptID] = append(in.Leaves[p.DeptID], leaf)
		} else {
			in.None = append(in.None, leaf)
		}
	}
	if sel.Dept != "" && sel.Dept != peopleNoneID {
		in.Mark = map[string]bool{sel.Dept: true}
	}
	in.NoneID, in.NoneName, in.NoneIcon = peopleNoneID, tr(lang, "Ohne Abteilung"), "ti-user-question"

	label := tr(lang, "Personen")
	v := treeView{Kind: "people", Base: "/users", Plural: label, ListURL: "/users",
		TreeLabel: label, RootLabel: tr(lang, "Alle Personen"), RootIcon: "ti-users", FilterLocal: true}
	v.Nodes, v.NoInfra, v.Total = assembleTree(in)
	v.Total = n
	// Der Knoten „Struktur“ zählt keine Personen.
	for i := range v.Nodes {
		if v.Nodes[i].ID == peopleNodeStr {
			v.Nodes[i].NoCount = true
		}
	}
	if v.NoInfra != nil {
		v.NoInfra.URL = peopleNodeURL(base)(peopleNoneID)
		v.NoInfra.Active = sel.Dept == peopleNoneID
	}
	if sel.Dept != "" {
		v.Infra = sel.Dept
	}
	if selLeaf != "" {
		v.Selected = selLeaf
	}
	v.Summary = countLine(lang, n, "Person", "%d Personen")
	return v
}

// peopleRows: aktive Personen (mit showInactive auch die übrigen) für den Baum, nach dem
// Namen sortiert, eingeschränkt auf die Sicht der Person.
func (h *Handler) peopleRows(r *http.Request, all bool, ids map[string]bool, showInactive bool) []peopleRow {
	if h.db == nil || (!all && len(ids) == 0) {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, TRIM(first_name || ' ' || last_name), COALESCE(department_id::text, ''), role, active
		FROM users WHERE active OR $1 ORDER BY lower(first_name), lower(last_name)`, showInactive)
	if err != nil {
		componentLog("benutzer").Error().Err(err).Msg("personenbaum: personen")
		return nil
	}
	defer rows.Close()
	labels := h.roleLabelMap(r.Context())
	var out []peopleRow
	for rows.Next() {
		var p peopleRow
		if rows.Scan(&p.ID, &p.Name, &p.DeptID, &p.Role, &p.Active) != nil {
			continue
		}
		if !all && !ids[p.ID] {
			continue
		}
		if l := labels[p.Role]; l != "" {
			p.Role = l
		}
		out = append(out, p)
	}
	return out
}

// attachPeopleTree: Personenbaum für die Seite (BaseData.People). Nur im neuen Rahmen, nur für
// angemeldete Personen (kein Gast, kein Systembenutzer am Terminal, keine Kurzsitzung am
// Leitstand), nicht eingebettet (?embed=1) und nicht für HTMX-Teilantworten. baseData ruft sie
// nach attachSettingsTree und vor dem Menüband auf. Der Rollenbaum (Art roles) kommt aus
// attachRolesTree (roles_tree.go).
func (h *Handler) attachPeopleTree(r *http.Request, b *BaseData) {
	if b == nil || !b.NewFrame || b.Work != nil || b.Stock != nil || b.Settings != nil || b.IsSystemUser || h.db == nil {
		return
	}
	if b.IsBoardVisit || isBoardVisit(r) {
		return
	}
	if u := getUser(r); u == nil || u.ID == "" || u.IsSystemUser {
		return
	}
	q := r.URL.Query()
	if q.Get("embed") == "1" || r.Header.Get("HX-Request") == "true" {
		return
	}
	kind, sel, ok := peoplePageFor(r.URL.Path, q)
	if !ok {
		return
	}
	if kind == "roles" {
		h.attachRolesTree(r, b, sel)
		return
	}
	all, ids := h.peopleSight(r)
	canOrg := all // „Abteilungen & Gruppen“ und die Abteilungsliste: wie die Seite (canManageUsers)
	canChart := h.canManageRoles(r)
	showInactive := q.Get("inactive") == "1"
	rows := h.peopleRows(r, all, ids, showInactive)
	if len(rows) == 0 && !canOrg && !canChart {
		return // nichts zu zeigen: kein leerer Baum
	}
	depts := peopleShownDepts(h.loadDepartments(r.Context()), rows, all)
	f := &peopleFrame{Kind: "people", Sel: sel}
	switch d := q.Get("abteilung"); {
	case d == peopleNoneID:
		f.Dept = d
	case d != "" && len(deptSubtree(depts, d)) > 0:
		f.Dept = d
	}
	base := "/users"
	if sel == "chart" {
		base = "/admin/orgchart"
	}
	v := buildPeopleTree(depts, rows, *f, canOrg, canChart, all, base, b.Lang)
	v.View = peopleTreeView(r.URL.Path, q)
	v.BackURL = (&url.URL{Path: r.URL.Path, RawQuery: "baum=1"}).String()
	if r.URL.Path != "/users" {
		v.BackURL = "/users?baum=1"
	}
	f.Tree = &v
	switch {
	case strings.HasPrefix(sel, "u:"):
		f.Page, f.Person = "user", strings.TrimPrefix(sel, "u:")
	case sel == "org" || sel == "chart" || sel == "overview":
		f.Page = sel
	default:
		f.Page = "users"
		if o := q.Get("open"); bareUUIDRe.MatchString(o) && h.personVisible(r, o) {
			f.Person = o
		}
	}
	f.Acts = h.peopleActsFor(r, f.Person)
	b.People = f
}

// peopleTreeView: was am Handy zuerst zu sehen ist – "tree" (der Baum), "list" (die Liste mit
// Auswahl) oder "detail" (die Seite mit „Zurück“). ?baum=1 (Ziel von „Zurück“) immer der Baum.
func peopleTreeView(path string, q url.Values) string {
	if q.Get("baum") == "1" {
		return "tree"
	}
	if path != "/users" {
		return "detail"
	}
	for k := range q {
		switch k {
		case "baum", "bereich", "inactive", "note":
		default:
			return "list"
		}
	}
	return "tree"
}

// userDepartmentIDs: Abteilung je Person (users.department_id); ohne Eintrag = ohne Abteilung.
// Ein Fehler wird weitergegeben – eine halbe Zuordnung würde „Ohne Abteilung“ falsch füllen.
func (h *Handler) userDepartmentIDs(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	if h.db == nil {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, department_id::text FROM users WHERE department_id IS NOT NULL`)
	if err != nil {
		componentLog("benutzer").Error().Err(err).Msg("abteilung je person")
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, d string
		if err := rows.Scan(&id, &d); err != nil {
			componentLog("benutzer").Error().Err(err).Msg("abteilung je person: zeile")
			return nil, err
		}
		out[id] = d
	}
	if err := rows.Err(); err != nil {
		componentLog("benutzer").Error().Err(err).Msg("abteilung je person: lesen")
		return nil, err
	}
	return out, nil
}

// peopleShownDepts: die Abteilungen, die der Baum zeigt. Mit „Benutzer verwalten“ alle; sonst nur
// die, in denen sichtbare Personen sitzen – ohne die Namen übergeordneter Abteilungen, die die
// Person auf der Seite nicht sieht (K5). Ein Knoten hängt am nächsten gezeigten Vorfahren.
func peopleShownDepts(depts []deptView, people []peopleRow, all bool) []deptView {
	if all {
		return depts
	}
	has := map[string]bool{}
	for _, p := range people {
		if p.DeptID != "" {
			has[p.DeptID] = true
		}
	}
	byID := map[string]deptView{}
	for _, d := range depts {
		byID[d.ID] = d
	}
	var out []deptView
	for _, d := range depts {
		if !has[d.ID] {
			continue
		}
		parent := d.ParentID
		for i := 0; parent != "" && !has[parent] && i < 50; i++ {
			parent = byID[parent].ParentID
		}
		d.ParentID = parent
		out = append(out, d)
	}
	return out
}

// personVisible: darf die angemeldete Person diese Person ansehen? Eine unbekannte und eine
// nicht sichtbare Kennung sind danach nicht zu unterscheiden (B2).
func (h *Handler) personVisible(r *http.Request, id string) bool {
	if h.users == nil || h.db == nil {
		return false
	}
	u, err := h.loadAccount(r.Context(), id)
	if err != nil || u == nil {
		return false
	}
	view, _, _, _ := h.userAccess(r, id, string(u.Role))
	return view
}

