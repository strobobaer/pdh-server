package web

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Rollenbaum der Seite „Rollen & Rechte“ im neuen Rahmen (Baum und Detail – Paket 3b,
// Aufgabe 19): links die Rangstufen von oben nach unten, darunter die Rollen als Blätter;
// die Mitte zeigt die Rechte der gewählten Rolle (eine Spalte der Matrix), das Menüband
// die Rangregeln (Rang ändern, Abteilung, Löschen – grau mit Grund, wenn der Rang nicht reicht).

// roleRow: eine Rolle für den Baum und das Band.
type roleRow struct {
	ID, Key, Label string
	Level, Users   int
	Builtin        bool
	CanManage      bool // Outranks: Rang der Person liegt über der Rolle
}

// rolesSel: die gewählte Rolle (peopleFrame.Role).
type rolesSel struct {
	ID, Key, Label string
	Users          int
	Builtin        bool
	CanManage      bool
}

func rolesLevelID(level int) string { return "lvl:" + strconv.Itoa(level) }

// buildRolesTree: Rangstufen (absteigend) mit ihren Rollen; sel = "r:<key>" ("r:" = keine).
func buildRolesTree(roles []roleRow, sel, lang string) treeView {
	selKey := strings.TrimPrefix(sel, "r:")
	in := treeAssembleInput{Leaves: map[string][]treeLeaf{}, KeepEmpty: true, SelLeaf: selKey}
	levels := map[int]bool{}
	for _, ro := range roles {
		levels[ro.Level] = true
	}
	var ls []int
	for l := range levels {
		ls = append(ls, l)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(ls)))
	for _, l := range ls {
		name := fmt.Sprintf(tr(lang, "Rang %d"), l)
		in.Nodes = append(in.Nodes, treeFlat{ID: rolesLevelID(l), Name: name, Path: name, Icon: "ti-stairs"})
	}
	sorted := append([]roleRow(nil), roles...)
	sort.SliceStable(sorted, func(i, j int) bool { return strings.ToLower(sorted[i].Label) < strings.ToLower(sorted[j].Label) })
	for _, ro := range sorted {
		leaf := treeLeaf{ID: ro.Key, Title: ro.Label, URL: "/admin/roles?rolle=" + url.QueryEscape(ro.Key), Icon: "ti-shield-lock",
			Note: fmt.Sprintf(tr(lang, "%d Benutzer"), ro.Users)}
		in.Leaves[rolesLevelID(ro.Level)] = append(in.Leaves[rolesLevelID(ro.Level)], leaf)
	}
	label := tr(lang, "Rollen")
	v := treeView{Kind: "roles", Base: "/admin/roles", Plural: label, ListURL: "/admin/roles",
		TreeLabel: label, RootLabel: tr(lang, "Alle Rollen"), RootIcon: "ti-shield-lock", FilterLocal: true}
	v.Nodes, v.NoInfra, v.Total = assembleTree(in)
	v.Selected = selKey
	for _, ro := range roles {
		if ro.Key == selKey {
			v.Selected = selKey
			v.Summary = countLine(lang, len(roles), "Rolle", "%d Rollen")
			return v
		}
	}
	v.Selected = ""
	v.Summary = countLine(lang, len(roles), "Rolle", "%d Rollen")
	return v
}

// rolesRows: alle Rollen mit Benutzerzahl und Rangregel (Outranks) der angemeldeten Person.
func (h *Handler) rolesRows(r *http.Request) []roleRow {
	if h.db == nil || h.rbac == nil {
		return nil
	}
	ctx := r.Context()
	roles, err := h.rbac.ListRoles(ctx)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("rollenbaum: rollen")
		return nil
	}
	count := map[string]int{}
	if rows, err := h.db.Query(ctx, `SELECT role, COUNT(*) FROM users WHERE active GROUP BY role`); err == nil {
		for rows.Next() {
			var k string
			var n int
			if rows.Scan(&k, &n) == nil {
				count[k] = n
			}
		}
		rows.Close()
	}
	actor := string(getUser(r).Role)
	out := make([]roleRow, 0, len(roles))
	for _, ro := range roles {
		out = append(out, roleRow{ID: ro.ID, Key: ro.Key, Label: ro.Label, Level: ro.Level, Users: count[ro.Key],
			Builtin: ro.IsBuiltin, CanManage: h.rbac.Outranks(actor, ro.Key)})
	}
	return out
}

// attachRolesTree: Rollenbaum für die Seite (BaseData.People mit Art "roles"). Nur mit dem
// Recht „Rollen verwalten“ – wie die Seite selbst; die Auswahl kommt aus ?rolle=.
func (h *Handler) attachRolesTree(r *http.Request, b *BaseData, sel string) {
	if !h.canManageRoles(r) {
		return
	}
	rows := h.rolesRows(r)
	if len(rows) == 0 {
		return
	}
	v := buildRolesTree(rows, sel, b.Lang)
	v.View = "tree"
	if r.URL.Query().Get("rolle") != "" {
		v.View = "detail"
	}
	f := &peopleFrame{Kind: "roles", Page: "roles", Sel: sel, Tree: &v}
	for _, ro := range rows {
		if ro.Key == v.Selected {
			f.Role = &rolesSel{ID: ro.ID, Key: ro.Key, Label: ro.Label, Users: ro.Users, Builtin: ro.Builtin, CanManage: ro.CanManage}
		}
	}
	if f.Role == nil && sel != "r:" { // unbekannte Rolle in der Adresse: nichts gewählt
		f.Sel = "r:"
	}
	// ohne Rang an der gewählten Rolle gibt es nichts zu bearbeiten
	f.Editing = r.URL.Query().Get("edit") == "1" && (f.Role == nil || f.Role.CanManage)
	b.People = f
}

func rolesGate(lang string, it ribbonItem, why string) ribbonItem {
	it.Href, it.Action, it.Arg, it.Post, it.Confirm = "", "", "", "", ""
	it.Why = why
	return it
}

// rolesURL: Seite der gewählten Rolle (ohne Auswahl: alle), edit = im Bearbeiten.
func rolesURL(sel *rolesSel, edit bool) string {
	q := url.Values{}
	if sel != nil {
		q.Set("rolle", sel.Key)
	}
	if edit {
		q.Set("edit", "1")
	}
	if len(q) == 0 {
		return "/admin/roles"
	}
	return "/admin/roles?" + q.Encode()
}

// rolesBandGroups: die Gruppe „Rolle“ – Bearbeiten (Stift), Neu, Rang ändern, Abteilung, Löschen. In der
// Übersicht sind die ändernden Tasten grau; die Rangregeln sind die der Schreibwege (Outranks, eingebaut =
// nicht löschbar). Gespeichert wird mit „Speichern“ der Gruppe „Bearbeiten“ (rolesPageActs).
func rolesBandGroups(b *BaseData) []ribbonGroup {
	f := b.People
	l := func(s string) string { return tr(b.Lang, s) }
	sel := f.Role
	var items []ribbonItem
	if !f.Editing && (sel == nil || sel.CanManage) { // ohne Recht kein Stift
		items = append(items, ribbonItem{Key: "role-edit", Label: l("Bearbeiten"), Icon: "ti-edit", Primary: true, Href: rolesURL(sel, true)})
	}
	nu := ribbonItem{Key: "role-new", Label: l("Rolle anlegen"), Icon: "ti-plus", Href: "/admin/roles?edit=1#rl-new"}
	lvl := ribbonItem{Key: "role-level", Label: l("Rang ändern"), Icon: "ti-arrows-sort"}
	dep := ribbonItem{Key: "role-dept", Label: l("Abteilung"), Icon: "ti-building"}
	del := ribbonItem{Key: "role-delete", Label: l("Löschen"), Icon: "ti-trash"}
	gateAll := func(why string) {
		lvl, dep, del = rolesGate(b.Lang, lvl, why), rolesGate(b.Lang, dep, why), rolesGate(b.Lang, del, why)
	}
	switch {
	case sel == nil:
		gateAll(l("Erst eine Rolle wählen."))
	case !sel.CanManage:
		gateAll(l("Dafür ist ein höherer Rang nötig."))
	case !f.Editing:
		gateAll(l("Erst „Bearbeiten“ (Stift) wählen."))
	default:
		page := rolesURL(sel, true)
		lvl.Href = page + "#role-level-" + sel.ID
		dep.Href = page + "#role-dept-" + sel.ID
		if sel.Builtin {
			del = rolesGate(b.Lang, del, l("Eingebaute Rollen lassen sich nicht löschen."))
		} else {
			del.Action, del.Arg = "rec-post", "/admin/roles/"+url.PathEscape(sel.ID)+"/delete-web"
			del.Confirm = fmt.Sprintf(l("Rolle „%s“ wirklich löschen?"), sel.Label)
			if sel.Users > 0 {
				del.Confirm += " " + fmt.Sprintf(l("%d Benutzer haben sie noch."), sel.Users)
			}
		}
	}
	return []ribbonGroup{{Label: l("Rolle"), Items: append(items, nu, lvl, dep, del)}}
}

func rolesPageActs(b *BaseData) pageActs {
	std := defaultStd(b, tplDetail)
	std.Item[stdNew] = stdItem{Absent: true} // „Rolle anlegen“ steht in der Gruppe „Rolle“
	if b.People.Editing {
		std.Item[stdCancel] = stdItem{Href: rolesURL(b.People.Role, false)}
	}
	return pageActs{Std: std, Band: rolesBandGroups(b)}
}
