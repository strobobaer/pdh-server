package web

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Projektmodus B1, Aufgabe 6: Anlagen im Bau im Baum, in der Anlagen-Auswahl und in Strg+K.
// Nicht-Mitglieder sehen den obersten Knoten im Bau ausgegraut mit Schild „Im Bau“, ohne
// Verweis und ohne Unteranlagen; Mitglieder sehen alles mit Schild.

// constructionTestTree: Halle › Linie 4 (neu) (im Bau, oberster Knoten) › Presse.
func constructionTestTree() []InfraNodeView {
	return []InfraNodeView{{ID: "halle", Name: "Halle", Type: "building", Location: "Ost", Children: []InfraNodeView{
		{ID: "linie", ParentID: "halle", Name: "Linie 4 (neu)", Type: "line", TypeLabel: "Linie", Location: "Nord",
			SerialNo: "SN-1", Manufacturer: "Acme", Description: "geheim", Children: []InfraNodeView{
				{ID: "presse", ParentID: "linie", Name: "Presse", Type: "plant"}}},
	}}}
}

func constructionTestSight(member bool) constructionSight {
	cs := constructionSight{Blocked: map[string]bool{}, Member: map[string]bool{}, Open: map[string]bool{},
		Root: map[string]string{"linie": "linie", "presse": "linie"}}
	for _, id := range []string{"linie", "presse"} {
		if member {
			cs.Member[id] = true
		} else {
			cs.Blocked[id] = true
		}
	}
	return cs
}

func TestMarkConstruction(t *testing.T) {
	project := func(id string) (string, int) {
		if id == "linie" || id == "presse" {
			return "Neubau Linie 4", 3
		}
		return "", 0
	}
	in := constructionTestTree()

	// Nicht-Mitglied: Linie bleibt als gesperrter Knoten ohne Unteranlagen und ohne Angaben
	out := markConstruction(in, constructionTestSight(false), project)
	if len(out) != 1 || out[0].ID != "halle" || out[0].Construction || out[0].Locked {
		t.Fatalf("Halle: %+v", out)
	}
	if len(out[0].Children) != 1 {
		t.Fatalf("Halle hat %d Kinder, erwartet 1 (Linie)", len(out[0].Children))
	}
	l := out[0].Children[0]
	if l.ID != "linie" || !l.Locked || !l.Construction || l.Name != "Linie 4 (neu)" {
		t.Errorf("Linie: %+v", l)
	}
	if len(l.Children) != 0 || l.Location != "" || l.SerialNo != "" || l.Manufacturer != "" || l.Description != "" {
		t.Errorf("Linie gesperrt, aber mit Unteranlagen oder Angaben: %+v", l)
	}
	if out[0].Location != "Ost" {
		t.Errorf("Halle verliert Angaben: %+v", out[0])
	}
	if in[0].Children[0].Location != "Nord" || len(in[0].Children[0].Children) != 1 {
		t.Error("markConstruction verändert die Eingabe")
	}

	// Mitglied: alles da, mit Kennzeichen, Projekt und Mitgliederzahl
	out = markConstruction(in, constructionTestSight(true), project)
	l = out[0].Children[0]
	if !l.Construction || l.Locked || l.ConstructionProject != "Neubau Linie 4" || l.ConstructionMembers != 3 || l.Location != "Nord" {
		t.Errorf("Linie (Mitglied): %+v", l)
	}
	if len(l.Children) != 1 || l.Children[0].ID != "presse" || !l.Children[0].Construction || l.Children[0].Locked {
		t.Errorf("Presse (Mitglied): %+v", l.Children)
	}
	if out[0].Construction {
		t.Error("Halle als im Bau gekennzeichnet")
	}

	// Stand nicht ladbar: alles gesperrt – nur die obersten Knoten bleiben, ausgegraut
	out = markConstruction(in, constructionSight{Broken: true}, project)
	if len(out) != 1 || !out[0].Locked || len(out[0].Children) != 0 {
		t.Errorf("Fehlerfall: %+v", out)
	}

	// ohne Anlagen im Bau: unverändert
	out = markConstruction(in, constructionSight{}, nil)
	if len(out[0].Children) != 1 || len(out[0].Children[0].Children) != 1 || out[0].Children[0].Construction {
		t.Errorf("ohne Bau: %+v", out)
	}
}

// infraTreeRawAllowed: Dateien, die den rohen Anlagenbaum (ohne Bau-Sperre) lesen dürfen (Grund).
var infraTreeRawAllowed = map[string]string{
	"infra_web.go":             "Definition von infraTreeRaw",
	"construction_tree.go":     "infraTreeFor selbst (roh laden, dann markConstruction)",
	"plant_watch.go":           "Schnellübersicht: B2 (Festlegung 10, construction_allow.txt)",
	"plant_watch_handshake.go": "Schnellübersicht: B2 (Festlegung 10) – Handshake-Zähler der Schnellübersicht",
}

// TestInfraTreeRawCallers: der rohe Anlagenbaum (ohne Bau-Sperre) nur in den Dateien aus
// infraTreeRawAllowed (in infra_web.go nur die Definition); die Seiten der Listen und Bäume nehmen
// infraTreeFor. infraTreeViews gibt es nicht mehr.
func TestInfraTreeRawCallers(t *testing.T) {
	if !constructionAllowFiles(t)["plant_watch.go"] {
		t.Error("construction_allow.txt: Schnellübersicht (plant_watch.go, B2) fehlt")
	}
	for f, why := range infraTreeRawAllowed {
		if strings.TrimSpace(why) == "" {
			t.Errorf("%s: ohne Grund", f)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if strings.Contains(src, "infraTree"+"Views(") {
			t.Errorf("%s: infraTreeViews gibt es nicht mehr – infraTreeFor (Seiten) bzw. infraTreeRaw (Hintergrund)", f)
		}
		if strings.HasSuffix(f, "_test.go") || !strings.Contains(src, "infraTreeRaw(") {
			continue
		}
		if _, ok := infraTreeRawAllowed[f]; !ok {
			t.Errorf("%s: infraTreeRaw außerhalb der Ausnahmen – infraTreeFor(r) nehmen", f)
		}
		if f == "infra_web.go" && strings.Count(src, "infraTreeRaw(") != 1 {
			t.Error("infra_web.go: infraTreeRaw außer in der Definition benutzt – infraTreeFor(r) nehmen")
		}
	}
	for _, f := range []string{"stock_movements_list.go", "time_list.go", "work_board.go", "work_frame.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "infraTreeFor(") {
			t.Errorf("%s: Anlagenbaum nicht über infraTreeFor", f)
		}
	}
}

// constructionAllowFiles: Dateinamen der Ausnahmeliste (testdata/construction_allow.txt).
func constructionAllowFiles(t *testing.T) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "construction_allow.txt"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out[strings.SplitN(line, "\t", 2)[0]] = true
	}
	return out
}

func TestConstructionTreeRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	c, err := tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "infrastructure.gohtml")); err != nil {
		t.Fatal(err)
	}
	exec := func(name string, data any) string {
		t.Helper()
		var buf bytes.Buffer
		if err := c.ExecuteTemplate(&buf, name, data); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return buf.String()
	}
	const label = `aria-label="Linie 4 (neu) – im Bau, kein Zugang"`
	locked := markConstruction(constructionTestTree(), constructionTestSight(false), nil)
	member := markConstruction(constructionTestTree(), constructionTestSight(true), func(string) (string, int) { return "Neubau", 2 })

	// Infrastruktur-Baum (klassisch)
	html := exec("infra_node", locked[0])
	for _, want := range []string{"infra-locked", "Im Bau", label, "data-tree-locked"} {
		if !strings.Contains(html, want) {
			t.Errorf("infra_node gesperrt: %q fehlt", want)
		}
	}
	for _, bad := range []string{`/infrastructure/linie`, "Presse", "Nord", `data-tree-node="linie"` + ` data-tree-parent="halle" data-tree-name="Linie 4 (neu)" style`} {
		if strings.Contains(html, bad) {
			t.Errorf("infra_node gesperrt: enthält %q", bad)
		}
	}
	if regexp.MustCompile(`(?s)data-tree-locked[^>]*>.{0,400}data-tree-grip`).MatchString(html) {
		t.Error("infra_node gesperrt: Griff zum Ziehen am gesperrten Knoten")
	}
	html = exec("infra_node", member[0])
	if !strings.Contains(html, "im-bau-member") || !strings.Contains(html, "/infrastructure/presse") || strings.Contains(html, "infra-locked") {
		t.Error("infra_node Mitglied: Schild fehlt, Presse fehlt oder ausgegraut")
	}

	// Vorgangsbaum (neuer Rahmen): ohne Verweis, ohne Zahl, ohne Griff
	nodes, _, _ := assembleTree(treeAssembleInput{Nodes: []treeFlat{
		{ID: "halle", Name: "Halle"},
		{ID: "linie", ParentID: "halle", Name: "Linie 4 (neu)", Locked: true, Construction: true},
	}, KeepEmpty: true, Movable: true, NodeURL: func(id string) string { return "/infrastructure/" + id }})
	if len(nodes) != 1 || len(nodes[0].Children) != 1 {
		t.Fatalf("Baum: %+v", nodes)
	}
	ln := nodes[0].Children[0]
	if !ln.Locked || ln.URL != "" || ln.Movable || ln.Open || ln.Count != 0 {
		t.Errorf("Knoten gesperrt: %+v", ln)
	}
	html = exec("work-tree-node", ln)
	for _, want := range []string{"infra-locked", "Im Bau", label, "data-tree-locked"} {
		if !strings.Contains(html, want) {
			t.Errorf("work-tree-node gesperrt: %q fehlt", want)
		}
	}
	// data-tree-node bleibt (0.82.156): sonst nähme pdh-tree-drag.js den Elternknoten als Ziel
	if !strings.Contains(html, `data-tree-node="linie"`) {
		t.Error("work-tree-node gesperrt: Knoten für die Zielprüfung fehlt")
	}
	for _, bad := range []string{"/infrastructure/linie", `class="wt-n"`, "data-tree-grip"} {
		if strings.Contains(html, bad) {
			t.Errorf("work-tree-node gesperrt: enthält %q", bad)
		}
	}
	mn, _, _ := assembleTree(treeAssembleInput{Nodes: []treeFlat{{ID: "linie", Name: "Linie 4 (neu)", Construction: true}}, KeepEmpty: true})
	if html = exec("work-tree-node", mn[0]); !strings.Contains(html, "im-bau-member") {
		t.Error("work-tree-node Mitglied: Schild fehlt")
	}
	// Vorgangsbaum übernimmt Locked und Construction aus dem Anlagenbaum
	wv := buildWorkTree(workTreeInput{Nodes: locked, Sel: workSel{ID: "x", InfraID: "linie"}})
	var found bool
	var walk func([]treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			if strings.HasSuffix(n.Name, "Linie 4 (neu)") {
				found = n.Locked
			}
			walk(n.Children)
		}
	}
	walk(wv.Nodes)
	if !found {
		t.Errorf("buildWorkTree: Linie nicht gesperrt: %+v", wv.Nodes)
	}

	// ganze Seite: gültige Skripte
	page := renderPage(t, tmpl, "infrastructure", InfraPageData{Tree: locked, AllNodes: flattenNodes(locked, "", "")})
	checkScripts(t, "infrastructure", page)

	// Skripte: Auswahl und Ziehen kennen gesperrte Knoten; Text über pdh-boot
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	app := read("web/static/ui/pdh-app.js")
	for _, want := range []string{"n.locked", `aria-disabled="true"`, "infra-locked", "im-bau-badge", "under_construction"} {
		if !strings.Contains(app, want) {
			t.Errorf("pdh-app.js (Anlagen-Auswahl): %q fehlt", want)
		}
	}
	if !strings.Contains(read("web/static/ui/pdh-tree-drag.js"), "data-tree-locked") {
		t.Error("pdh-tree-drag.js: gesperrte Knoten sind Ziel beim Ziehen")
	}
	if !strings.Contains(read("web/static/ui/pdh-frame.js"), "im-bau-badge") {
		t.Error("pdh-frame.js: Strg+K ohne Schild „Im Bau“")
	}
	if !strings.Contains(read("web/templates/widgets/frame_shared.gohtml"), `"Im Bau" (t "Im Bau")`) {
		t.Error("pdh-boot: Text „Im Bau“ fehlt")
	}
	css := read("web/static/ui/pdh.css")
	for _, cls := range []string{".infra-locked", ".im-bau-badge", ".im-bau-member", ".im-bau-watermark"} {
		if !strings.Contains(css, cls) {
			t.Errorf("pdh.css: %s fehlt", cls)
		}
	}
}

// TestInfraAPITreeWired: der Anlagenbaum der Schnittstelle läuft über InfraAPITree (GuardAPI).
func TestInfraAPITreeWired(t *testing.T) {
	b, err := os.ReadFile("api_guard.go")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`i\.TreeFor\s*=\s*h\.InfraAPITree`).Match(b) {
		t.Error("GuardAPI: i.TreeFor = h.InfraAPITree fehlt")
	}
}

// Strg+K: eine Anlage im Bau trägt das Schild „Im Bau“ (gesperrt: zur Hinweisseite).
func TestPaletteConstructionItems(t *testing.T) {
	b := &BaseData{Page: "dashboard", CanViewInfra: true, navCan: func(string) bool { return false }}
	items := paletteItems(b, buildAreas(b, uiAreaPrefs{}), "linie", []paletteAsset{
		{ID: "l1", Name: "Linie 4 (neu)", Construction: true, Locked: true},
		{ID: "l2", Name: "Linie 5", Construction: true},
		{ID: "l3", Name: "Linie 6"},
	})
	got := map[string]paletteItem{}
	for _, it := range items {
		if it.Kind == "asset" {
			got[it.Label] = it
		}
	}
	if it := got["Linie 4 (neu)"]; it.Badge != "Im Bau" || !it.Locked || it.Href != "/infrastructure/l1" {
		t.Errorf("gesperrt: %+v", it)
	}
	if it := got["Linie 5"]; it.Badge != "Im Bau" || it.Locked {
		t.Errorf("Mitglied: %+v", it)
	}
	if it := got["Linie 6"]; it.Badge != "" || it.Locked {
		t.Errorf("ohne Bau: %+v", it)
	}
}
