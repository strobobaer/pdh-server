package web

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// Messstellen und Schnellübersicht: Anlagenbaum und Menüband ohne Datenbank (Paket 1b).

// plantTestInfra: Halle › Fremde Linie (Abteilung B) › Presse (A); daneben gesperrter Neubau.
// Die Abteilung A sieht: Halle, Presse (unter Halle), nicht die Fremde Linie, nicht den Neubau.
func plantTestInfra() ([]InfraNodeView, map[string]bool) {
	return visibleGaugeInfra(gaugeTestNodes(), stockScope{Depts: []string{"A"}}, map[string][]string{"F": {"B"}, "P": {"A"}})
}

func meterTestRow(id, infra, last string) MeterRow {
	r := MeterRow{LastText: last}
	r.ID, r.Key, r.Name, r.InfraID, r.Active = id, "K-"+id, "Zähler "+id, infra, true
	return r
}

func treeLeafPlaces(v treeView) map[string]string {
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
	return where
}

func treeAllText(v treeView) string {
	var b strings.Builder
	var walk func(ns []treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			b.WriteString(n.Name + "|" + n.Path + "|" + n.URL + "|")
			for _, l := range n.Leaves {
				b.WriteString(l.Title + "|" + l.Note + "|" + l.URL + "|")
			}
			walk(n.Children)
		}
	}
	walk(v.Nodes)
	if v.NoInfra != nil {
		walk([]treeNode{*v.NoInfra})
	}
	return b.String()
}

func TestBuildMeterTree(t *testing.T) {
	infra, hidden := plantTestInfra()
	rows := []MeterRow{meterTestRow("1", "P", "5 kWh"), meterTestRow("2", "H", ""), meterTestRow("3", "F", "1"), meterTestRow("4", "L", "1")}
	rows[1].Stale, rows[2].ThrAlarms = true, 1
	v := buildMeterTree(meterTreeInput{Infra: infra, Hidden: hidden, Rows: rows, Query: url.Values{"kind": {"counter"}, "msg": {"x"}}, Lang: "de"})
	want := map[string]string{"1": "Halle/Presse", "2": "Halle", "3": "Anlage ohne Zugang", "4": "Anlage ohne Zugang"}
	got := treeLeafPlaces(v)
	// Kette ohne eigene Einträge wird zusammengezogen – hier hat die Halle eine Messstelle.
	if !reflect.DeepEqual(got, map[string]string{"1": "Halle/Presse", "2": "Halle", "3": want["3"], "4": want["4"]}) {
		t.Fatalf("Zuordnung: %v", got)
	}
	if v.Total != 4 {
		t.Errorf("Total %d", v.Total)
	}
	all := treeAllText(v)
	for _, forbidden := range []string{"Fremde", "Neubau", "msg="} {
		if strings.Contains(all, forbidden) {
			t.Errorf("Baum nennt %q: %s", forbidden, all)
		}
	}
	if !strings.Contains(all, "/energy/meters?infra=P&kind=counter&meter=1") {
		t.Errorf("Blatt-Adresse: %s", all)
	}
	if !strings.Contains(all, "/energy/meters?kind=counter&meter=3") {
		t.Errorf("Blatt ohne Zugang filtert nicht nach der Anlage: %s", all)
	}
	if v.NoInfra == nil || v.NoInfra.URL != "" {
		t.Errorf("„ohne Zugang“ hat keine eigene Liste: %+v", v.NoInfra)
	}
	if v.Base != "/energy/meters" || v.ListURL != "/energy/meters?kind=counter&liste=1" || v.BackURL != "/energy/meters" {
		t.Errorf("Adressen: %q %q %q", v.Base, v.ListURL, v.BackURL)
	}
	if len(v.Hidden) == 0 {
		t.Error("ohne versteckte Felder hängt die Vorlage tab=items an die Suche")
	}

	sel := buildMeterTree(meterTreeInput{Infra: infra, Hidden: hidden, Rows: rows, Node: "H", SelID: "1", Query: url.Values{}, Lang: "de"})
	if sel.Infra != "H" || sel.Selected != "1" || sel.SelHint != "" {
		t.Errorf("Auswahl: %q %q %q", sel.Infra, sel.Selected, sel.SelHint)
	}
	gone := buildMeterTree(meterTreeInput{Infra: infra, Hidden: hidden, Rows: rows, SelID: "99", Query: url.Values{}, Lang: "de"})
	if gone.SelHint == "" {
		t.Error("Hinweis bei nicht gezeigter Messstelle fehlt")
	}
}

func TestMeterViewMode(t *testing.T) {
	if got := meterTreeViewMode(url.Values{}); got != "tree" {
		t.Errorf("Einstieg: %q", got)
	}
	for _, k := range []string{"liste", "infra", "meter", "q", "new", "tab", "stale"} {
		if got := meterTreeViewMode(url.Values{k: {"1"}}); got != "list" {
			t.Errorf("%s: %q", k, got)
		}
	}
}

func TestBuildWatchTree(t *testing.T) {
	infra, _ := visibleGaugeInfra(gaugeTestNodes(), stockScope{All: true}, nil)
	v := buildWatchTree(watchTreeInput{Infra: infra, Cards: []string{"P"}, BoardID: "b1", Node: "F",
		Boards: []watchBoard{{ID: "b1", Name: "Eins"}, {ID: "b2", Name: "Zwei"}}, Lang: "de"})
	var names []string
	var walk func(ns []treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			names = append(names, n.ID)
			walk(n.Children)
		}
	}
	walk(v.Nodes)
	if !reflect.DeepEqual(names, []string{"H", "F", "P"}) {
		t.Fatalf("Knoten: %v (nur Karten und Vorfahren)", names)
	}
	if !v.NoCounts || !v.FilterNodes || v.Infra != "F" {
		t.Errorf("Zahlen/Filter/Auswahl: %v %v %q", v.NoCounts, v.FilterNodes, v.Infra)
	}
	if len(v.Chips) != 2 || !v.Chips[0].Active || v.Chips[1].URL != "/plant-watch?b=b2" || v.Chips[0].Count >= 0 {
		t.Errorf("Übersichten als Auswahl: %+v", v.Chips)
	}
	if v.Nodes[0].URL != "/plant-watch?anlage=H&b=b1" || v.ListURL != "/plant-watch?b=b1&liste=1" || v.BackURL != "/plant-watch?b=b1" {
		t.Errorf("Adressen: %q %q %q", v.Nodes[0].URL, v.ListURL, v.BackURL)
	}
	only := buildWatchTree(watchTreeInput{Infra: infra, Cards: []string{"P"}, BoardID: "b1", Only: true, Lang: "de"})
	if only.Nodes[0].URL != "/plant-watch?anlage=H&b=b1&only=1" {
		t.Errorf("„Nur Auffälliges“ bleibt nicht erhalten: %q", only.Nodes[0].URL)
	}
}

func TestMeterRibbon(t *testing.T) {
	b := &BaseData{Page: "energy", NewFrame: true, Lang: "de", reqQuery: url.Values{"infra": {"P"}}}
	b.Plant = &plantFrame{Kind: plantMeters, Page: "list", CanNew: workAct{OK: true}}
	items := ribbonActionsOf(ribbonFor(b))
	if it := items["std-new"]; it.Href != "/energy/meters?infra=P&new=1" || it.Label != "Neue Messstelle" {
		t.Errorf("Neu: %+v", it)
	}
	for _, k := range []string{"meter-edit", "meter-thr", "meter-ver", "meter-delete"} {
		if items[k].Why == "" {
			t.Errorf("%s ohne Auswahl nicht grau", k)
		}
	}
	if items["meter-list"].Href != "/energy/meters?infra=P&liste=1" || items["meter-settings"].Href != "/energy/meters?tab=settings" {
		t.Errorf("Ansichten: %q %q", items["meter-list"].Href, items["meter-settings"].Href)
	}

	row := meterTestRow("m1", "P", "1")
	row.CanEdit = true
	b.Plant.Meter, b.Plant.CanNew = &row, workAct{Why: "kein Recht"}
	items = ribbonActionsOf(ribbonFor(b))
	if it := items["std-new"]; it.Href != "" || it.Why == "" {
		t.Errorf("Neu ohne Recht: %+v", it)
	}
	if it := items["meter-edit"]; it.Why != "" || it.Action != "meter-row" || it.Arg != "edit:m1" {
		t.Errorf("Bearbeiten: %+v", it)
	}
	if items["meter-delete"].Why == "" || items["meter-ver"].Why == "" || items["meter-thr"].Why != "" {
		t.Errorf("Löschen/Fassungen/Schwellwerte: %+v %+v %+v", items["meter-delete"], items["meter-ver"], items["meter-thr"])
	}
}

func TestWatchRibbon(t *testing.T) {
	b := &BaseData{Page: "plant-watch", NewFrame: true, Lang: "de"}
	board := watchBoard{ID: "b1", Name: "Eins"}
	b.Plant = &plantFrame{Kind: plantWatchKind, Page: "list", Board: &board, Boards: []watchBoard{board, {ID: "b2", Name: "Zwei"}}}
	items := ribbonActionsOf(ribbonFor(b))
	if items["std-new"].Href != "/plant-watch?edit=new" {
		t.Errorf("Neu: %+v", items["std-new"])
	}
	if items["watch-edit"].Why == "" || items["watch-open"].Why == "" {
		t.Errorf("ohne Recht bzw. Anlage nicht grau: %+v %+v", items["watch-edit"], items["watch-open"])
	}
	if items["watch-only"].Href != "/plant-watch?b=b1&only=1" {
		t.Errorf("Nur Auffälliges: %q", items["watch-only"].Href)
	}
	if items["watch-b-b2"].Href != "/plant-watch?b=b2" {
		t.Errorf("Übersicht wechseln: %+v", items["watch-b-b2"])
	}

	board.CanEdit = true
	b.Plant.Node, b.Plant.Only = "P", true
	items = ribbonActionsOf(ribbonFor(b))
	if items["watch-edit"].Href != "/plant-watch?b=b1&edit=b1" || items["watch-open"].Href != "/infrastructure/P" {
		t.Errorf("Bearbeiten/Öffnen: %q %q", items["watch-edit"].Href, items["watch-open"].Href)
	}
	if it := items["watch-only"]; !it.On || it.Href != "/plant-watch?anlage=P&b=b1" {
		t.Errorf("Nur Auffälliges aus: %+v", it)
	}
}
