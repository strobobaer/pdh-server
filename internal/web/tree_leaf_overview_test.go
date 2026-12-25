package web

import (
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Baum Teil 1 (0.82.405): Der Klick auf einen Datensatz im Baum öffnet seine Übersicht –
// bearbeitet wird nur über den Stift.

func treeLeavesOf(nodes []treeNode, none *treeNode) map[string]treeLeaf {
	out := map[string]treeLeaf{}
	var walk func(ns []treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			for _, l := range n.Leaves {
				out[l.ID] = l
			}
			walk(n.Children)
		}
	}
	walk(nodes)
	if none != nil {
		walk([]treeNode{*none})
	}
	return out
}

func wantTreeLeaf(t *testing.T, v treeView, id, want string) {
	t.Helper()
	l, ok := treeLeavesOf(v.Nodes, v.NoInfra)[id]
	if !ok {
		t.Fatalf("Blatt %s fehlt: %+v", id, v.Nodes)
	}
	if l.URL != want {
		t.Errorf("Blatt %s: %q, erwartet %q", id, l.URL, want)
	}
	if !l.Direct {
		t.Errorf("Blatt %s klappt in der Liste nur die Zeile auf statt die Seite zu öffnen", id)
	}
}

func TestTreeLeafOpensOverview(t *testing.T) {
	pv := buildPeopleTree([]deptView{{ID: "d1", Name: "A"}},
		[]peopleRow{{ID: "u1", Name: "Aktiv", DeptID: "d1", Active: true}, {ID: "u2", Name: "Alt", DeptID: "d1"}},
		peopleFrame{Kind: "people"}, false, false, true, "/users", "de")
	wantTreeLeaf(t, pv, "u1", "/users/u1")
	wantTreeLeaf(t, pv, "u2", "/users/u2?inactive=1")

	gv := buildGaugeTree(gaugeTreeInput{Rows: []gaugeRec{{ID: "g1", Name: "Schieber", Status: gaugeStAvailable, State: gaugeStAvailable}},
		Query: url.Values{}, Today: time.Now(), Lang: "de"})
	wantTreeLeaf(t, gv, "g1", "/gauges/g1")

	lv := buildLabPlanTree(labTreeInput{Plans: []labPlanRec{{ID: "pl1", Name: "Zug", Active: true}}, Query: url.Values{}, Lang: "de"})
	wantTreeLeaf(t, lv, "pl1", "/lab/plans/pl1")

	sv := buildStockTree(stockTreeInput{Rows: []stockLeafRow{{PartID: "s1", Name: "Lager 6204"}}, Page: "parts", Query: url.Values{"cat": {"Lager"}}, Lang: "de"})
	wantTreeLeaf(t, sv, "s1", "/inventory/s1?cat=Lager&lagerort=ohne")
}

// Das Blatt trägt data-wt-direct; pdh-frame.js lässt dafür den Verweis wirken, statt die
// Zeile der Liste aufzuklappen (pdh-tree.js).
func TestTreeLeafDirectMarkup(t *testing.T) {
	for file, want := range map[string]string{
		"../../web/templates/widgets/work_tree.gohtml": `{{if .Direct}} data-wt-direct{{end}}`,
		"../../web/static/ui/pdh-frame.js":             `[data-wt-direct]`,
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s: %s fehlt", file, want)
		}
	}
}

// Keine Zielseite startet mit offenem Formular; der Stift (?edit=1) öffnet es. Klassischer
// Rahmen unverändert.
func TestTreeTargetsStartReadOnly(t *testing.T) {
	tmpl := loadTestTemplates(t)
	for _, c := range []struct {
		name     string
		newFrame bool
		editing  bool
		form     bool
	}{{"neu", true, false, false}, {"neu mit Stift", true, true, true}, {"klassisch", false, false, true}} {
		b := BaseData{NewFrame: c.newFrame}
		plan := renderPage(t, tmpl, "lab_plan", LabPlanData{BaseData: b, CanEdit: true, Editing: c.editing, P: labPlanRec{ID: "p1", Name: "Zug"}})
		if got := strings.Contains(plan, `action="/lab/plans/p1/edit"`); got != c.form {
			t.Errorf("Prüfplan %s: Formular = %v", c.name, got)
		}
		asset := renderPage(t, tmpl, "it_detail", ITDetailData{BaseData: b, Editing: c.editing, Asset: ITAssetDetailView{ID: "a1", Name: "PC"}})
		if got := strings.Contains(asset, `action="/it/a1/edit-web"`); got != c.form {
			t.Errorf("IT-Asset %s: Formular = %v", c.name, got)
		}
	}
}
