package web

import (
	"net/url"
	"strings"
	"testing"
)

func planTestInput() planTreeInput {
	return planTreeInput{
		Depts: []deptView{{ID: "da", Name: "Presswerk"}, {ID: "da1", ParentID: "da", Name: "Linie 1"}, {ID: "db", Name: "Lager"}},
		Teams: []planTeam{{ID: "t1", Name: "Schlosser"}, {ID: "t2", Name: "Leer"}},
		People: []planPerson{
			{ID: "u1", Name: "Anna", DeptID: "da", TeamIDs: []string{"t1"}, InScope: true, Active: true},
			{ID: "u2", Name: "Bert", DeptID: "da1", InScope: true, Active: true},
			{ID: "u3", Name: "Cora", InScope: true, Active: true},
			// außerhalb der Sicht: Abteilung und Team dürfen nicht erscheinen
			{ID: "u4", Name: "Dirk", DeptID: "db", TeamIDs: []string{"t1"}, Active: true},
		},
		Leaves: map[string][]treeLeaf{
			"u1": {{ID: "e1", Title: "Buchung 1"}, {ID: "e2", Title: "Buchung 2"}},
			"u2": {{ID: "e3", Title: "Buchung 3"}},
			"u4": {{ID: "e4", Title: "Buchung 4"}},
		},
		URL: func(kind, id string) string {
			return "/time?" + url.Values{kind: {id}}.Encode()
		},
		Lang: "de",
	}
}

// planNodes: Name → Knoten, mit Pfad „Eltern/Kind“.
func planNodes(ns []treeNode, prefix string, out map[string]treeNode) {
	for _, n := range ns {
		out[prefix+n.Name] = n
		planNodes(n.Children, prefix+n.Name+"/", out)
	}
}

func TestBuildPlanTree(t *testing.T) {
	v := buildPlanTree(planTestInput())
	got := map[string]treeNode{}
	planNodes(v.Nodes, "", got)

	for path, count := range map[string]int{
		"Presswerk": 3, "Presswerk/Anna": 2, "Presswerk/Linie 1": 1, "Presswerk/Linie 1/Bert": 1,
		"Ohne Abteilung": 0, "Ohne Abteilung/Cora": 0, "Weitere Personen": 1, "Weitere Personen/Dirk": 1,
		"Teams": 2, "Teams/Schlosser": 2, "Teams/Schlosser/Anna": 2,
	} {
		n, ok := got[path]
		if !ok {
			t.Errorf("Knoten %q fehlt: %v", path, planKeys(got))
			continue
		}
		if n.Count != count {
			t.Errorf("%q: Anzahl %d, erwartet %d", path, n.Count, count)
		}
	}
	for _, path := range []string{"Lager", "Teams/Leer", "Teams/Schlosser/Dirk"} {
		if _, ok := got[path]; ok {
			t.Errorf("Knoten %q darf nicht erscheinen", path)
		}
	}
	if v.Total != 4 {
		t.Errorf("Gesamtzahl %d – eine Buchung in zwei Zweigen zählt einmal", v.Total)
	}
	if !v.Multi || !v.FilterNodes {
		t.Error("Mehrfachblätter und Filter nach Namen erwartet")
	}
	if u := got["Presswerk"].URL; u != "/time?personenabteilung=da" {
		t.Errorf("Abteilung führt zu %q", u)
	}
	if u := got["Presswerk/Anna"].URL; u != "/time?person=u1" {
		t.Errorf("Person führt zu %q", u)
	}
	if u := got["Teams/Schlosser"].URL; u != "/time?team=t1" {
		t.Errorf("Team führt zu %q", u)
	}
	if u := got["Weitere Personen"].URL; u != "" {
		t.Errorf("„Weitere Personen“ ist kein Filter: %q", u)
	}
}

func planKeys(m map[string]treeNode) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return strings.Join(out, ", ")
}

func TestBuildPlanTreeSelectionAndCounts(t *testing.T) {
	in := planTestInput()
	in.SelPerson = "u1"
	v := buildPlanTree(in)
	got := map[string]treeNode{}
	planNodes(v.Nodes, "", got)
	if !got["Presswerk/Anna"].Active || got["Presswerk/Linie 1/Bert"].Active {
		t.Error("gewählte Person ist nicht markiert")
	}
	if v.Infra == "" {
		t.Error("mit Auswahl darf die Wurzel nicht gewählt sein")
	}
	in = planTestInput()
	in.SelDept, in.NoCounts = "da1", true
	v = buildPlanTree(in)
	got = map[string]treeNode{}
	planNodes(v.Nodes, "", got)
	if !got["Presswerk/Linie 1"].Active {
		t.Error("gewählte Abteilung ist nicht markiert")
	}
	if !got["Presswerk"].NoCount || !v.NoCounts {
		t.Error("ohne verlässliche Zahlen dürfen keine gezeigt werden")
	}
}

func TestPlanTreeViewMode(t *testing.T) {
	for _, c := range []struct {
		q      string
		people int
		want   string
	}{
		{"", 3, "tree"}, {"", 1, "list"}, {"baum=1", 1, "tree"}, {"baum=1&person=x", 3, "tree"},
		{"person=x", 3, "list"}, {"range=week", 3, "list"}, {"bereich=planung", 3, "tree"},
	} {
		q, _ := url.ParseQuery(c.q)
		if got := planTreeView(q, c.people); got != c.want {
			t.Errorf("%q (%d): %s, erwartet %s", c.q, c.people, got, c.want)
		}
	}
}
