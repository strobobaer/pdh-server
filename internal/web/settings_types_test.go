package web

import (
	"strings"
	"testing"
)

// Baum und Detail Paket 3a, Aufgabe 2: Baustein ohne Zahlen, Symbol am Blatt, Filter nur im
// Baum und die Einstellungen als dritter Anbieter des Baums.

func noCountTreeInput(noCounts bool) treeAssembleInput {
	return treeAssembleInput{
		Nodes:    treeTestFlat(),
		Leaves:   map[string][]treeLeaf{"f1": treeLeaves("p1"), "f2": treeLeaves("p2")},
		None:     treeLeaves("p9"),
		NoneID:   "none",
		NoneName: "Ohne Lagerort",
		NoCounts: noCounts,
	}
}

func collectNoCount(nodes []treeNode, out *[]bool) {
	for _, n := range nodes {
		*out = append(*out, n.NoCount)
		collectNoCount(n.Children, out)
	}
}

func TestAssembleTreeNoCountsDefault(t *testing.T) {
	nodes, none, _ := assembleTree(noCountTreeInput(false))
	var flags []bool
	collectNoCount(nodes, &flags)
	if none != nil {
		flags = append(flags, none.NoCount)
	}
	if len(flags) < 4 {
		t.Fatalf("zu wenige Knoten: %d", len(flags))
	}
	for _, f := range flags {
		if f {
			t.Fatal("ohne NoCounts darf kein Knoten NoCount tragen")
		}
	}

	nodes, none, _ = assembleTree(noCountTreeInput(true))
	flags = flags[:0]
	collectNoCount(nodes, &flags)
	if none == nil {
		t.Fatal("Knoten „ohne …“ fehlt")
	}
	flags = append(flags, none.NoCount)
	if len(flags) < 5 {
		t.Fatalf("zu wenige Knoten: %d", len(flags))
	}
	for _, f := range flags {
		if !f {
			t.Fatal("mit NoCounts muss jeder Knoten NoCount tragen (auch Kinder und „ohne …“)")
		}
	}
}

func TestWorkTreeTemplateSettingsMarks(t *testing.T) {
	v := workTreeRenderView()
	plain := renderWorkTreeOnly(t, v)
	for _, want := range []string{`data-wt-filter=""`, `class="wt-n"`} {
		if !strings.Contains(plain, want) {
			t.Errorf("Vorgabe ohne %q", want)
		}
	}
	if strings.Contains(plain, `data-wt-filter="local"`) {
		t.Error("Vorgabe enthält Filter local")
	}

	s := workTreeRenderView()
	s.NoCounts, s.FilterLocal, s.NoInfra = true, true, nil
	s.Nodes = []treeNode{{ID: "g1", Name: "Mail", Path: "Mail", Level: 1, Count: 1, Open: true, NoCount: true,
		Leaves: []treeLeaf{{ID: "mail", Title: "E-Mail", URL: "/core/settings?section=mail", Icon: "ti-mail"}}}}
	out := renderWorkTreeOnly(t, s)
	if strings.Contains(out, `class="wt-n"`) {
		t.Error("Zahlen trotz NoCounts")
	}
	if !strings.Contains(out, `data-wt-filter="local"`) {
		t.Error(`data-wt-filter="local" fehlt`)
	}
	if !strings.Contains(out, `<i class="ti ti-mail `) {
		t.Error("Blatt-Symbol fehlt")
	}
}

func TestSideTreeSettings(t *testing.T) {
	v := treeView{Kind: "settings"}
	b := BaseData{Settings: &settingsFrame{Tree: &v}}
	if b.SideTree() != &v {
		t.Error("Einstellungs-Baum nicht geliefert")
	}
	w := &treeView{Kind: "fault"}
	b.Work = &workFrame{Kind: workKinds["fault"], Tree: w}
	if b.SideTree() != w {
		t.Error("Work hat keinen Vorrang")
	}
	b.Work = nil
	b.Stock = &stockFrame{Page: "parts", Tree: &treeView{Kind: "lager"}}
	if b.SideTree() != b.Stock.Tree {
		t.Error("Stock hat keinen Vorrang vor Settings")
	}
	b.Stock = nil
	b.Settings = &settingsFrame{}
	if b.SideTree() != nil {
		t.Error("Settings ohne Baum liefert einen Baum")
	}
}

func TestTreeScriptLocalFilter(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	if !strings.Contains(js, "=== 'local'") {
		t.Error("Filter local fehlt im Skript")
	}
	if !strings.Contains(js, "localOnly") || !strings.Contains(js, "e.key === 'Enter' && localOnly") {
		t.Error("Enter wird bei local nicht abgefangen")
	}
}
