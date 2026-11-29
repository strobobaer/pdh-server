package web

import "testing"

// Der Baum der Tests:
//
//	Halle A (h1)
//	  Linie 1 (l1)
//	    Presse (p1)
//	    Stanze (p2)
//	  Linie 2 (l2)
//	    Ofen (p3)
//	Halle B (h2)
//	  Säge (p4)
func testInfraTree() []InfraNodeView {
	return []InfraNodeView{
		{ID: "h1", Name: "Halle A", Type: "building", Children: []InfraNodeView{
			{ID: "l1", ParentID: "h1", Name: "Linie 1", Type: "line", Children: []InfraNodeView{
				{ID: "p1", ParentID: "l1", Name: "Presse", Type: "plant"},
				{ID: "p2", ParentID: "l1", Name: "Stanze", Type: "plant"},
			}},
			{ID: "l2", ParentID: "h1", Name: "Linie 2", Type: "line", Children: []InfraNodeView{
				{ID: "p3", ParentID: "l2", Name: "Ofen", Type: "plant"},
			}},
		}},
		{ID: "h2", Name: "Halle B", Type: "building", Children: []InfraNodeView{
			{ID: "p4", ParentID: "h2", Name: "Säge", Type: "plant"},
		}},
	}
}

func TestInfraSubtreeIDs(t *testing.T) {
	tree := testInfraTree()
	cases := []struct {
		root string
		want []string
	}{
		{"", nil},
		{"l1", []string{"l1", "p1", "p2"}},
		{"h1", []string{"h1", "l1", "l2", "p1", "p2", "p3"}},
		{"p1", []string{"p1"}},
		{"gibtsnicht", []string{"gibtsnicht"}},
	}
	for _, c := range cases {
		got := infraSubtreeIDs(tree, c.root)
		if c.want == nil {
			if got != nil {
				t.Fatalf("leere Auswahl: erwartet nil, bekam %v", got)
			}
			continue
		}
		if len(got) != len(c.want) {
			t.Fatalf("%q: erwartet %v, bekam %v", c.root, c.want, got)
		}
		for _, id := range c.want {
			if !got[id] {
				t.Fatalf("%q: %q fehlt in %v", c.root, id, got)
			}
		}
	}
}

// Flache Liste (nur ParentID, keine Children) muss dasselbe ergeben – so kommen
// die Knoten aus flattenNodes und aus Auswahllisten.
func TestInfraSubtreeIDsFlatInput(t *testing.T) {
	flat := []InfraNodeView{
		{ID: "h1", Name: "Halle A"},
		{ID: "l1", ParentID: "h1", Name: "Linie 1"},
		{ID: "p1", ParentID: "l1", Name: "Presse"},
		{ID: "h2", Name: "Halle B"},
	}
	got := infraSubtreeIDs(flat, "h1")
	if len(got) != 3 || !got["p1"] {
		t.Fatalf("flache Liste: erwartet h1, l1, p1 – bekam %v", got)
	}
	if got := infraSubtreeIDs(flat, "h2"); len(got) != 1 {
		t.Fatalf("Halle B: erwartet nur sie selbst – bekam %v", got)
	}
}

// Ein Zyklus in den Daten darf die Suche nicht aufhalten.
func TestInfraSubtreeIDsCycle(t *testing.T) {
	cyc := []InfraNodeView{
		{ID: "a", ParentID: "b", Name: "A"},
		{ID: "b", ParentID: "a", Name: "B"},
	}
	got := infraSubtreeIDs(cyc, "a")
	if !got["a"] || !got["b"] || len(got) != 2 {
		t.Fatalf("Zyklus: erwartet a und b, bekam %v", got)
	}
}

func TestInfraFlatPathAndOrder(t *testing.T) {
	flat := infraFlat(testInfraTree())
	wantOrder := []string{"h1", "l1", "p1", "p2", "l2", "p3", "h2", "p4"}
	if len(flat) != len(wantOrder) {
		t.Fatalf("erwartet %d Knoten, bekam %d", len(wantOrder), len(flat))
	}
	for i, id := range wantOrder {
		if flat[i].ID != id {
			t.Fatalf("Reihenfolge an %d: erwartet %q, bekam %q", i, id, flat[i].ID)
		}
	}
	if got := flat[2].Path; got != "Halle A › Linie 1 › Presse" {
		t.Fatalf("Pfad: %q", got)
	}
	if got := flat[0].Path; got != "Halle A" {
		t.Fatalf("Pfad der Wurzel: %q", got)
	}
}

func TestInfraCounts(t *testing.T) {
	counts := infraCounts([]workCard{
		{ID: "1", InfraID: "p1"}, {ID: "2", InfraID: "p1"}, {ID: "3", InfraID: "p4"}, {ID: "4"},
	})
	if counts["p1"] != 2 || counts["p4"] != 1 || counts[""] != 0 {
		t.Fatalf("Zählung: %v", counts)
	}
}

func TestInfraTreeRowsKeepsOnlyUsedAssets(t *testing.T) {
	counts := map[string]int{"p1": 2, "p3": 1}
	rows := infraTreeRows(testInfraTree(), counts, "")
	want := []struct {
		id    string
		depth int
		sum   int
	}{
		{"h1", 0, 3}, {"l1", 1, 2}, {"p1", 2, 2}, {"l2", 1, 1}, {"p3", 2, 1},
	}
	if len(rows) != len(want) {
		t.Fatalf("erwartet %d Zeilen (Halle B und Stanze ohne Vorgänge fallen weg), bekam %d: %+v", len(want), len(rows), rows)
	}
	for i, w := range want {
		if rows[i].ID != w.id || rows[i].Depth != w.depth || rows[i].Subtree != w.sum {
			t.Fatalf("Zeile %d: erwartet %+v, bekam %+v", i, w, rows[i])
		}
	}
	if got := rows[2].Pad(); got != 8+2*14 {
		t.Fatalf("Einrückung: %d", got)
	}
	if rows[0].Count != 0 || rows[2].Count != 2 {
		t.Fatalf("Anzahl je Anlage: %+v", rows)
	}
}

// Die gewählte Anlage bleibt sichtbar, auch wenn dort kein Vorgang hängt.
func TestInfraTreeRowsKeepsSelected(t *testing.T) {
	rows := infraTreeRows(testInfraTree(), map[string]int{"p1": 1}, "h2")
	var found bool
	for _, r := range rows {
		if r.ID == "h2" {
			found = true
			if !r.Active {
				t.Fatalf("h2 muss als gewählt gelten: %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("gewählte Anlage h2 fehlt: %+v", rows)
	}
}

func TestInfraTreeRowsEmpty(t *testing.T) {
	if rows := infraTreeRows(nil, nil, ""); rows != nil {
		t.Fatalf("leerer Baum: erwartet nil, bekam %+v", rows)
	}
}

// passes mit Unteranlagen: eine Halle zeigt die Vorgänge ihrer Maschinen,
// eine andere Halle nicht (Entwurf 5.3).
func TestWorkAreaPassesInfraSubtree(t *testing.T) {
	a := workArea{Infra: "h1", InfraSet: infraSubtreeIDs(testInfraTree(), "h1")}
	if !a.passes(workCard{InfraID: "p1"}) {
		t.Fatal("Presse in Halle A muss bei Auswahl Halle A erscheinen")
	}
	if !a.passes(workCard{InfraID: "h1"}) {
		t.Fatal("Vorgang an der Halle selbst muss erscheinen")
	}
	if a.passes(workCard{InfraID: "p4"}) {
		t.Fatal("Säge in Halle B darf bei Auswahl Halle A nicht erscheinen")
	}
	if a.passes(workCard{}) {
		t.Fatal("Vorgang ohne Anlage darf bei Auswahl einer Anlage nicht erscheinen")
	}
	all := workArea{}
	if !all.passes(workCard{InfraID: "p4"}) || !all.passes(workCard{}) {
		t.Fatal("ohne Auswahl bleibt alles sichtbar")
	}
}
