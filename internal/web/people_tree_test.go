package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestPeopleLeafMatch(t *testing.T) {
	cases := []struct {
		path, query string
		kind, sel   string
		ok          bool
	}{
		{"/users", "", "people", "", true},
		{"/users/abc", "", "people", "u:abc", true},
		{"/users/abc/master", "", "people", "u:abc", true},
		{"/users/me", "", "", "", false},
		{"/admin/org-units", "", "people", "org", true},
		{"/admin/orgchart", "", "people", "chart", true},
		{"/admin/roles", "", "roles", "r:", true},
		{"/admin/roles", "rolle=manager", "roles", "r:manager", true},
		{"/tickets", "", "", "", false},
	}
	for _, c := range cases {
		q, _ := url.ParseQuery(c.query)
		kind, sel, ok := peoplePageFor(c.path, q)
		if kind != c.kind || sel != c.sel || ok != c.ok {
			t.Errorf("%s?%s: kind=%q sel=%q ok=%v, erwartet %q %q %v", c.path, c.query, kind, sel, ok, c.kind, c.sel, c.ok)
		}
		if s, k := peopleLeafFor(c.path, q); s != c.sel || k != c.ok {
			t.Errorf("peopleLeafFor %s: %q %v", c.path, s, k)
		}
	}
}

func peopleTestDepts() []deptView {
	return sortDeptTree([]deptView{
		{ID: "d1", Name: "Instandhaltung"},
		{ID: "d2", Name: "Elektro", ParentID: "d1"},
		{ID: "d3", Name: "Einkauf"},
	})
}

func peopleTestRows() []peopleRow {
	return []peopleRow{
		{ID: "u1", Name: "Eva Muster", DeptID: "d1", Role: "Manager", Active: true},
		{ID: "u2", Name: "Max Chef", DeptID: "d2", Role: "Mitarbeiter", Active: true},
		{ID: "u3", Name: "Ina Frei", DeptID: "", Role: "Mitarbeiter", Active: true},
	}
}

func findPeopleNode(ns []treeNode, id string) *treeNode {
	for i := range ns {
		if ns[i].ID == id {
			return &ns[i]
		}
		if n := findPeopleNode(ns[i].Children, id); n != nil {
			return n
		}
	}
	return nil
}

func TestPeopleTreeBuild(t *testing.T) {
	v := buildPeopleTree(peopleTestDepts(), peopleTestRows(), peopleFrame{Sel: "u:u2"}, true, true, true, "/users", "de")
	if v.Kind != "people" || v.Total != 3 {
		t.Fatalf("Kind %q, Total %d", v.Kind, v.Total)
	}
	str := findPeopleNode(v.Nodes, peopleNodeStr)
	if str == nil || len(str.Leaves) != 3 || str.Leaves[0].URL != "/uebersicht/benutzer" || str.Leaves[1].URL != "/admin/org-units" || str.Leaves[2].URL != "/admin/orgchart" {
		t.Fatalf("feste Blätter: %+v", str)
	}
	if v.Nodes[0].ID != peopleNodeStr || !v.Nodes[0].NoCount {
		t.Errorf("Struktur steht nicht oben oder zählt Personen: %+v", v.Nodes[0])
	}
	d1, d2, d3 := findPeopleNode(v.Nodes, "d1"), findPeopleNode(v.Nodes, "d2"), findPeopleNode(v.Nodes, "d3")
	if d1 == nil || d2 == nil || d3 == nil {
		t.Fatalf("Abteilungen fehlen: %v %v %v", d1, d2, d3)
	}
	if len(d1.Children) != 1 || d1.Children[0].ID != "d2" || d1.Count != 2 || d2.Count != 1 {
		t.Errorf("Unterabteilung oder Zahlen: d1=%+v", d1)
	}
	if len(d1.Leaves) != 1 || d1.Leaves[0].ID != "u1" || d1.Leaves[0].URL != "/users/u1" || d1.URL != "/users?abteilung=d1" {
		t.Errorf("Person oder Adressen: %+v / %q", d1.Leaves, d1.URL)
	}
	if len(d2.Leaves) != 1 || !d2.Leaves[0].Active || v.Selected != "u2" {
		t.Errorf("gewählte Person nicht markiert: %+v", d2.Leaves)
	}
	if d3.Count != 0 { // Abteilung ohne Person: mit Recht „Benutzer verwalten“ sichtbar (G5)
		t.Errorf("Einkauf zählt %d", d3.Count)
	}
	if v.NoInfra == nil || len(v.NoInfra.Leaves) != 1 || v.NoInfra.Leaves[0].ID != "u3" || v.NoInfra.URL != "/users?abteilung=none" {
		t.Errorf("Ohne Abteilung: %+v", v.NoInfra)
	}

	// ohne canOrg / canChart keine festen Blätter
	v = buildPeopleTree(peopleTestDepts(), peopleTestRows(), peopleFrame{}, false, false, true, "/users", "de")
	if findPeopleNode(v.Nodes, peopleNodeStr) != nil {
		t.Error("Struktur ohne Recht sichtbar")
	}
	v = buildPeopleTree(peopleTestDepts(), peopleTestRows(), peopleFrame{}, false, true, true, "/users", "de")
	if s := findPeopleNode(v.Nodes, peopleNodeStr); s == nil || len(s.Leaves) != 1 || s.Leaves[0].ID != peopleLeafChart {
		t.Errorf("nur Organigramm erwartet: %+v", s)
	}
	// auf dem Organigramm bleiben die Knoten dort
	v = buildPeopleTree(peopleTestDepts(), peopleTestRows(), peopleFrame{Sel: "chart", Dept: "d1"}, true, true, true, "/admin/orgchart", "de")
	if n := findPeopleNode(v.Nodes, "d1"); n == nil || n.URL != "/admin/orgchart?abteilung=d1" || !n.Active {
		t.Errorf("Knoten auf dem Organigramm: %+v", n)
	}
	if st := findPeopleNode(v.Nodes, peopleNodeStr); st == nil || !st.Leaves[2].Active || v.Infra != "d1" {
		t.Errorf("Blatt Organigramm nicht aktiv: %+v / Infra %q", st, v.Infra)
	}
}

func TestPeopleTreeSight(t *testing.T) {
	// nur zwei Unterstellte sichtbar (Eva in d1, Max in d2): Einkauf und „Ohne Abteilung“ fehlen
	rows := peopleTestRows()[:2]
	v := buildPeopleTree(peopleTestDepts(), rows, peopleFrame{}, false, false, false, "/users", "de")
	if findPeopleNode(v.Nodes, "d3") != nil {
		t.Error("leere Abteilung ohne Recht sichtbar (G5)")
	}
	if v.NoInfra != nil {
		t.Error("„Ohne Abteilung“ ohne sichtbare Person")
	}
	if findPeopleNode(v.Nodes, "d1") == nil || findPeopleNode(v.Nodes, "d2") == nil {
		t.Error("Abteilungen der sichtbaren Personen fehlen")
	}
	// nur die Person in der Unterabteilung: die Oberabteilung bleibt als Pfad
	v = buildPeopleTree(peopleTestDepts(), rows[1:], peopleFrame{}, false, false, false, "/users", "de")
	d1 := findPeopleNode(v.Nodes, "d1")
	if d1 == nil || len(d1.Leaves) != 0 || len(d1.Children) != 1 {
		t.Errorf("Pfad zur Unterabteilung: %+v", d1)
	}
	if strings.Contains(v.Summary, "3") {
		t.Errorf("Summe verrät unsichtbare Personen: %q", v.Summary)
	}
}

func TestDeptSubtree(t *testing.T) {
	ds := peopleTestDepts()
	got := deptSubtree(ds, "d1")
	if !got["d1"] || !got["d2"] || got["d3"] || len(got) != 2 {
		t.Errorf("Teilbaum d1: %v", got)
	}
	if len(deptSubtree(ds, "d2")) != 1 {
		t.Error("Blatt-Abteilung hat nur sich selbst")
	}
	if len(deptSubtree(ds, "unbekannt")) != 0 || len(deptSubtree(ds, "")) != 0 {
		t.Error("unbekannte Kennung liefert Abteilungen")
	}
}

func TestPeopleTreeViewMobile(t *testing.T) {
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }
	for _, c := range []struct{ path, q, want string }{
		{"/users", "", "tree"},
		{"/users", "abteilung=d1", "list"},
		{"/users", "open=u1", "list"},
		{"/users", "baum=1&abteilung=d1", "tree"},
		{"/users/abc", "", "detail"},
		{"/users/abc", "baum=1", "tree"},
		{"/admin/orgchart", "", "detail"},
	} {
		if got := peopleTreeView(c.path, q(c.q)); got != c.want {
			t.Errorf("%s?%s: %q, erwartet %q", c.path, c.q, got, c.want)
		}
	}
}
