package web

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Baum links neben Liste und Detail (work_tree.go) – alles ohne Datenbank.

// workTreeTestNodes: Halle 1 › Linie 1 › Presse 1 (Gerät Motor, Unteranlage Kühlung),
// Presse 3; Halle 1 › Linie 2 › Säge; Halle 2 › Fräse.
func workTreeTestNodes() []InfraNodeView {
	return []InfraNodeView{
		{ID: "H1", Name: "Halle 1", Type: "building", Children: []InfraNodeView{
			{ID: "L1", Name: "Linie 1", Type: "line", Children: []InfraNodeView{
				{ID: "P1", Name: "Presse 1", Type: "plant", Children: []InfraNodeView{
					{ID: "D1", Name: "Motor", Type: "device"},
					{ID: "P2", Name: "Kühlung", Type: "plant"},
				}},
				{ID: "P3", Name: "Presse 3", Type: "plant"},
			}},
			{ID: "L2", Name: "Linie 2", Type: "line", Children: []InfraNodeView{
				{ID: "P4", Name: "Säge", Type: "plant"},
			}},
		}},
		{ID: "H2", Name: "Halle 2", Type: "building", Children: []InfraNodeView{
			{ID: "P5", Name: "Fräse", Type: "plant"},
		}},
	}
}

func wtCard(id, infra string) workCard {
	return workCard{ID: id, Title: "Vorgang " + id, InfraID: infra}
}

func wtBuild(cards []workCard, mut func(*workTreeInput)) workTreeView {
	in := workTreeInput{Cards: cards, Nodes: workTreeTestNodes(),
		NodeURL: func(id string) string { return "/faults?tab=items&infra=" + id },
		LeafURL: func(id string) string { return "/faults/" + id }, Kind: "fault"}
	if mut != nil {
		mut(&in)
	}
	return buildWorkTree(in)
}

// wtDump: Baum als Zeilen „Ebene Name (Anzahl) [Blätter]“.
func wtDump(nodes []workTreeNode) []string {
	var out []string
	var walk func([]workTreeNode)
	walk = func(ns []workTreeNode) {
		for _, n := range ns {
			var ls []string
			for _, l := range n.Leaves {
				ls = append(ls, l.ID)
			}
			out = append(out, fmt.Sprintf("%d %s (%d) [%s]", n.Level, n.Name, n.Count, strings.Join(ls, ",")))
			walk(n.Children)
		}
	}
	walk(nodes)
	return out
}

func wtFind(nodes []workTreeNode, id string) *workTreeNode {
	for i := range nodes {
		if nodes[i].ID == id {
			return &nodes[i]
		}
		if n := wtFind(nodes[i].Children, id); n != nil {
			return n
		}
	}
	return nil
}

func wtExpect(t *testing.T, v workTreeView, want ...string) {
	t.Helper()
	if got := wtDump(v.Nodes); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Baum:\n%s\nerwartet:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWorkTreeOnlyNodesWithLeaves(t *testing.T) {
	v := wtBuild([]workCard{wtCard("a", "P3"), wtCard("b", "P4")}, nil)
	wtExpect(t, v,
		"1 Halle 1 (2) []",
		"2 Linie 1 › Presse 3 (1) [a]",
		"2 Linie 2 › Säge (1) [b]")
	for _, line := range wtDump(v.Nodes) {
		if strings.Contains(line, "Halle 2") || strings.Contains(line, "Fräse") || strings.Contains(line, "Presse 1") {
			t.Errorf("Knoten ohne Vorgänge im Baum: %s", line)
		}
	}
	if v.Total != 2 || v.NoInfra != nil {
		t.Errorf("Total %d, ohne Anlage %v", v.Total, v.NoInfra)
	}
	n := wtFind(v.Nodes, "P3")
	if n == nil || n.URL != "/faults?tab=items&infra=P3" || n.Path != "Halle 1 › Linie 1 › Presse 3" || n.Leaves[0].URL != "/faults/a" {
		t.Errorf("Knoten Presse 3: %+v", n)
	}
}

func TestWorkTreeCountsSubtree(t *testing.T) {
	v := wtBuild([]workCard{wtCard("a", "P1"), wtCard("b", "P1"), wtCard("c", "D1"), wtCard("d", "P2"), wtCard("e", "P3")}, nil)
	wtExpect(t, v,
		"1 Halle 1 › Linie 1 (5) []",
		"2 Presse 1 (4) [a,b]",
		"3 Motor (1) [c]",
		"3 Kühlung (1) [d]",
		"2 Presse 3 (1) [e]")
	if n := wtFind(v.Nodes, "L1"); n == nil || !n.Open {
		t.Errorf("Knoten mit Kindern nicht aufgeklappt: %+v", n)
	}
}

func TestWorkTreeNoInfraLast(t *testing.T) {
	v := wtBuild([]workCard{wtCard("a", ""), wtCard("b", "P3"), wtCard("c", "weg")}, nil)
	if v.NoInfra == nil || v.NoInfra.Count != 2 || len(v.NoInfra.Leaves) != 2 || v.NoInfra.ID != workTreeNoInfraID || v.NoInfra.Level != 1 {
		t.Fatalf("ohne Anlage: %+v", v.NoInfra)
	}
	if v.NoInfra.Name != "Ohne Anlage" || v.NoInfra.Leaves[0].ID != "a" || v.NoInfra.Leaves[1].ID != "c" {
		t.Errorf("ohne Anlage: %+v", v.NoInfra)
	}
	wtExpect(t, v, "1 Halle 1 › Linie 1 › Presse 3 (1) [b]")
}

func TestWorkTreeOrderLikeInfra(t *testing.T) {
	// Karten in umgekehrter Reihenfolge – der Baum folgt dem Anlagenbaum
	v := wtBuild([]workCard{wtCard("a", "P5"), wtCard("b", "P4"), wtCard("c", "P3")}, nil)
	wtExpect(t, v,
		"1 Halle 1 (2) []",
		"2 Linie 1 › Presse 3 (1) [c]",
		"2 Linie 2 › Säge (1) [b]",
		"1 Halle 2 › Fräse (1) [a]")
}

func TestWorkTreeLeafOrder(t *testing.T) {
	cards := []workCard{
		{ID: "termin", InfraID: "P3", Priority: "medium"},
		{ID: "krit", InfraID: "P3", Priority: "critical", dueAt: time.Date(2026, 12, 24, 0, 0, 0, 0, time.Local)},
		{ID: "ueber", InfraID: "P3", Priority: "low", Overdue: true, dueAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)},
		{ID: "hoch", InfraID: "P3", Priority: "high", dueAt: time.Date(2026, 12, 30, 0, 0, 0, 0, time.Local)},
		{ID: "termin2", InfraID: "P3", Priority: "medium"},
	}
	v := wtBuild(cards, nil)
	// Dringlichkeit (23.12.2026): hoch/kritisch zuerst (darin nach Fälligkeit), dann Fälligkeit – Überfälliges vor Offenem
	wtExpect(t, v, "1 Halle 1 › Linie 1 › Presse 3 (5) [krit,hoch,ueber,termin,termin2]")
	if l := v.Nodes[0].Leaves[2]; l.ID != "ueber" || !l.Overdue {
		t.Errorf("überfällig nicht markiert: %+v", l)
	}
}

func TestWorkTreePlantMode(t *testing.T) {
	v := wtBuild([]workCard{wtCard("a", "D1"), wtCard("b", "P2"), wtCard("c", "L2"), wtCard("d", "P3"), wtCard("e", "H2")},
		func(in *workTreeInput) { in.Mode = workTreeModePlant })
	if v.Mode != workTreeModePlant {
		t.Errorf("Modus %q", v.Mode)
	}
	wtExpect(t, v,
		"1 Presse 1 (2) [a]",
		"2 Kühlung (1) [b]",
		"1 Presse 3 (1) [d]",
		"1 Linie 2 (1) [c]",
		"1 Halle 2 (1) [e]")
	p1 := wtFind(v.Nodes, "P1")
	if p1 == nil || p1.Sub != "Halle 1 › Linie 1 › Presse 1" || p1.Path != p1.Sub {
		t.Errorf("Pfad als zweite Zeile fehlt: %+v", p1)
	}
	if k := wtFind(v.Nodes, "P2"); k == nil || k.Sub != "Halle 1 › Linie 1 › Presse 1 › Kühlung" {
		t.Errorf("Unteranlage: %+v", k)
	}
	if wtFind(v.Nodes, "H1") != nil || wtFind(v.Nodes, "L1") != nil || wtFind(v.Nodes, "D1") != nil {
		t.Error("Gebäude, Linie oder Gerät als Knoten im Modus „Nur Anlagen“")
	}
	// unbekannter Modus = vollständig
	if v := wtBuild([]workCard{wtCard("a", "D1")}, func(in *workTreeInput) { in.Mode = "x" }); v.Mode != workTreeModeFull {
		t.Errorf("Modus %q", v.Mode)
	}
	full := wtBuild([]workCard{wtCard("a", "D1")}, nil)
	if n := wtFind(full.Nodes, "D1"); n == nil || n.Sub != "" {
		t.Errorf("vollständig: Gerät fehlt oder hat Pfadzeile: %+v", n)
	}
	// Anker: Gerät → Anlage, Unteranlage bleibt, Linie ohne Anlage darüber bleibt selbst
	anchor := workTreePlant(infraFlat(workTreeTestNodes()))
	for id, want := range map[string]string{"D1": "P1", "P2": "P2", "P1": "P1", "L1": "L1", "H1": "H1"} {
		if anchor[id] != want {
			t.Errorf("Anker %s = %q, will %q", id, anchor[id], want)
		}
	}
}

func TestWorkTreeChainCompress(t *testing.T) {
	v := wtBuild([]workCard{wtCard("a", "P3")}, nil)
	if len(v.Nodes) != 1 || v.Nodes[0].ID != "P3" || v.Nodes[0].Name != "Halle 1 › Linie 1 › Presse 3" || v.Nodes[0].Level != 1 ||
		v.Nodes[0].URL != "/faults?tab=items&infra=P3" {
		t.Errorf("Kette nicht zusammengezogen: %+v", v.Nodes)
	}
	pm := wtBuild([]workCard{wtCard("a", "P2")}, func(in *workTreeInput) { in.Mode = workTreeModePlant })
	wtExpect(t, pm, "1 Presse 1 › Kühlung (1) [a]")
	// Knoten mit eigenen Blättern wird nicht zusammengezogen
	keep := wtBuild([]workCard{wtCard("a", "P1"), wtCard("b", "P2")}, func(in *workTreeInput) { in.Mode = workTreeModePlant })
	wtExpect(t, keep, "1 Presse 1 (2) [a]", "2 Kühlung (1) [b]")
	// markiert bleibt markiert
	act := wtBuild([]workCard{wtCard("a", "P3")}, func(in *workTreeInput) { in.Infra = "L1" })
	if !act.Nodes[0].Active {
		t.Error("gewählte Linie in der zusammengezogenen Kette nicht markiert")
	}
}

func TestWorkTreeSelectedPathOpen(t *testing.T) {
	v := wtBuild([]workCard{wtCard("a", "P3"), wtCard("b", "P4")}, func(in *workTreeInput) {
		in.Sel = workSel{ID: "a", InfraID: "P3", Open: true}
	})
	if v.Selected != "a" || v.SelHint != "" {
		t.Errorf("Auswahl %q, Hinweis %q", v.Selected, v.SelHint)
	}
	n := wtFind(v.Nodes, "P3")
	if n == nil || !n.Leaves[0].Active || n.Active || !n.Open || !v.Nodes[0].Open {
		t.Errorf("gewähltes Blatt: %+v", n)
	}
	if wtFind(v.Nodes, "P4").Leaves[0].Active {
		t.Error("fremdes Blatt markiert")
	}
	// geschlossener Vorgang: nur die Anlage markiert, Pfad dahin bleibt sichtbar
	c := wtBuild([]workCard{wtCard("a", "P3"), wtCard("b", "P4")}, func(in *workTreeInput) {
		in.Sel = workSel{ID: "zu", InfraID: "P1"}
	})
	p1 := wtFind(c.Nodes, "P1")
	if p1 == nil || !p1.Active || p1.Count != 0 {
		t.Fatalf("Anlage des geschlossenen Vorgangs: %+v", p1)
	}
	if !c.Nodes[0].Open || wtFind(c.Nodes, "L1") == nil {
		t.Errorf("Pfad zur Anlage nicht offen: %v", wtDump(c.Nodes))
	}
	for _, line := range wtDump(c.Nodes) {
		if strings.Contains(line, "zu") {
			t.Errorf("geschlossener Vorgang als Blatt: %s", line)
		}
	}
}

func TestWorkTreeSelHint(t *testing.T) {
	closed := wtBuild([]workCard{wtCard("a", "P3")}, func(in *workTreeInput) { in.Sel = workSel{ID: "zu", InfraID: "P3"} })
	if closed.SelHint != "Abgeschlossener Vorgang – nicht in der Liste der offenen" || !wtFind(closed.Nodes, "P3").Active {
		t.Errorf("geschlossen: %q %v", closed.SelHint, wtDump(closed.Nodes))
	}
	other := wtBuild([]workCard{wtCard("a", "P3")}, func(in *workTreeInput) { in.Sel = workSel{ID: "plan", InfraID: "P4", Open: true} })
	if other.SelHint != "Nicht in der gewählten Ansicht" || !wtFind(other.Nodes, "P4").Active {
		t.Errorf("nicht im Chip: %q %v", other.SelHint, wtDump(other.Nodes))
	}
	there := wtBuild([]workCard{wtCard("a", "P3")}, func(in *workTreeInput) { in.Sel = workSel{ID: "a", InfraID: "P3", Open: true} })
	if there.SelHint != "" {
		t.Errorf("Blatt da, trotzdem Hinweis %q", there.SelHint)
	}
	none := wtBuild([]workCard{wtCard("a", "P3")}, nil)
	if none.SelHint != "" {
		t.Errorf("Liste ohne Auswahl mit Hinweis %q", none.SelHint)
	}
	// ohne Anlage: Hinweis, kein Knoten
	noInfra := wtBuild([]workCard{wtCard("a", "P3")}, func(in *workTreeInput) { in.Sel = workSel{ID: "x"} })
	if noInfra.SelHint == "" || len(noInfra.Nodes) != 1 || noInfra.Nodes[0].Active {
		t.Errorf("ohne Anlage: %q %+v", noInfra.SelHint, noInfra.Nodes)
	}
}

func TestWorkTreeForeignInfraHidden(t *testing.T) {
	for _, infra := range []string{"P5", "H2", "unbekannt"} {
		v := wtBuild([]workCard{wtCard("a", "P3")}, func(in *workTreeInput) { in.Infra = infra })
		if v.Infra != infra {
			t.Errorf("Infra %q nicht übernommen", infra)
		}
		if wtFind(v.Nodes, "P5") != nil || wtFind(v.Nodes, "H2") != nil {
			t.Errorf("%s: fremde Anlage als Knoten", infra)
		}
		var all []string
		var walk func([]workTreeNode)
		walk = func(ns []workTreeNode) {
			for _, n := range ns {
				all = append(all, n.Name, n.Path, n.Sub)
				walk(n.Children)
			}
		}
		walk(v.Nodes)
		if s := strings.Join(all, "|"); strings.Contains(s, "Fräse") || strings.Contains(s, "Halle 2") {
			t.Errorf("%s: fremder Anlagenpfad im Baum: %s", infra, s)
		}
	}
	v := wtBuild([]workCard{wtCard("a", "P3"), wtCard("b", "P4")}, func(in *workTreeInput) { in.Infra = "P3" })
	if n := wtFind(v.Nodes, "P3"); n == nil || !n.Active {
		t.Errorf("gewählte Anlage mit Vorgängen nicht markiert: %+v", n)
	}
	if wtFind(v.Nodes, "P4").Active {
		t.Error("andere Anlage markiert")
	}
	// Modus „Nur Anlagen“: Gerät aus ?infra= markiert seine Anlage
	pm := wtBuild([]workCard{wtCard("a", "P1")}, func(in *workTreeInput) { in.Infra, in.Mode = "D1", workTreeModePlant })
	if n := wtFind(pm.Nodes, "P1"); n == nil || !n.Active {
		t.Errorf("Anlage des Geräts nicht markiert: %+v", n)
	}
}

func TestWorkTreeLeafLimit(t *testing.T) {
	var cards []workCard
	for i := 0; i < 60; i++ {
		cards = append(cards, wtCard(fmt.Sprintf("c%02d", i), "P3"))
	}
	v := wtBuild(cards, nil)
	n := wtFind(v.Nodes, "P3")
	if n == nil || len(n.Leaves) != workTreeLeafLimit || n.More != 10 || n.MoreURL != "/faults?tab=items&infra=P3" {
		t.Fatalf("Grenze: %d Blätter, %d weitere, %q", len(n.Leaves), n.More, n.MoreURL)
	}
	// gewählter Vorgang über der Grenze bleibt sichtbar
	s := wtBuild(cards, func(in *workTreeInput) { in.Sel = workSel{ID: "c55", InfraID: "P3", Open: true} })
	n = wtFind(s.Nodes, "P3")
	if len(n.Leaves) != workTreeLeafLimit+1 || n.More != 9 || !n.Leaves[workTreeLeafLimit].Active || s.SelHint != "" {
		t.Errorf("gewählter Vorgang über der Grenze: %d Blätter, %d weitere, Hinweis %q", len(n.Leaves), n.More, s.SelHint)
	}
	small := wtBuild(cards[:5], func(in *workTreeInput) { in.LeafLimit = 3 })
	if n := wtFind(small.Nodes, "P3"); len(n.Leaves) != 3 || n.More != 2 {
		t.Errorf("eigene Grenze: %d/%d", len(n.Leaves), n.More)
	}
	// ohne Anlage gilt dieselbe Grenze
	var loose []workCard
	for i := 0; i < 55; i++ {
		loose = append(loose, wtCard(fmt.Sprintf("x%02d", i), ""))
	}
	if v := wtBuild(loose, nil); v.NoInfra == nil || len(v.NoInfra.Leaves) != workTreeLeafLimit || v.NoInfra.More != 5 || v.NoInfra.Count != 55 {
		t.Errorf("ohne Anlage über der Grenze: %+v", v.NoInfra)
	}
}

func TestWorkTreeCountBeforeLimit(t *testing.T) {
	var cards []workCard
	for i := 0; i < 70; i++ {
		infra := "P3"
		if i%7 == 0 {
			infra = "P1"
		}
		cards = append(cards, wtCard(fmt.Sprintf("c%02d", i), infra))
	}
	v := wtBuild(cards, nil)
	if n := wtFind(v.Nodes, "P3"); n == nil || n.Count != 60 || len(n.Leaves) != workTreeLeafLimit {
		t.Errorf("Presse 3: %+v", n)
	}
	if v.Nodes[0].Count != 70 || v.Total != 70 {
		t.Errorf("Summe %d, Total %d", v.Nodes[0].Count, v.Total)
	}
}

func TestWorkTreeCycleSafe(t *testing.T) {
	// flache Liste mit Zyklus a → b → a und doppelter ID; verschachtelt mit doppelter ID
	nodes := []InfraNodeView{
		{ID: "a", Name: "A", ParentID: "b", Type: "plant"},
		{ID: "b", Name: "B", ParentID: "a", Type: "plant"},
		{ID: "a", Name: "A doppelt", Type: "plant"},
		{ID: "c", Name: "C", Type: "building", Children: []InfraNodeView{{ID: "c", Name: "C doppelt"}, {ID: "d", Name: "D", Type: "device"}}},
	}
	for _, mode := range []string{workTreeModeFull, workTreeModePlant} {
		v := buildWorkTree(workTreeInput{Cards: []workCard{wtCard("1", "a"), wtCard("2", "b"), wtCard("3", "d")}, Nodes: nodes, Mode: mode})
		total := 0
		var walk func([]workTreeNode, int)
		walk = func(ns []workTreeNode, depth int) {
			if depth > 10 {
				t.Fatalf("%s: Baum zu tief – Zyklus?", mode)
			}
			for _, n := range ns {
				total += len(n.Leaves)
				walk(n.Children, depth+1)
			}
		}
		walk(v.Nodes, 0)
		if total != 3 || v.NoInfra != nil {
			t.Errorf("%s: %d Blätter im Baum, ohne Anlage %v: %v", mode, total, v.NoInfra, wtDump(v.Nodes))
		}
	}
	if v := buildWorkTree(workTreeInput{Cards: []workCard{wtCard("1", "a")}}); v.NoInfra == nil || v.NoInfra.Count != 1 || v.Nodes != nil {
		t.Errorf("ohne Anlagenbaum: %+v", v)
	}
	if v := buildWorkTree(workTreeInput{}); v.Nodes != nil || v.NoInfra != nil || v.Total != 0 {
		t.Errorf("leerer Baum: %+v", v)
	}
}

func TestWorkTreeSetupNoPrio(t *testing.T) {
	k := workKinds["setup"]
	cards := []workCard{
		{ID: "s3", Title: "RZ-0003 · Reinigung", InfraID: "P3", Status: "running", StatusLabel: k.statusText("running")},
		{ID: "s1", Title: "RZ-0001 · Formatwechsel", InfraID: "P3", Status: "running", StatusLabel: k.statusText("running")},
		{ID: "s2", Title: "RZ-0002 · Werkzeug", InfraID: "P3", Status: "running", StatusLabel: k.statusText("running")},
	}
	v := wtBuild(cards, func(in *workTreeInput) { in.Kind = "setup" })
	n := wtFind(v.Nodes, "P3")
	if n == nil {
		t.Fatal("Knoten fehlt")
	}
	var ids []string
	for _, l := range n.Leaves {
		ids = append(ids, l.ID)
		if l.IconTone != "muted" || l.IconLabel != "Rüstzeit" || l.Icon != recordIcon("setup") {
			t.Errorf("Rüstzeit ohne gedämpftes Art-Symbol: %+v", l)
		}
		if l.StatusLabel != "Rüsten" || !strings.HasPrefix(l.Note, "RZ-") || strings.HasPrefix(l.Title, "RZ-") {
			t.Errorf("Blatt: %+v", l)
		}
	}
	if strings.Join(ids, ",") != "s3,s1,s2" {
		t.Errorf("Reihenfolge der Abfrage nicht erhalten: %v", ids)
	}
}

func TestWorkTreeLeafFields(t *testing.T) {
	c := workCard{ID: "f1", Title: "Presse steht", InfraID: "P3", Priority: "high", PriorityLabel: "Hoch", PriorityDot: "d-red",
		StatusLabel: "Erkannt", StatusClass: "b-amber"}
	l := wtBuild([]workCard{c}, nil).Nodes[0].Leaves[0]
	if l.Title != "Presse steht" || l.Icon != "ti-alert-triangle" || l.IconTone != "err" || l.IconLabel != "Priorität: Hoch" || l.StatusLabel != "Erkannt" || l.StatusTone != "" || l.URL != "/faults/f1" {
		t.Errorf("Blatt: %+v", l)
	}
}

// Reiter der Detailvorlagen = workDetailTabs (Gruppe „Vorgang“ im Menüband).
func TestWorkDetailTabsMatchTemplates(t *testing.T) {
	tabRe := regexp.MustCompile(`<a class="rec-tab" data-tab="([a-z]+)"[^>]*><i class="ti (ti-[a-z0-9-]+)"></i>\s*([^<]+)`)
	pages := map[string]string{"fault": "fault_detail", "ticket": "ticket_detail", "task": "task_detail",
		"maintenance": "maintenance_detail", "setup": "setup_detail"}
	if len(workDetailTabs) != len(pages) {
		t.Errorf("workDetailTabs hat %d Arten, erwartet %d", len(workDetailTabs), len(pages))
	}
	for kind, page := range pages {
		src, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", page+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		s := strings.ReplaceAll(string(src), "\r\n", "\n")
		i := strings.Index(s, `<div class="rec-tabs"`)
		if i < 0 {
			t.Fatalf("%s: .rec-tabs fehlt", page)
		}
		block := s[i:]
		block = block[:strings.Index(block, "</div>")]
		var got []workTab
		for _, m := range tabRe.FindAllStringSubmatch(block, -1) {
			got = append(got, workTab{Key: m[1], Icon: m[2], Label: strings.TrimSpace(m[3])})
		}
		if n := strings.Count(block, "data-tab="); n != len(got) {
			t.Errorf("%s: %d Reiter, %d erkannt", page, n, len(got))
		}
		want := workDetailTabs[kind]
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: Reiter der Vorlage\n%v\nworkDetailTabs[%q]\n%v", page, got, kind, want)
		}
		if kind == "setup" && !strings.Contains(block, `{{if .CanEdit}}<a class="rec-tab" data-tab="edit"`) {
			t.Error("setup_detail: Reiter „Bearbeiten“ nicht mehr an .CanEdit gebunden – workDetailTabs prüfen")
		}
	}
}

// Aufgabe 1.5: Symbole, zweite Zeile, Rüstzeit-Nummer, Status-Ton, Ebene der Knoten.

func wtLeaf(t *testing.T, kind string, c workCard) treeLeaf {
	t.Helper()
	c.InfraID = "P3"
	v := wtBuild([]workCard{c}, func(in *workTreeInput) { in.Kind = kind })
	n := wtFind(v.Nodes, "P3")
	if n == nil || len(n.Leaves) != 1 {
		t.Fatalf("Blatt fehlt: %v", wtDump(v.Nodes))
	}
	return n.Leaves[0]
}

func TestWorkLeafSymbols(t *testing.T) {
	l := wtLeaf(t, "fault", workCard{ID: "f", Title: "A", Priority: "critical"})
	if l.Icon != "ti-alert-octagon" || l.IconTone != "err" || l.IconLabel != "Priorität: Kritisch" {
		t.Errorf("Störung kritisch: %+v", l)
	}
	l = wtLeaf(t, "ticket", workCard{ID: "t", Title: "B", Priority: "low"})
	if l.Icon != "ti-arrow-down" || l.IconTone != "muted" || l.IconLabel != "Priorität: Niedrig" {
		t.Errorf("Ticket niedrig: %+v", l)
	}
	l = wtLeaf(t, "setup", workCard{ID: "s", Title: "C"})
	if l.Icon != recordIcon("setup") || l.IconTone != "muted" || l.IconLabel != "Rüstzeit" {
		t.Errorf("Rüstzeit: %+v", l)
	}
}

func TestWorkLeafLine2(t *testing.T) {
	cases := []struct {
		name string
		c    workCard
		want string
		late bool
	}{
		{"zugewiesen, fällig", workCard{Who: "Anna Berg", Due: "12.12.2026"}, "Anna Berg · fällig 12.12.", false},
		{"ohne Zuweisung", workCard{Unassigned: true, Due: "12.12.2026"}, "Ohne Zuweisung · fällig 12.12.", false},
		{"überfällig", workCard{Who: "Anna Berg", Due: "03.12.2026", Overdue: true}, "Anna Berg · überfällig seit 03.12.", true},
		{"ohne Fälligkeit", workCard{Who: "Anna Berg", CreatedAgo: "vor 3d"}, "Anna Berg · vor 3d", false},
	}
	for _, c := range cases {
		cc := c.c
		cc.ID, cc.Title = "x", "T"
		l := wtLeaf(t, "task", cc)
		if l.Note != c.want || l.Overdue != c.late {
			t.Errorf("%s: Note %q (erwartet %q), Overdue %v", c.name, l.Note, c.want, l.Overdue)
		}
	}
	// Überfällig ist auch ohne Farbe lesbar: der Text steht im gerenderten Blatt.
	l := wtLeaf(t, "task", workCard{ID: "x", Title: "T", Who: "Anna Berg", Due: "03.12.2026", Overdue: true})
	v := &workTreeView{Kind: "task", Nodes: []workTreeNode{{ID: "P3", Name: "P", Open: true, Level: 1, Leaves: []workTreeLeaf{l}}}}
	if out := renderWorkTreeOnly(t, v); !strings.Contains(out, "überfällig seit 03.12.") {
		t.Error("überfälliges Blatt ohne Text")
	}
}

func TestWorkLeafSetupNumber(t *testing.T) {
	l := wtLeaf(t, "setup", workCard{ID: "s", Title: "RZ-0012 · Werkzeugwechsel", Who: "Tim Technik", Due: "12.12.2026"})
	if l.Title != "Werkzeugwechsel" || !strings.HasPrefix(l.Note, "RZ-0012") || !strings.Contains(l.Note, "Tim Technik") {
		t.Errorf("Rüstzeit-Nummer: %+v", l)
	}
	l = wtLeaf(t, "setup", workCard{ID: "s", Title: "Werkzeugwechsel ohne Nummer", Who: "Tim Technik"})
	if l.Title != "Werkzeugwechsel ohne Nummer" || strings.Contains(l.Note, "RZ-") {
		t.Errorf("Titel ohne Muster: %+v", l)
	}
}

func TestWorkLeafStatusTone(t *testing.T) {
	for st, want := range map[string]string{"in_progress": "accent", "pending": "warn", "open": ""} {
		if l := wtLeaf(t, "fault", workCard{ID: "x", Title: "T", Status: st}); l.StatusTone != want {
			t.Errorf("Status %s: Ton %q, erwartet %q", st, l.StatusTone, want)
		}
	}
}

func TestWorkTreeNodeTier(t *testing.T) {
	v := wtBuild([]workCard{wtCard("1", "P3"), wtCard("2", "P4"), wtCard("3", "P5")}, func(in *workTreeInput) { in.Mode = workTreeModeFull })
	var tiers = map[string]int{}
	var walk func([]workTreeNode)
	walk = func(ns []workTreeNode) {
		for _, n := range ns {
			tiers[n.ID] = n.Tier
			walk(n.Children)
		}
	}
	walk(v.Nodes)
	want := map[string]int{"P3": 2, "P4": 2, "P5": 2}
	for id, w := range want {
		if got, ok := tiers[id]; !ok || got != w {
			t.Errorf("%s: Tier %d (da: %v), erwartet %d", id, got, ok, w)
		}
	}
	// Gebäude und Linie (nicht zusammengezogene Knoten) sind fett: hier steht Halle 1 über zwei Linien
	v = wtBuild([]workCard{wtCard("1", "P3"), wtCard("2", "P4")}, nil)
	tiers = map[string]int{}
	walk(v.Nodes)
	if tiers["H1"] != 1 {
		t.Errorf("Gebäude H1: Tier %d, erwartet 1 (%v)", tiers["H1"], wtDump(v.Nodes))
	}
}
