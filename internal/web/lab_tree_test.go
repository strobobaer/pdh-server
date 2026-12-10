package web

import (
	"net/url"
	"strings"
	"testing"
)

func labTestPlaces() labPlaces {
	return labPlaces{
		Infra: []InfraNodeView{
			{ID: "a", Name: "Linie", Path: "Linie", Type: "plant"},
			{ID: "b", ParentID: "a", Name: "Presse", Path: "Linie › Presse", Type: "plant"},
		},
		Path:   map[string]string{"a": "Linie", "b": "Linie › Presse"},
		Hidden: map[string]bool{"z": true},
		Depts:  map[string]string{"d1": "AV"},
	}
}

func TestLabOrderNodes(t *testing.T) {
	p := labTestPlaces()
	for infra, want := range map[string]string{"b": "b", "z": labNodeForeign, "": labNodeNone, "weg": labNodeNone} {
		if got := p.orderNode(infra); got != want {
			t.Errorf("orderNode(%q) = %q, erwartet %q", infra, got, want)
		}
	}
	for _, c := range []struct{ infra, dept, want string }{{"b", "d1", "b"}, {"z", "d1", labNodeForeign}, {"", "d1", labNodeDept + "d1"}, {"", "x", labNodeNone}, {"", "", labNodeNone}} {
		if got := p.planNode(c.infra, c.dept); got != c.want {
			t.Errorf("planNode(%q, %q) = %q, erwartet %q", c.infra, c.dept, got, c.want)
		}
	}
	rows := []labOrderRec{{ID: "1", InfraID: "a"}, {ID: "2", InfraID: "b"}, {ID: "3", InfraID: "z"}, {ID: "4"}}
	if got := p.orderIDsUnder("a", rows, "de"); strings.Join(got, ",") != "1,2" {
		t.Errorf("unter a: %v", got)
	}
	if got := p.orderIDsUnder("unbekannt", rows, "de"); got == nil || len(got) != 0 {
		t.Errorf("unbekannter Knoten muss nichts treffen: %v", got)
	}
}

func TestBuildLabOrderTree(t *testing.T) {
	orders := []labOrderRec{
		{ID: "1", Number: "LA-00001", Title: "Zugversuch", InfraID: "b", Status: "in_test", StatusLabel: "In Prüfung", Pieces: 5},
		{ID: "2", Number: "LA-00002", Title: "Härte", InfraID: "z", Status: "done", Result: "nok", StatusLabel: "Bewertet", ResultLabel: "n.i.O."},
		{ID: "3", Number: "LA-00003", Title: "Maß", Status: "done", Result: "ok", StatusLabel: "Bewertet", ResultLabel: "i.O."},
	}
	v := buildLabOrderTree(labTreeInput{Places: labTestPlaces(), Orders: orders, Filled: map[string]int{"1": 3},
		Tab: "offen", Query: url.Values{"tab": {"offen"}}, SelID: "2", Lang: "de"})
	if v.Total != 1 || v.NoInfra != nil {
		t.Fatalf("nur der offene Auftrag: %d %v", v.Total, v.NoInfra)
	}
	if v.SelHint == "" {
		t.Error("gewählter Auftrag außerhalb der Ansicht: Hinweis fehlt")
	}
	if v.Chips[0].Count != 3 || v.Chips[1].Count != 1 || v.Chips[4].Count != 1 {
		t.Errorf("Zahlen der Ansichten: %+v", v.Chips)
	}
	all := buildLabOrderTree(labTreeInput{Places: labTestPlaces(), Orders: orders, Filled: map[string]int{"1": 3}, Query: url.Values{}, Lang: "de"})
	var names, notes []string
	var walk func(ns []treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			names = append(names, n.Name)
			for _, l := range n.Leaves {
				notes = append(notes, l.Note+" "+l.StatusLabel)
			}
			walk(n.Children)
		}
	}
	walk(all.Nodes)
	if all.NoInfra == nil || all.NoInfra.Count != 1 || all.Total != 3 {
		t.Fatalf("Ohne Anlage fehlt: %+v", all.NoInfra)
	}
	if s := strings.Join(names, "|"); !strings.Contains(s, "Anlage ohne Zugang") || !strings.Contains(s, "Presse") {
		t.Errorf("Knoten: %s", s)
	}
	if s := strings.Join(notes, "|"); !strings.Contains(s, "LA-00001 · 3/5 Stück erfasst In Prüfung") || !strings.Contains(s, "n.i.O.") {
		t.Errorf("Blätter: %s", s)
	}
}

func TestBuildLabPlanTree(t *testing.T) {
	plans := []labPlanRec{{ID: "p1", Name: "Mit Anlage", InfraID: "b", Active: true}, {ID: "p2", Name: "Nur Abteilung", DeptID: "d1"},
		{ID: "p3", Name: "Ganz ohne", Active: true}}
	v := buildLabPlanTree(labTreeInput{Places: labTestPlaces(), Plans: plans, Query: url.Values{}, Lang: "de"})
	var names []string
	for _, n := range v.Nodes {
		names = append(names, n.Name)
	}
	if v.Total != 3 || v.NoInfra == nil || v.NoInfra.Count != 1 || !strings.Contains(strings.Join(names, "|"), "Abteilung AV") {
		t.Errorf("Plan-Baum: %d %v %+v", v.Total, names, v.NoInfra)
	}
}

// Anlegen prüft die Abteilung der gewählten Anlage, nicht die des Plans: die Taste verlangt das Recht
// nur irgendwo (wie LabCreateWeb), Bearbeiten und Löschen weiter am Plan selbst.
func TestLabPlanActsCreate(t *testing.T) {
	no := func(string) bool { return false }
	some := func(k string) bool { return k == permLabTest }
	c := labActCtx{lang: "de", can: no, anywhere: some, label: func(k string) string { return k }}
	if a := buildLabPlanActs(c, &labPlanRec{Active: true}); !a.Create.OK || a.Edit.OK || a.Delete.OK {
		t.Errorf("Recht nur in einer Abteilung: %+v", a)
	}
	if a := buildLabPlanActs(c, &labPlanRec{}); a.Create.OK || !strings.Contains(a.Create.Why, "abgeschaltet") {
		t.Errorf("abgeschalteter Plan: %+v", a.Create)
	}
	c.anywhere = no
	if a := buildLabPlanActs(c, &labPlanRec{Active: true}); a.Create.OK || !strings.Contains(a.Create.Why, permLabTest) {
		t.Errorf("ohne Recht: %+v", a.Create)
	}
}

func TestLabOrderActs(t *testing.T) {
	yes := func(string) bool { return true }
	c := labActCtx{lang: "de", can: yes, anywhere: yes, label: func(k string) string { return k }}
	if a := buildLabOrderActs(c, nil, 0, "u"); a.Open.OK || a.Open.Why == "" {
		t.Error("ohne Auswahl grau mit Grund")
	}
	o := &labOrderRec{Status: "in_test"}
	if a := buildLabOrderActs(c, o, 2, "u"); !a.Values.OK || a.Evaluate.OK || a.Approve.OK || a.Protocol.OK || a.Reopen.OK {
		t.Errorf("in Prüfung mit fehlenden Werten: %+v", a)
	}
	o = &labOrderRec{Status: "review", FourEyes: true, ProposedByID: "u"}
	if a := buildLabOrderActs(c, o, 0, "u"); a.Approve.OK || !strings.Contains(a.Approve.Why, "andere Person") || !a.Reopen.OK || !a.Propose {
		t.Errorf("eigene Freigabe: %+v", a)
	}
	if a := buildLabOrderActs(c, o, 0, "v"); !a.Approve.OK || !a.Reject.OK {
		t.Errorf("fremde Freigabe: %+v", a)
	}
	no := func(string) bool { return false }
	c.can, c.anywhere = no, no
	if a := buildLabOrderActs(c, o, 0, "v"); a.Delete.OK || !strings.Contains(a.Delete.Why, permLabAdmin) {
		t.Errorf("ohne Recht: %+v", a)
	}
}
