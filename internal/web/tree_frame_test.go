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

// Baum und Detail – Paket 2 Material: gemeinsamer Baum (tree_frame.go), Rahmen-Feld
// SideTree und die neuen Angaben der Vorlage widgets/work_tree.gohtml.

// Lager: Hauptlager › Regal A › Fach 1 / Fach 2, dazu ein leeres Lager.
func treeTestFlat() []treeFlat {
	return []treeFlat{
		{ID: "l1", Name: "Hauptlager", Path: "Hauptlager", Icon: "ti-building-warehouse"},
		{ID: "r1", ParentID: "l1", Name: "Regal A", Path: "Hauptlager › Regal A", Icon: "ti-layout-rows"},
		{ID: "f1", ParentID: "r1", Name: "Fach 1", Path: "Hauptlager › Regal A › Fach 1", Icon: "ti-box"},
		{ID: "f2", ParentID: "r1", Name: "Fach 2", Path: "Hauptlager › Regal A › Fach 2", Icon: "ti-box"},
		{ID: "l2", Name: "Außenlager", Path: "Außenlager", Icon: "ti-building-warehouse"},
	}
}

func treeLeaves(ids ...string) []treeLeaf {
	out := make([]treeLeaf, 0, len(ids))
	for _, id := range ids {
		out = append(out, treeLeaf{ID: id, Title: "Teil " + id, URL: "/inventory/" + id})
	}
	return out
}

func treeFind(nodes []treeNode, id string) *treeNode {
	for i := range nodes {
		if nodes[i].ID == id {
			return &nodes[i]
		}
		if n := treeFind(nodes[i].Children, id); n != nil {
			return n
		}
	}
	return nil
}

func TestTreeAssembleDistinctCount(t *testing.T) {
	// Ein Teil an zwei Fächern desselben Regals zählt im Regal und im Lagerort einmal.
	nodes, none, total := assembleTree(treeAssembleInput{Nodes: treeTestFlat(),
		Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1"), "f2": treeLeaves("p1")}})
	if total != 1 || none != nil {
		t.Fatalf("total %d (erwartet 1), none %v", total, none)
	}
	for id, want := range map[string]int{"l1": 1, "r1": 1, "f1": 1, "f2": 1} {
		if n := treeFind(nodes, id); n == nil || n.Count != want {
			t.Errorf("%s: %+v, erwartet Anzahl %d", id, n, want)
		}
	}
	if treeFind(nodes, "l2") != nil {
		t.Error("leeres Lager ohne KeepEmpty im Baum")
	}
	// Zwei Teile, eines doppelt, eines nur in „ohne“: verschiedene Kennungen über alles
	nodes, none, total = assembleTree(treeAssembleInput{Nodes: treeTestFlat(),
		Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1", "p2"), "f2": treeLeaves("p1"), "l2": treeLeaves("p2")},
		None:   treeLeaves("p3"), NoneID: "none", NoneName: "Ohne Lagerort", NoneIcon: "ti-map-pin-off"})
	if total != 3 {
		t.Errorf("total %d, erwartet 3", total)
	}
	if n := treeFind(nodes, "r1"); n == nil || n.Count != 2 {
		t.Errorf("Regal: %+v, erwartet 2", n)
	}
	if n := treeFind(nodes, "l2"); n == nil || n.Count != 1 {
		t.Errorf("Außenlager: %+v, erwartet 1", n)
	}
	if none == nil || none.ID != "none" || none.Name != "Ohne Lagerort" || none.Path != "Ohne Lagerort" || none.Icon != "ti-map-pin-off" ||
		none.Count != 1 || none.Level != 1 || !none.Open || len(none.Leaves) != 1 {
		t.Errorf("Knoten „ohne“ falsch: %+v", none)
	}
}

func TestTreeAssembleKeepEmpty(t *testing.T) {
	if nodes, _, total := assembleTree(treeAssembleInput{Nodes: treeTestFlat()}); len(nodes) != 0 || total != 0 {
		t.Errorf("ohne Blätter und ohne KeepEmpty: %d Knoten", len(nodes))
	}
	nodes, _, _ := assembleTree(treeAssembleInput{Nodes: treeTestFlat(), KeepEmpty: true})
	for _, id := range []string{"l1", "r1", "f1", "f2", "l2"} {
		n := treeFind(nodes, id)
		if n == nil {
			t.Errorf("KeepEmpty: %s fehlt", id)
			continue
		}
		if n.Count != 0 {
			t.Errorf("%s: Anzahl %d", id, n.Count)
		}
	}
	if len(nodes) != 2 || nodes[0].ID != "l1" || nodes[1].ID != "l2" {
		t.Errorf("oberste Ebene falsch: %+v", nodes)
	}
	// leere Knoten: zu, kein aria-expanded
	if n := treeFind(nodes, "f1"); n.Open {
		t.Error("leeres Fach aufgeklappt")
	}
	// Keep: ein leerer Knoten bleibt samt Vorfahren
	nodes, _, _ = assembleTree(treeAssembleInput{Nodes: treeTestFlat(), Keep: map[string]bool{"f2": true}})
	if treeFind(nodes, "f2") == nil || treeFind(nodes, "l1") == nil || treeFind(nodes, "f1") != nil || treeFind(nodes, "l2") != nil {
		t.Errorf("Keep falsch: %+v", nodes)
	}
}

func TestTreeAssembleNoCompress(t *testing.T) {
	in := treeAssembleInput{Nodes: treeTestFlat(), Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1")}}
	nodes, _, _ := assembleTree(in)
	if len(nodes) != 1 || nodes[0].ID != "l1" || nodes[0].Name != "Hauptlager" || nodes[0].Level != 1 {
		t.Fatalf("ohne Kürzen: %+v", nodes)
	}
	r := treeFind(nodes, "r1")
	f := treeFind(nodes, "f1")
	if r == nil || r.Name != "Regal A" || r.Level != 2 || f == nil || f.Name != "Fach 1" || f.Level != 3 || !f.Open || len(f.Leaves) != 1 {
		t.Errorf("Kette ohne Kürzen falsch: %+v / %+v", r, f)
	}
	in.Compress = true
	nodes, _, _ = assembleTree(in)
	if len(nodes) != 1 || nodes[0].ID != "f1" || nodes[0].Name != "Hauptlager › Regal A › Fach 1" || nodes[0].Level != 1 {
		t.Errorf("mit Kürzen: %+v", nodes)
	}
}

func TestTreeAssembleHideLeavesCounts(t *testing.T) {
	nodes, none, total := assembleTree(treeAssembleInput{Nodes: treeTestFlat(), HideLeaves: true, LeafLimit: 1,
		Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1", "p2", "p3"), "f2": treeLeaves("p4")},
		None:   treeLeaves("p5"), NoneID: "none", NoneName: "Ohne Lagerort"})
	if total != 5 {
		t.Errorf("total %d", total)
	}
	f1 := treeFind(nodes, "f1")
	if f1 == nil || f1.Count != 3 || f1.Leaves != nil || f1.More != 0 || f1.MoreURL != "" || f1.Open {
		t.Errorf("Fach 1 mit HideLeaves: %+v", f1)
	}
	if l1 := treeFind(nodes, "l1"); l1 == nil || l1.Count != 4 || !l1.Open {
		t.Errorf("Lagerort mit HideLeaves: %+v", l1)
	}
	if none == nil || none.Count != 1 || none.Leaves != nil || none.More != 0 {
		t.Errorf("„ohne“ mit HideLeaves: %+v", none)
	}
}

func TestTreeAssembleLeafLimitKeepsSel(t *testing.T) {
	url := func(id string) string { return "/storage?lagerort=" + id }
	nodes, _, _ := assembleTree(treeAssembleInput{Nodes: treeTestFlat(), LeafLimit: 2, SelLeaf: "p4", NodeURL: url,
		Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1", "p2", "p3", "p4", "p5")}})
	f1 := treeFind(nodes, "f1")
	if f1 == nil {
		t.Fatal("Fach 1 fehlt")
	}
	var ids []string
	for _, l := range f1.Leaves {
		ids = append(ids, l.ID)
		if l.Active != (l.ID == "p4") {
			t.Errorf("Blatt %s: Active %v", l.ID, l.Active)
		}
	}
	if strings.Join(ids, ",") != "p1,p2,p4" || f1.More != 2 || f1.Count != 5 || f1.MoreURL != "/storage?lagerort=f1" || f1.URL != f1.MoreURL {
		t.Errorf("Grenze: Blätter %v, More %d, Count %d, MoreURL %q", ids, f1.More, f1.Count, f1.MoreURL)
	}
	// Vorgabe der Grenze: workTreeLeafLimit
	many := make([]string, workTreeLeafLimit+3)
	for i := range many {
		many[i] = fmt.Sprintf("x%d", i)
	}
	nodes, _, _ = assembleTree(treeAssembleInput{Nodes: treeTestFlat(), Leaves: map[string][]treeLeaf{"f2": treeLeaves(many...)}})
	if f2 := treeFind(nodes, "f2"); f2 == nil || len(f2.Leaves) != workTreeLeafLimit || f2.More != 3 {
		t.Errorf("Vorgabe-Grenze falsch: %+v", f2)
	}
}

func TestTreeAssembleMarksAllLeavesOfSel(t *testing.T) {
	nodes, _, _ := assembleTree(treeAssembleInput{Nodes: treeTestFlat(), SelLeaf: "p1", Mark: map[string]bool{"r1": true},
		Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1", "p2"), "f2": treeLeaves("p1")}})
	n := 0
	for _, id := range []string{"f1", "f2"} {
		for _, l := range treeFind(nodes, id).Leaves {
			if l.Active != (l.ID == "p1") {
				t.Errorf("%s/%s: Active %v", id, l.ID, l.Active)
			}
			if l.Active {
				n++
			}
		}
	}
	if n != 2 {
		t.Errorf("gewähltes Teil an %d Blättern markiert, erwartet 2", n)
	}
	for id, want := range map[string]bool{"l1": false, "r1": true, "f1": false, "f2": false} {
		if got := treeFind(nodes, id).Active; got != want {
			t.Errorf("%s: Active %v, erwartet %v", id, got, want)
		}
	}
}

func TestTreeAssembleMovableParent(t *testing.T) {
	nodes, _, _ := assembleTree(treeAssembleInput{Nodes: treeTestFlat(), KeepEmpty: true, Movable: true})
	for id, want := range map[string]string{"l1": "", "r1": "l1", "f1": "r1", "f2": "r1", "l2": ""} {
		n := treeFind(nodes, id)
		if n == nil || !n.Movable || n.ParentID != want {
			t.Errorf("%s: %+v, erwartet Eltern %q", id, n, want)
		}
	}
	nodes, _, _ = assembleTree(treeAssembleInput{Nodes: treeTestFlat(), KeepEmpty: true})
	if n := treeFind(nodes, "f1"); n.Movable || n.ParentID != "" {
		t.Errorf("ohne Movable: %+v", n)
	}
}

func TestTreeAssembleCycleSafe(t *testing.T) {
	// a und b zeigen aufeinander, c auf sich selbst, d auf einen unbekannten Knoten,
	// e steht vor seinem Eltern f: Eltern zählen nur, wenn sie vorher stehen.
	flat := []treeFlat{{ID: "a", ParentID: "b", Name: "A"}, {ID: "b", ParentID: "a", Name: "B"}, {ID: "c", ParentID: "c", Name: "C"},
		{ID: "d", ParentID: "weg", Name: "D"}, {ID: "e", ParentID: "f", Name: "E"}, {ID: "f", Name: "F"}}
	leaves := map[string][]treeLeaf{}
	for _, n := range flat {
		leaves[n.ID] = treeLeaves("p" + n.ID)
	}
	done := make(chan struct{})
	var nodes []treeNode
	var total int
	go func() {
		nodes, _, total = assembleTree(treeAssembleInput{Nodes: flat, Leaves: leaves, Compress: true, Movable: true})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("assembleTree hängt bei einem Zyklus")
	}
	var top []string
	for _, n := range nodes {
		top = append(top, n.ID)
	}
	if strings.Join(top, ",") != "a,c,d,e,f" || total != 6 {
		t.Errorf("oberste Ebene %v, total %d", top, total)
	}
	if a := treeFind(nodes, "a"); a == nil || len(a.Children) != 1 || a.Children[0].ID != "b" || a.Count != 2 || a.Children[0].ParentID != "a" {
		t.Errorf("a/b falsch: %+v", a)
	}
}

func TestSideTreePrefersWork(t *testing.T) {
	work, stock := &treeView{Kind: "fault"}, &treeView{Kind: "lager"}
	var b BaseData
	if b.SideTree() != nil {
		t.Error("ohne Work und Stock ein Baum")
	}
	b.Stock = &stockFrame{Page: "parts", Tree: stock}
	if b.SideTree() != stock {
		t.Error("Lager-Baum nicht genommen")
	}
	b.Work = &workFrame{Kind: workKinds["fault"]} // Dashboard, Board: nur Menüband
	if b.SideTree() != stock {
		t.Error("Work ohne Baum verdeckt den Lager-Baum")
	}
	b.Work.Tree = work
	if b.SideTree() != work {
		t.Error("Vorgangs-Baum hat keinen Vorrang")
	}
	b.Work, b.Stock = nil, &stockFrame{Page: "part"}
	if b.SideTree() != nil {
		t.Error("Stock ohne Baum liefert einen Baum")
	}
	// über die eingebettete BaseData auch an den Seiten-Daten
	d := InventoryListData{}
	d.Stock = &stockFrame{Tree: stock}
	if d.SideTree() != stock {
		t.Error("SideTree nicht an InventoryListData")
	}
}

// stockTreeRenderView: Lager-Baum mit eigener Wurzel, versteckten Feldern und Notiz am Blatt.
func stockTreeRenderView() *treeView {
	return &treeView{Kind: "lager", Base: "/inventory", Plural: "Ersatzteile", Mode: "full", View: "list", Total: 2,
		ListURL: "/inventory", RootLabel: "Alle Lagerorte", RootIcon: "ti-building-warehouse", TreeLabel: "Lager",
		Hidden: []treeParam{{"status", "low"}, {"lagerort", "r1"}}, FilterNodes: true, Multi: true,
		Nodes: []treeNode{{ID: "l1", Name: "Hauptlager", Path: "Hauptlager", Icon: "ti-building-warehouse", URL: "/inventory?lagerort=l1",
			Level: 1, Count: 2, Open: true,
			Children: []treeNode{{ID: "r1", Name: "Regal A", Path: "Hauptlager › Regal A", Icon: "ti-layout-rows", URL: "/inventory?lagerort=r1",
				Level: 2, Count: 2, Open: true, Active: true,
				Leaves: []treeLeaf{{ID: "p1", Title: "Kugellager", Note: "A-1002", Qty: "3 Stk", URL: "/inventory?lagerort=r1&open=p1"},
					{ID: "p2", Title: "Dichtung", URL: "/inventory?lagerort=r1&open=p2"}}}}}}}
}

func TestFrameRendersStockTree(t *testing.T) {
	d := InventoryListData{Total: 1, Rows: []PartListRow{{ID: "p1", Name: "Kugellager", PartNumber: "A-1002", Stock: "3", Unit: "Stk"}}}
	d.Title = "Ersatzteillager"
	d.Look = d.Brand.DefaultLook()
	d.NewFrame = true
	d.Stock = &stockFrame{Page: "parts", Tree: stockTreeRenderView()}
	out := renderFrameForTest(t, "inventory", d)
	for _, want := range []string{`<div class="wt" data-wt-kind="lager" data-wt-view="list">`, `role="tree"`, `class="wt-main" data-block="detail"`,
		uiURL("worktree.css"), uiURL("pdh-tree.js"), "Alle Lagerorte", `data-wt-leaf="p1"`, "/inventory/p1"} {
		if !strings.Contains(out, want) {
			t.Errorf("Lagerseite mit Baum ohne %q", want)
		}
	}
	if i, j := strings.Index(out, `class="wt-tree"`), strings.Index(out, "/inventory/p1"); i < 0 || j < i {
		t.Error("Inhalt steht nicht hinter dem Baum")
	}
	// ohne Baum (z. B. eingebettet) und im klassischen Rahmen: kein Baum
	d.Stock.Tree = nil
	noTree := renderFrameForTest(t, "inventory", d)
	d.NewFrame, d.Stock.Tree = false, stockTreeRenderView()
	classic := renderFrameForTest(t, "inventory", d)
	for name, s := range map[string]string{"ohne Baum": noTree, "klassisch": classic} {
		for _, bad := range []string{`class="wt"`, `role="tree"`, uiURL("worktree.css"), uiURL("pdh-tree.js")} {
			if strings.Contains(s, bad) {
				t.Errorf("%s: enthält %q", name, bad)
			}
		}
		if !strings.Contains(s, "/inventory/p1") {
			t.Errorf("%s: Inhalt fehlt", name)
		}
	}
}

func TestWorkTreeTemplateDefaults(t *testing.T) {
	v := workTreeRenderView()
	v.Infra = "i1"
	out := renderWorkTreeOnly(t, v)
	for _, want := range []string{`<input type="hidden" name="tab" value="items">`, `<input type="hidden" name="chip" value="open">`,
		`<input type="hidden" name="infra" value="i1">`, `<i class="ti ti-sitemap" aria-hidden="true"></i><span class="wt-name"><span>Alle Anlagen</span>`,
		`<ul class="wt-root" role="tree" aria-label="Vorgänge">`, `<aside class="wt-tree" data-block="tree" aria-label="Störungen">`,
		`data-wt-filter=""`} {
		if !strings.Contains(out, want) {
			t.Errorf("Vorgabe ohne %q", want)
		}
	}
	for _, bad := range []string{"aria-multiselectable", "data-tree-", "tree-top", "tree-grip", "wt-note", `data-wt-filter="nodes"`} {
		if strings.Contains(out, bad) {
			t.Errorf("Vorgabe enthält %q", bad)
		}
	}

	// Lager: eigene Felder statt tab/chip/infra, eigene Wurzel, Filter auf Knoten, Notiz
	s := renderWorkTreeOnly(t, stockTreeRenderView())
	for _, want := range []string{`<input type="hidden" name="status" value="low"><input type="hidden" name="lagerort" value="r1">`,
		`<i class="ti ti-building-warehouse" aria-hidden="true"></i><span class="wt-name"><span>Alle Lagerorte</span>`,
		`<ul class="wt-root" role="tree" aria-label="Lager" aria-multiselectable="true">`, `data-wt-filter="nodes"`,
		`<span class="wt-lt">Kugellager</span> <span class="wt-l2"><small class="wt-note">A-1002</small> <small class="wt-qty">3 Stk</small> `, `action="/inventory"`} {
		if !strings.Contains(s, want) {
			t.Errorf("Lager-Baum ohne %q", want)
		}
	}
	for _, bad := range []string{`name="tab"`, `name="chip"`, `name="infra"`, "Alle Anlagen"} {
		if strings.Contains(s, bad) {
			t.Errorf("Lager-Baum enthält %q", bad)
		}
	}
	if strings.Count(s, "wt-note") != 1 {
		t.Error("Blatt ohne Notiz zeigt eine Notiz")
	}
}

func TestWorkTreeMovableMarkup(t *testing.T) {
	plain := renderWorkTreeOnly(t, stockTreeRenderView())
	if strings.Contains(plain, "data-tree-") || strings.Contains(plain, "tree-grip") {
		t.Error("Markup zum Ziehen ohne Movable")
	}
	v := stockTreeRenderView()
	v.MoveURL, v.TopDrop = "/storage/", true
	v.Nodes[0].Movable = true
	v.Nodes[0].Children[0].Movable, v.Nodes[0].Children[0].ParentID = true, "l1"
	out := renderWorkTreeOnly(t, v)
	for _, want := range []string{`<aside class="wt-tree" data-block="tree" aria-label="Ersatzteile" data-tree-move="/storage/">`,
		`<div class="tree-top" data-tree-top>`, "Hier ablegen: ganz oben",
		`data-wt-node="l1" data-tree-node="l1" data-tree-parent="" data-tree-name="Hauptlager" tabindex="-1">`,
		`data-wt-node="r1" data-tree-node="r1" data-tree-parent="l1" data-tree-name="Regal A" tabindex="-1">`,
		`<div class="wt-row" data-tree-row title="Hauptlager › Regal A">`} {
		if !strings.Contains(out, want) {
			t.Errorf("Markup zum Ziehen ohne %q", want)
		}
	}
	if n := strings.Count(out, `<button type="button" class="tree-grip" data-tree-grip tabindex="-1"`); n != 2 {
		t.Errorf("%d Griffe, erwartet 2", n)
	}
	// Griff vor dem Symbol des Knotens
	li := out[strings.Index(out, `data-tree-node="l1"`):]
	if g, i := strings.Index(li, "data-tree-grip"), strings.Index(li, `<i class="ti ti-building-warehouse"`); g < 0 || i < g {
		t.Error("Griff steht nicht vor dem Symbol")
	}
	// nur am Knoten mit Movable
	v.Nodes[0].Children[0].Movable = false
	if strings.Contains(renderWorkTreeOnly(t, v), `data-tree-node="r1"`) {
		t.Error("Knoten ohne Movable mit data-tree-node")
	}
	// leere MoveURL: kein data-tree-move
	v.MoveURL = ""
	if strings.Contains(renderWorkTreeOnly(t, v), "data-tree-move") {
		t.Error("data-tree-move ohne MoveURL")
	}
}

// Reiter der Lager-Detailvorlagen = partDetailTabs / storageNodeTabs (Gruppe „Reiter“).
func TestStockDetailTabsMatchTemplates(t *testing.T) {
	tabRe := regexp.MustCompile(`<a class="rec-tab" data-tab="([a-z]+)"[^>]*><i class="ti (ti-[a-z0-9-]+)"></i>\s*([^<{]+)`)
	block := func(page string) string {
		src, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", page+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		s := strings.ReplaceAll(string(src), "\r\n", "\n")
		i := strings.Index(s, `<div class="rec-tabs"`)
		if i < 0 {
			t.Fatalf("%s: .rec-tabs fehlt", page)
		}
		b := s[i:]
		return b[:strings.Index(b, "</div>")]
	}
	parse := func(page, b string) []workTab {
		var got []workTab
		for _, m := range tabRe.FindAllStringSubmatch(b, -1) {
			got = append(got, workTab{Key: m[1], Icon: m[2], Label: strings.TrimSpace(m[3])})
		}
		if n := strings.Count(b, "data-tab="); n != len(got) {
			t.Errorf("%s: %d Reiter, %d erkannt", page, n, len(got))
		}
		return got
	}
	pb := block("inventory_detail")
	if got, want := parse("inventory_detail", pb), partDetailTabs(true, true); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("inventory_detail: Reiter der Vorlage\n%v\npartDetailTabs\n%v", got, want)
	}
	for _, c := range []string{`{{if .CanEdit}}<a class="rec-tab" data-tab="master"`, `{{if .CanKanbanView}}<a class="rec-tab" data-tab="kanban"`} {
		if !strings.Contains(pb, c) {
			t.Errorf("inventory_detail: Bedingung %q fehlt – partDetailTabs prüfen", c)
		}
	}
	if n := len(partDetailTabs(false, false)); n != 7 {
		t.Errorf("partDetailTabs ohne Rechte: %d Reiter, erwartet 7", n)
	}
	sb := block("storage_detail")
	got := parse("storage_detail", sb)
	if want := storageNodeTabs(strings.Contains(sb, `data-tab="edit"`)); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("storage_detail: Reiter der Vorlage\n%v\nstorageNodeTabs\n%v", got, want)
	}
	if tabs := storageNodeTabs(true); tabs[len(tabs)-1].Key != "edit" || len(storageNodeTabs(false)) != len(tabs)-1 {
		t.Error("storageNodeTabs: „Bearbeiten“ nur im Baum-Modus")
	}
}

func TestAssembleTreeNoCounts(t *testing.T) {
	in := treeAssembleInput{Nodes: treeTestFlat(),
		Leaves: map[string][]treeLeaf{"f1": treeLeaves("p1")},
		None:   treeLeaves("p3"), NoneID: "none", NoneName: "Ohne Lagerort", NoCounts: true}
	nodes, none, _ := assembleTree(in)
	if none == nil || !none.NoCount {
		t.Errorf("Knoten „ohne“ ohne NoCount: %+v", none)
	}
	for _, id := range []string{"l1", "r1", "f1"} {
		if n := treeFind(nodes, id); n == nil || !n.NoCount {
			t.Errorf("%s ohne NoCount: %+v", id, n)
		}
	}
	in.NoCounts = false
	nodes, none, _ = assembleTree(in)
	if n := treeFind(nodes, "l1"); n == nil || n.NoCount || none == nil || none.NoCount {
		t.Error("ohne NoCounts darf kein Knoten NoCount tragen")
	}
}

func TestTreeTemplateNoCounts(t *testing.T) {
	v := workTreeRenderView()
	with := renderWorkTreeOnly(t, v)
	if !strings.Contains(with, `class="wt-n"`) {
		t.Fatal("Vorgabe zeigt keine Zahlen")
	}
	v.NoCounts = true
	var mark func(ns []treeNode)
	mark = func(ns []treeNode) {
		for i := range ns {
			ns[i].NoCount = true
			mark(ns[i].Children)
		}
	}
	mark(v.Nodes)
	if v.NoInfra != nil {
		v.NoInfra.NoCount = true
	}
	out := renderWorkTreeOnly(t, v)
	if strings.Contains(out, `class="wt-n"`) {
		t.Error("NoCounts: Zahl bleibt an Wurzel oder Knoten")
	}
}

func TestTreeFilterLocal(t *testing.T) {
	v := workTreeRenderView()
	v.FilterLocal = true
	if out := renderWorkTreeOnly(t, v); !strings.Contains(out, `data-wt-filter="local"`) {
		t.Error("FilterLocal ohne data-wt-filter=\"local\"")
	}
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"getAttribute('data-wt-filter') === 'local'", "var localOnly = ", "e.key === 'Enter' && localOnly) e.preventDefault()"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
}

func TestAssembleTreeCopiesTier(t *testing.T) {
	flat := treeTestFlat()
	flat[0].Tier, flat[1].Tier, flat[2].Tier = 1, 2, 0
	leaves := map[string][]treeLeaf{"f1": treeLeaves("p1"), "f2": treeLeaves("p2")}
	nodes, _, _ := assembleTree(treeAssembleInput{Nodes: flat, Leaves: leaves})
	for id, want := range map[string]int{"l1": 1, "r1": 2, "f1": 0} {
		if n := treeFind(nodes, id); n == nil || n.Tier != want {
			t.Errorf("%s: %+v, erwartet Tier %d", id, n, want)
		}
	}
	// Compress: Kette Lager › Regal ohne Blätter wird zusammengezogen; der verbleibende
	// Knoten behält seinen eigenen Wert.
	chain := []treeFlat{
		{ID: "a", Name: "A", Path: "A", Tier: 1},
		{ID: "b", ParentID: "a", Name: "B", Path: "A › B", Tier: 2},
	}
	nodes, _, _ = assembleTree(treeAssembleInput{Nodes: chain, Leaves: map[string][]treeLeaf{"b": treeLeaves("p1")}, Compress: true})
	if len(nodes) != 1 || nodes[0].ID != "b" || nodes[0].Tier != 2 || nodes[0].Name != "A › B" {
		t.Errorf("Compress: %+v, erwartet Knoten b mit Tier 2", nodes)
	}
}

// F9: ein Blatt ist nur mit zweiter Angabe zweizeilig.
func TestTreeLeafOneLineWithoutSecond(t *testing.T) {
	v := workTreeRenderView()
	v.Nodes = []treeNode{{ID: "n1", Name: "Halle", Path: "Halle", Level: 1, Open: true,
		Leaves: []treeLeaf{{ID: "x1", Title: "Nur Titel", URL: "/faults/x1", Icon: "ti-minus"}}}}
	v.NoInfra = nil
	out := renderWorkTreeOnly(t, v)
	if !strings.Contains(out, `data-wt-leaf="x1"`) {
		t.Fatal("Blatt fehlt")
	}
	for _, bad := range []string{"wt-two", "wt-l2"} {
		if strings.Contains(out, bad) {
			t.Errorf("einzeiliges Blatt enthält %q", bad)
		}
	}
	v.Nodes[0].Leaves[0].Qty = "3 Stk"
	if out := renderWorkTreeOnly(t, v); !strings.Contains(out, "wt-two") || !strings.Contains(out, "wt-l2") {
		t.Error("Blatt mit Menge ist nicht zweizeilig")
	}
}

func TestTreeNodeTierClass(t *testing.T) {
	v := workTreeRenderView()
	v.NoInfra = nil
	v.Nodes = []treeNode{{ID: "n1", Name: "Halle", Path: "Halle", Level: 1, Open: true, Tier: 1,
		Children: []treeNode{{ID: "n2", Name: "Anlage", Path: "Halle › Anlage", Level: 2, Open: true, Tier: 2,
			Children: []treeNode{{ID: "n3", Name: "Gerät", Path: "Halle › Anlage › Gerät", Level: 3}}}}}}
	out := renderWorkTreeOnly(t, v)
	for _, want := range []string{`class="wt-node wt-t1"`, `class="wt-node wt-t2"`, `class="wt-node" aria-level="3"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Baum ohne %q", want)
		}
	}
}

// Farben im Baum nur über Variablen (ergänzt TestColorLiteralsRatchet).
func TestTreeCSSOnlyTokens(t *testing.T) {
	css := uiFile(t, "worktree.css")
	lit := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(`)
	if m := lit.FindString(css); m != "" {
		t.Errorf("worktree.css enthält den festen Farbwert %q", m)
	}
}
