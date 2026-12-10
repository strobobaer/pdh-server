package web

import (
	"regexp"
	"strings"
	"testing"
)

// Anlagen › Infrastruktur mit Baum (0.82.156, infra_tree.go).

func infraTreeSample() []InfraNodeView {
	return []InfraNodeView{
		{ID: "g1", Name: "Halle 1", Type: "building", TypeIcon: "ti-building", Children: []InfraNodeView{
			{ID: "p1", ParentID: "g1", Name: "Presse", Type: "plant", TypeIcon: "ti-engine"},
			{ID: "p2", ParentID: "g1", Name: "Neubau", Type: "plant", TypeIcon: "ti-engine", Locked: true, Construction: true},
		}},
		{ID: "g2", Name: "Halle 2", Type: "building", TypeIcon: "ti-building"},
	}
}

func TestInfraTreeAllNodes(t *testing.T) {
	all := infraTreeSample()
	v := buildInfraTree(infraTreeInput{Nodes: all, All: all, Sel: "p1", Move: true, Lang: "de"})
	if len(v.Nodes) != 2 || len(v.Nodes[0].Children) != 2 {
		t.Fatalf("auch leere Orte stehen im Baum: %+v", v.Nodes)
	}
	var p1, p2 treeNode
	for _, n := range v.Nodes[0].Children {
		switch n.ID {
		case "p1":
			p1 = n
		case "p2":
			p2 = n
		}
	}
	if !p1.Active || !p1.Movable || p1.URL != "/infrastructure/p1" {
		t.Errorf("gewählte Anlage: %+v", p1)
	}
	if !p2.Locked || p2.Movable || p2.URL != "" {
		t.Errorf("gesperrte Anlage im Bau: %+v", p2)
	}
	if v.MoveURL != "/infrastructure/" || !v.TopDrop || v.ListURL != "/infrastructure?liste=1" || len(v.Chips) != 0 {
		t.Errorf("Ziehen/Adressen: %+v", v)
	}
	if !strings.Contains(v.Summary, "2 Gebäude") || !strings.Contains(v.Summary, "2 Anlagen") {
		t.Errorf("Zahlen: %s", v.Summary)
	}
	// ohne Recht: keine Griffe, kein Ziel
	v = buildInfraTree(infraTreeInput{Nodes: all, All: all, Lang: "de"})
	if v.MoveURL != "" || v.TopDrop || v.Nodes[0].Movable || v.Nodes[0].Children[0].Movable {
		t.Errorf("ohne Recht ziehbar: %+v", v)
	}
}

func TestInfraTreeKeepsCategory(t *testing.T) {
	all := infraTreeSample()
	v := buildInfraTree(infraTreeInput{Nodes: all[1:], All: all, Tag: "c7", TagName: "Hydraulik", Lang: "de"})
	if v.ListURL != "/infrastructure?liste=1&tag=c7" || v.Nodes[0].URL != "/infrastructure/g2?tag=c7" {
		t.Errorf("Kategorie geht in Verweisen verloren: %s %s", v.ListURL, v.Nodes[0].URL)
	}
	if len(v.Chips) != 2 || !v.Chips[1].Active || !strings.Contains(v.Chips[1].Label, "Hydraulik") || v.Chips[0].URL != "/infrastructure?liste=1" {
		t.Errorf("Filter nicht sichtbar: %+v", v.Chips)
	}
}

func TestInfraTreeViewMode(t *testing.T) {
	for q, want := range map[string]string{"": "tree", "liste=1": "list", "open=x": "list", "new=vehicle": "list", "bulk=x": "list"} {
		r := map[string][]string{}
		if k, v, ok := strings.Cut(q, "="); ok {
			r[k] = []string{v}
		}
		if got := infraTreeViewMode(r); got != want {
			t.Errorf("%q: %s", q, got)
		}
	}
}

// Die Reiter im Menüband folgen denselben Bedingungen wie die Anlagenseite.
func TestInfraDetailTabsMatchTemplate(t *testing.T) {
	page := readTemplate(t, "infra_detail.gohtml")
	var tpl []string
	for _, m := range regexp.MustCompile(`class="rec-tab" data-tab="([a-z]+)"`).FindAllStringSubmatch(page, -1) {
		tpl = append(tpl, m[1])
	}
	var got []string
	for _, x := range infraDetailTabs(infraTabFlags{Type: chamberType, CanEdit: true, HMI: true, ESPPDH: true, Gauge: true, Top: true}) {
		got = append(got, x.Key)
	}
	if strings.Join(got, ",") != strings.Join(tpl, ",") {
		t.Errorf("Reiter weichen ab:\nBand    %v\nVorlage %v", got, tpl)
	}
}

func infraRibbonItem(groups []ribbonGroup, key string) (ribbonItem, bool) {
	for _, g := range groups {
		for _, it := range g.Items {
			if it.Key == key {
				return it, true
			}
		}
	}
	return ribbonItem{}, false
}

func TestInfraFrameRibbon(t *testing.T) {
	b := infraBase(true)
	b.InfraFrame = &infraFrame{Page: "list"}
	a := pageActions(b)
	for _, k := range []string{"infra-open", "infra-qr", "infra-easy", "infra-label", "infra-move", "infra-tabs"} {
		it, ok := infraRibbonItem(a.Band, k)
		if !ok || it.Why == "" || it.Href != "" {
			t.Errorf("%s ohne Auswahl muss grau mit Grund sein: %+v", k, it)
		}
	}
	if it, ok := infraRibbonItem(a.Band, "infra-labels-all"); !ok || it.Href != "/a/labels?infra_all=1" {
		t.Errorf("Etiketten aller Anlagen: %+v", it)
	}
	if a.Std.Sel != "" {
		t.Errorf("Band beim Laden mit Vorauswahl: %q", a.Std.Sel)
	}

	// gewählte Anlage ohne Recht an ihr (nur andere Abteilung)
	b.InfraFrame = &infraFrame{Page: "detail", ID: "p1", Name: "Presse", Tabs: []workTab{{"docs", "Dokumente", "ti-paperclip"}}}
	a = pageActions(b)
	if a.Std.Sel != "p1" || a.Std.Can != "-" {
		t.Errorf("Auswahl: %+v", a.Std)
	}
	for _, k := range []stdKey{stdNew, stdCut, stdMark} {
		if it, _ := stdByKey(b, a.Std, k); it.Why == "" {
			t.Errorf("%s ohne Recht am Eintrag nicht grau: %+v", k, it)
		}
	}
	if it, _ := infraRibbonItem(a.Band, "infra-move"); it.Why == "" {
		t.Errorf("Verschieben ohne Recht: %+v", it)
	}
	if it, _ := infraRibbonItem(a.Band, "infra-easy"); it.Why == "" {
		t.Errorf("Easy-Mode ohne Recht: %+v", it)
	}
	tabs, _ := infraRibbonItem(a.Band, "infra-tabs")
	if len(tabs.Menu) != 1 || tabs.Menu[0].Href != "/infrastructure/p1?tab=docs" {
		t.Errorf("Reiter: %+v", tabs)
	}
	if _, ok := infraRibbonItem(a.Band, "infra-open"); ok {
		t.Error("„Öffnen“ auf der Anlagenseite")
	}

	// mit Recht an der Anlage
	b.InfraFrame.Edit = true
	b.CanManageRoles = true
	a = pageActions(b)
	if it, _ := stdByKey(b, a.Std, stdNew); it.Why != "" || a.Std.Can != "cut mark into" || a.Std.Into != "cut copy" {
		t.Errorf("mit Recht: %+v %+v", it, a.Std)
	}
	if it, _ := infraRibbonItem(a.Band, "infra-move"); it.Href != "/infrastructure/p1?verschieben=1" {
		t.Errorf("Verschieben: %+v", it)
	}
}
