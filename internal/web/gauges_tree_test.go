package web

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Messmittel-Baum (0.82.154): Aufbau, Sicht und Menüband ohne Datenbank.

func gaugeTestNodes() []InfraNodeView {
	return []InfraNodeView{
		{ID: "H", Name: "Halle", Path: "Halle", Type: "building", Children: []InfraNodeView{
			{ID: "F", ParentID: "H", Name: "Fremde Linie", Path: "Halle › Fremde Linie", Type: "plant", Children: []InfraNodeView{
				{ID: "P", ParentID: "F", Name: "Presse", Path: "Halle › Fremde Linie › Presse", Type: "plant"},
			}},
			{ID: "L", ParentID: "H", Name: "Neubau", Type: "plant", Locked: true},
		}},
	}
}

func gaugeTestPlaces() gaugePlaces {
	sc := stockScope{Depts: []string{"A"}}
	infra, hidden := visibleGaugeInfra(gaugeTestNodes(), sc, map[string][]string{"F": {"B"}, "P": {"A"}})
	p := gaugePlaces{Infra: infra, InfraHidden: hidden, InfraPath: map[string]string{}, StorageForeign: map[string]bool{"SF": true},
		Storage: []treeFlat{{ID: "S", Name: "Schrank", Path: "Schrank"}}}
	for _, n := range infra {
		p.InfraPath[n.ID] = n.Path
	}
	return p
}

func TestVisibleGaugeInfraHidesForeignNames(t *testing.T) {
	p := gaugeTestPlaces()
	if !p.InfraHidden["F"] || !p.InfraHidden["L"] || p.InfraHidden["P"] {
		t.Fatalf("verborgen: %v", p.InfraHidden)
	}
	if got := p.InfraPath["P"]; got != "Halle › Presse" {
		t.Fatalf("Pfad ohne fremde Anlage: %q", got)
	}
}

func gaugeTestRows() []gaugeRec {
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	past := today.AddDate(0, 0, -1)
	soon := today.AddDate(0, 0, 5)
	mk := func(id, status, infra, storage string, next *time.Time) gaugeRec {
		g := gaugeRec{ID: id, Number: "MM-" + id, Name: "Teil " + id, Status: status, InfraID: infra, StorageID: storage, NextDue: next, LeadDays: 30}
		g.State, _ = gaugeStateOf(status, next, today, 30)
		g.StateLabel = gaugeStateLabels[g.State]
		return g
	}
	return []gaugeRec{
		mk("1", "available", "P", "S", nil),
		mk("2", "available", "", "S", &past),
		mk("3", "external", "P", "", nil),
		mk("4", "issued", "F", "", &soon),
		mk("5", "available", "", "SF", nil),
		mk("6", "available", "", "", nil),
		mk("7", "retired", "P", "", nil),
	}
}

func TestBuildGaugeTreeGroups(t *testing.T) {
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	p := gaugeTestPlaces()
	v := buildGaugeTree(gaugeTreeInput{Places: p, Rows: gaugeTestRows(), Query: url.Values{}, Today: today, Lang: "de"})
	where := map[string]string{}
	var walk func(path string, ns []treeNode)
	walk = func(path string, ns []treeNode) {
		for _, n := range ns {
			for _, l := range n.Leaves {
				where[l.ID] = path + n.Name
			}
			walk(path+n.Name+"/", n.Children)
		}
	}
	walk("", v.Nodes)
	if v.NoInfra != nil {
		for _, l := range v.NoInfra.Leaves {
			where[l.ID] = v.NoInfra.Name
		}
	}
	want := map[string]string{"1": "Halle › Presse", "2": "Schrank", "3": "Extern bei Kalibrierstelle",
		"4": "Ort ohne Zugang", "5": "Ort ohne Zugang", "6": "Ohne Ort"}
	if !reflect.DeepEqual(where, want) {
		t.Fatalf("Zuordnung: %v", where)
	}
	if v.Total != 6 {
		t.Errorf("Total %d (ausgemusterte zählen nicht)", v.Total)
	}
	var all strings.Builder
	var names func(ns []treeNode)
	names = func(ns []treeNode) {
		for _, n := range ns {
			all.WriteString(n.Name + "|" + n.Path + "|")
			names(n.Children)
		}
	}
	names(v.Nodes)
	if strings.Contains(all.String(), "Fremde") || strings.Contains(all.String(), "Neubau") {
		t.Fatalf("fremder Name im Baum: %s", all.String())
	}
	if got := p.idsUnder("H", gaugeTestRows(), "de"); !reflect.DeepEqual(got, []string{"1", "7"}) {
		t.Errorf("unter Halle: %v", got)
	}
	if got := p.idsUnder(gaugeNodeForeign, gaugeTestRows(), "de"); !reflect.DeepEqual(got, []string{"4", "5"}) {
		t.Errorf("ohne Zugang: %v", got)
	}
	if got := p.idsUnder("gibtsnicht", gaugeTestRows(), "de"); got == nil || len(got) != 0 {
		t.Errorf("unbekannter Knoten: %#v", got)
	}
}

func TestGaugeActsAndRibbon(t *testing.T) {
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	rows := gaugeTestRows()
	yes := func(string) bool { return true }
	label := func(s string) string { return s }
	blocked := buildGaugeActs("de", &rows[1], yes, yes, label, nil, today)
	if blocked.Issue.OK || blocked.Return.OK || !blocked.Calibrate.OK || !blocked.Send.OK {
		t.Fatalf("gesperrt: %+v", blocked)
	}
	view := func(p string) bool { return p == permGaugesView }
	ro := buildGaugeActs("de", &rows[0], view, view, label, nil, today)
	if ro.Edit.OK || ro.Issue.OK || ro.Edit.Why == "" {
		t.Fatalf("nur ansehen: %+v", ro)
	}
	b := &BaseData{Lang: "de", Page: "gauges", NewFrame: true, reqQuery: url.Values{},
		Gauge: &gaugeFrame{Page: "list", ID: "x", Acts: ro, CanNew: workAct{Why: "kein Recht"}}}
	pa := pageActions(b)
	items := map[string]ribbonItem{}
	for _, g := range pa.Band {
		for _, it := range g.Items {
			items[it.Key] = it
		}
	}
	for _, k := range []string{"gauge-open", "gauge-edit", "gauge-issue", "gauge-return", "gauge-calibrate", "gauge-send"} {
		if _, ok := items[k]; !ok {
			t.Errorf("Taste %s fehlt", k)
		}
	}
	if items["gauge-issue"].Why == "" || items["gauge-issue"].Href != "" {
		t.Errorf("Ausgeben ohne Recht: %+v", items["gauge-issue"])
	}
	if items["gauge-open"].Href != "/gauges/x" {
		t.Errorf("Öffnen: %q", items["gauge-open"].Href)
	}
	if pa.Std == nil || pa.Std.Item[stdNew].Why != "kein Recht" {
		t.Errorf("Neu ohne Recht grau")
	}
	if len(pa.Start) != 0 { // Start tauscht die Kurzansicht nicht: nichts Zeilenabhängiges
		t.Errorf("Liste: Start %+v", pa.Start)
	}
	b.Gauge.Page = "detail"
	if st := pageActions(b).Start; len(st) != 1 || st[0].Key != "gauge-issue" {
		t.Errorf("Detail: Start %+v", st)
	}
	b.Gauge.Page = "list"
	if n := len(gaugeBriefGroups(b)); n != 2 {
		t.Errorf("Gruppen der Kurzansicht: %d", n)
	}
}
