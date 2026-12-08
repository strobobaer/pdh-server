package web

import (
	"strings"
	"testing"
)

func rolesTestRows() []roleRow {
	return []roleRow{
		{ID: "r1", Key: "admin", Label: "Administrator", Level: 100, Users: 2, Builtin: true},
		{ID: "r2", Key: "manager", Label: "Manager", Level: 70, Users: 3, Builtin: true, CanManage: false},
		{ID: "r3", Key: "einkauf", Label: "Einkauf", Level: 30, Users: 1, CanManage: true},
		{ID: "r4", Key: "lager", Label: "Lager", Level: 30, Users: 0, CanManage: true},
		{ID: "r5", Key: "viewer", Label: "Betrachter", Level: 10, Users: 4, Builtin: true, CanManage: true},
	}
}

func TestRolesTreeBuild(t *testing.T) {
	v := buildRolesTree(rolesTestRows(), "r:einkauf", "de")
	if v.Kind != "roles" || v.Total != 5 {
		t.Fatalf("Kind %q, Total %d", v.Kind, v.Total)
	}
	var ids []string
	for _, n := range v.Nodes {
		ids = append(ids, n.ID)
	}
	if strings.Join(ids, ",") != "lvl:100,lvl:70,lvl:30,lvl:10" {
		t.Fatalf("Rangstufen von oben nach unten erwartet, erhielt %v", ids)
	}
	n30 := findPeopleNode(v.Nodes, "lvl:30")
	if n30 == nil || n30.Name != "Rang 30" || len(n30.Leaves) != 2 || n30.Leaves[0].Title != "Einkauf" {
		t.Fatalf("Rang 30: %+v", n30)
	}
	if l := n30.Leaves[0]; l.URL != "/admin/roles?rolle=einkauf" || !l.Active || l.ID != "einkauf" {
		t.Errorf("Blatt: %+v", l)
	}
	if v.Selected != "einkauf" {
		t.Errorf("Auswahl: %q", v.Selected)
	}
	// ohne Auswahl ("r:") ist nichts markiert
	if v = buildRolesTree(rolesTestRows(), "r:", "de"); v.Selected != "" {
		t.Errorf("ohne Auswahl markiert: %q", v.Selected)
	}
}

func rolesTestBase(sel *rolesSel) *BaseData {
	return &BaseData{Lang: "de", NewFrame: true, People: &peopleFrame{Kind: "roles", Page: "roles", Role: sel}}
}

func TestRolesBandRankRules(t *testing.T) {
	// ohne Auswahl: alles Rollenbezogene grau mit Grund, „Neu“ geht
	gs := rolesBandGroups(rolesTestBase(nil))
	if len(gs) == 0 || gs[0].Label != "Rolle" {
		t.Fatalf("Gruppen: %+v", gs)
	}
	if it, _ := peopleItem(gs, "role-new"); it.Why != "" || it.Href == "" {
		t.Errorf("Neu: %+v", it)
	}
	for _, k := range []string{"role-level", "role-dept", "role-delete"} {
		if it, _ := peopleItem(gs, k); it.Why == "" {
			t.Errorf("%s ohne Auswahl nicht grau", k)
		}
	}
	// eingebaute Rolle mit zu niedrigem Rang: alle drei grau, Gründe verschieden
	gs = rolesBandGroups(rolesTestBase(&rolesSel{ID: "r2", Key: "manager", Label: "Manager", Builtin: true}))
	lv, _ := peopleItem(gs, "role-level")
	del, _ := peopleItem(gs, "role-delete")
	if lv.Why == "" || del.Why == "" || lv.Href != "" || del.Action != "" {
		t.Errorf("zu niedriger Rang: %+v / %+v", lv, del)
	}
	// eigene, verwaltbare Rolle
	gs = rolesBandGroups(rolesTestBase(&rolesSel{ID: "r3", Key: "einkauf", Label: "Einkauf", CanManage: true, Users: 1}))
	lv, _ = peopleItem(gs, "role-level")
	dp, _ := peopleItem(gs, "role-dept")
	del, _ = peopleItem(gs, "role-delete")
	if lv.Why != "" || lv.Href != "/admin/roles?rolle=einkauf#role-level-r3" || dp.Href != "/admin/roles?rolle=einkauf#role-dept-r3" {
		t.Errorf("Rang/Abteilung: %+v / %+v", lv, dp)
	}
	if del.Why != "" || del.Action != "rec-post" || del.Arg != "/admin/roles/r3/delete-web" || del.Confirm == "" {
		t.Errorf("Löschen: %+v", del)
	}
	// eingebaute Rolle, aber verwaltbar: Löschen bleibt grau
	gs = rolesBandGroups(rolesTestBase(&rolesSel{ID: "r5", Key: "viewer", Builtin: true, CanManage: true}))
	if del, _ = peopleItem(gs, "role-delete"); del.Why == "" {
		t.Errorf("eingebaute Rolle löschbar: %+v", del)
	}
	// Speichern: die Seite speichert über eigene Knöpfe
	if sv, ok := peopleItem(gs, "role-save"); !ok || sv.Why == "" {
		t.Errorf("Speichern: %+v", sv)
	}
}

func TestRolesPageActsRegistered(t *testing.T) {
	b := rolesTestBase(&rolesSel{ID: "r3", Key: "einkauf", Label: "Einkauf", CanManage: true})
	if pa := pageActionsByPage(b); len(pa.Band) == 0 {
		t.Fatal("kein Band für die Rollenseite")
	}
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	for _, g := range pageActionsByPage(b).Band {
		for _, it := range g.Items {
			if it.Action != "" && !known[it.Action] {
				t.Errorf("%s: Aktion %q fehlt in ribbonActions", it.Key, it.Action)
			}
		}
	}
}

// Rollenseite im neuen Rahmen: keine zweite Überschrift; klassisch unverändert.
func TestRolesNewFrame(t *testing.T) {
	if n := peopleRender(t, "roles", "full", true); strings.Contains(n, "<h1") || !strings.Contains(n, `id="rl-new"`) {
		t.Error("neuer Rahmen: <h1 da oder rl-new fehlt")
	}
	if c := peopleRender(t, "roles", "full", false); !strings.Contains(c, "<h1") || strings.Contains(c, `id="rl-new"`) {
		t.Error("klassisch verändert")
	}
}
