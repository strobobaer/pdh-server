package web

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Baum und Detail (0.82.98): Rahmen-Layout und Baum-Oberfläche (frame.gohtml,
// widgets/work_tree.gohtml, worktree.css, pdh-tree.js).

// workTreeRenderView: Baum mit zwei Ebenen, gewähltem Blatt, Grenze und „Ohne Anlage“.
func workTreeRenderView() *workTreeView {
	return &workTreeView{Kind: "fault", Base: "/faults", Plural: "Störungen", Mode: workTreeModeFull, View: "detail",
		Chip: "open", Selected: "f1", ListURL: "/faults?tab=items&chip=open", BackURL: "/faults?tab=items&chip=open&infra=i1",
		Summary: "3 offen", Total: 3,
		Chips: []workChip{{Key: "open", Label: "Alle offenen", Count: 3, URL: "/faults?tab=items&chip=open", Active: true},
			{Key: "mine", Label: "Meine", Count: 0, URL: "/faults?tab=items&chip=mine"}},
		Nodes: []workTreeNode{{ID: "h1", Name: "Halle", Path: "Halle", Icon: "ti-building", URL: "/faults?tab=items&chip=open&infra=h1",
			Level: 1, Count: 2, Open: true,
			Children: []workTreeNode{{ID: "i1", Name: "Presse 3", Path: "Halle › Presse 3", Icon: "ti-building-factory-2",
				URL: "/faults?tab=items&chip=open&infra=i1", Level: 2, Count: 2, Open: true, More: 4, MoreURL: "/faults?tab=items&chip=open&infra=i1",
				Leaves: []workTreeLeaf{
					{ID: "f1", Title: "Presse steht", URL: "/faults/f1?chip=open", Icon: "ti-alert-triangle", IconTone: "err", IconLabel: "Priorität: Hoch", StatusLabel: "In Bearbeitung", StatusTone: "accent", Active: true},
					{ID: "f2", Title: "Öl tropft", URL: "/faults/f2?chip=open", Icon: "ti-minus", IconTone: "warn", IconLabel: "Priorität: Mittel", StatusLabel: "Offen", Overdue: true},
				}},
				{ID: "i2", Name: "Leere Linie", Path: "Halle › Leere Linie", Level: 2, URL: "/faults?tab=items&infra=i2"}},
		}},
		NoInfra: &workTreeNode{ID: workTreeNoInfraID, Name: "Ohne Anlage", Path: "Ohne Anlage", Icon: "ti-building-off", Level: 1, Count: 1, Open: true,
			Leaves: []workTreeLeaf{{ID: "f3", Title: "Ohne Ort", URL: "/faults/f3?chip=open", StatusLabel: "Offen"}}},
	}
}

func workTreeFaultPage(newFrame bool, tree *workTreeView) FaultDetailData {
	d := FaultDetailData{Fault: FaultDetailView{ID: "f1", Title: "Presse steht", Status: "in_progress", StatusLabel: "In Bearbeitung",
		StatusClass: "b-blue", Severity: "high", SeverityClass: "b-red", InfraID: "i1", InfraName: "Presse 3"},
		Users: []UserOption{{ID: "u1", Name: "Tim Technik"}}}
	d.Title = "Presse steht"
	d.Look = d.Brand.DefaultLook()
	d.NewFrame = newFrame
	d.Work = &workFrame{Kind: workKinds["fault"], Tree: tree}
	return d
}

// renderWorkTreeOnly: nur der Baum (Vorlage work-tree).
func renderWorkTreeOnly(t *testing.T, v *workTreeView) string {
	t.Helper()
	var buf bytes.Buffer
	if err := loadTestTemplates(t).ExecuteTemplate(&buf, "work-tree", v); err != nil {
		t.Fatalf("work-tree: %v", err)
	}
	return buf.String()
}

func TestFrameRendersWorkTree(t *testing.T) {
	out := renderFrameForTest(t, "fault_detail", workTreeFaultPage(true, workTreeRenderView()))
	for _, want := range []string{`<div class="wt" data-wt-kind="fault" data-wt-view="detail">`, `role="tree"`,
		`class="wt-tree" data-block="tree"`, `class="wt-main" data-block="detail"`, `data-wt-grip role="separator"`,
		`aria-selected="true" data-wt-leaf="f1"`, `aria-selected="false" data-wt-leaf="f2"`,
		`class="wt-back" href="/faults?tab=items&amp;chip=open&amp;infra=i1"`, `data-wt-collapse`,
		uiURL("worktree.css"), uiURL("pdh-tree.js"), "Presse steht", `class="rec-tabs`} {
		if !strings.Contains(out, want) {
			t.Errorf("Detailseite mit Baum ohne %q", want)
		}
	}
	// Der Inhalt steht in der Mitte, der Baum davor.
	if i, j := strings.Index(out, `class="wt-tree"`), strings.Index(out, `class="wt-main"`); i < 0 || j < i {
		t.Error("Baum steht nicht vor der Mitte")
	}
	if strings.Index(out, uiURL("pdh-tree.js")) < strings.Index(out, uiURL("pdh-frame.js")) {
		t.Error("pdh-tree.js muss nach pdh-frame.js kommen")
	}
	// Liste am Handy: Baum-Ansicht ohne „Zurück“
	v := workTreeRenderView()
	v.View, v.Selected = "tree", ""
	if list := renderFrameForTest(t, "fault_detail", workTreeFaultPage(true, v)); strings.Contains(list, `class="wt-back"`) ||
		!strings.Contains(list, `data-wt-view="tree"`) {
		t.Error("Baum-Ansicht zeigt „Zurück“ oder falsche Ansicht")
	}
}

func TestFrameNoTreeWithoutWork(t *testing.T) {
	cases := map[string]string{
		"server_config neu": renderFrameForTest(t, "server_config", frameTestData(true)),
		"Detail ohne Baum":  renderFrameForTest(t, "fault_detail", workTreeFaultPage(true, nil)), // z. B. eingebettet (?embed=1)
		"Detail klassisch":  renderFrameForTest(t, "fault_detail", workTreeFaultPage(false, workTreeRenderView())),
	}
	for name, out := range cases {
		for _, bad := range []string{`class="wt"`, `role="tree"`, uiURL("worktree.css"), uiURL("pdh-tree.js"), `data-wt-grip`} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: enthält %q", name, bad)
			}
		}
	}
	if !strings.Contains(cases["Detail ohne Baum"], "Presse steht") {
		t.Error("Detail ohne Baum zeigt den Inhalt nicht")
	}
}

var (
	treeitemRe = regexp.MustCompile(`<li role="treeitem"[^>]*>`)
	ariaLvlRe  = regexp.MustCompile(`aria-level="(\d+)"`)
)

func TestWorkTreeTemplateAria(t *testing.T) {
	out := renderWorkTreeOnly(t, workTreeRenderView())
	for _, want := range []string{`<aside class="wt-tree" data-block="tree" aria-label="Störungen">`, `<ul class="wt-root" role="tree"`,
		`role="group"`, `aria-level="1"`, `aria-level="2"`, `aria-expanded="true"`, `data-wt-node="h1"`, `data-wt-node="i1"`,
		`data-wt-node="none"`, `data-wt-toggle`, `data-wt-chip`, `data-wt-filter`, `class="wt-more"`, "weitere 4 in der Liste",
		`<option value="/faults?tab=items&amp;chip=open" selected>Alle offenen (3)</option>`, "Alle Anlagen", "3 offen",
		`<input type="hidden" name="tab" value="items">`, `<input type="hidden" name="chip" value="open">`, `action="/faults"`,
		`<i class="ti ti-alert-triangle wt-ic tone-err" aria-hidden="true"></i><span class="sr-only">Priorität: Hoch. </span>`,
		`wt-lt wt-late`, `<span class="wt-pill tone-accent">In Bearbeitung</span>`} {
		if !strings.Contains(out, want) {
			t.Errorf("Baum ohne %q", want)
		}
	}
	items := treeitemRe.FindAllString(out, -1)
	if len(items) < 8 {
		t.Fatalf("zu wenige Einträge: %d", len(items))
	}
	zero := 0
	for _, it := range items {
		if strings.Contains(it, `tabindex="0"`) {
			zero++
		} else if !strings.Contains(it, `tabindex="-1"`) {
			t.Errorf("Eintrag ohne tabindex: %s", it)
		}
		if !strings.Contains(it, "aria-selected=") && !strings.Contains(it, `class="wt-more"`) {
			t.Errorf("Eintrag ohne aria-selected: %s", it)
		}
	}
	if zero != 1 {
		t.Errorf("genau ein Eintrag mit tabindex=0 erwartet, %d", zero)
	}
	// Knoten ohne Inhalt: kein aria-expanded, keine Gruppe
	if m := regexp.MustCompile(`<li role="treeitem"[^>]*data-wt-node="i2"[^>]*>`).FindString(out); m == "" || strings.Contains(m, "aria-expanded") {
		t.Errorf("leerer Knoten falsch: %q", m)
	}
	for _, m := range ariaLvlRe.FindAllStringSubmatch(out, -1) {
		if m[1] == "0" {
			t.Error("aria-level 0")
		}
	}
	// Verweise im Baum nicht einzeln per Tab erreichbar (eine Tab-Stelle, Pfeiltasten)
	for _, a := range regexp.MustCompile(`<a class="wt-(?:row|name)"[^>]*>`).FindAllString(out, -1) {
		if !strings.Contains(a, `tabindex="-1"`) {
			t.Errorf("Verweis im Baum mit eigener Tab-Stelle: %s", a)
		}
	}
	// Gewählter Knoten (Liste einer Anlage): markiert, „Alle Anlagen“ nicht
	v := workTreeRenderView()
	v.Selected, v.Infra = "", "i1"
	v.Nodes[0].Children[0].Active = true
	v.Nodes[0].Children[0].Leaves[0].Active = false
	sel := renderWorkTreeOnly(t, v)
	if !regexp.MustCompile(`class="wt-node on"[^>]*aria-selected="true" data-wt-node="i1"`).MatchString(sel) ||
		!strings.Contains(sel, `aria-selected="false" data-wt-node="all"`) || !strings.Contains(sel, `<input type="hidden" name="infra" value="i1">`) {
		t.Error("gewählte Anlage nicht markiert")
	}
	all := workTreeRenderView()
	all.Selected = ""
	if !strings.Contains(renderWorkTreeOnly(t, all), `aria-selected="true" data-wt-node="all"`) {
		t.Error("ohne Auswahl ist „Alle Anlagen“ nicht markiert")
	}
	// Hinweis zum gewählten Vorgang ohne Blatt
	h := workTreeRenderView()
	h.SelHint = "Abgeschlossener Vorgang – nicht in der Liste der offenen"
	if !strings.Contains(renderWorkTreeOnly(t, h), `<p class="wt-hint" role="status">Abgeschlossener Vorgang`) {
		t.Error("SelHint fehlt")
	}
	// Rüstzeiten: ohne Priorität kein Symbol vor dem Titel (hier: Blatt ohne Symbol)
	s := workTreeRenderView()
	s.Nodes[0].Children[0].Leaves = []workTreeLeaf{{ID: "s1", Title: "RZ-0001 · Formatwechsel", URL: "/setup/s1"}}
	if strings.Contains(renderWorkTreeOnly(t, s), `wt-ic`) {
		t.Error("Blatt ohne Symbol zeigt ein Symbol")
	}
}

func TestWorkTreeNoHeading(t *testing.T) {
	out := renderWorkTreeOnly(t, workTreeRenderView())
	for _, h := range []string{"<h1", "<h2", "<h3", "<h4"} {
		if strings.Contains(out, h) {
			t.Errorf("Baum enthält eine Überschrift (%s)", h)
		}
	}
}

func TestWorkTreeLeafLinksEscaped(t *testing.T) {
	q := `a&b"c<x>`
	v := workTreeRenderView()
	v.Q = q
	v.Nodes[0].Children[0].Leaves[0].URL = "/faults/f1?" + url.Values{"chip": {"open"}, "q": {q}}.Encode()
	v.Nodes[0].Children[0].Leaves[0].Title = `<b>fett</b>`
	out := renderWorkTreeOnly(t, v)
	if !strings.Contains(out, `href="/faults/f1?chip=open&amp;q=a%26b%22c%3Cx%3E"`) {
		t.Errorf("Blatt-Verweis nicht kodiert: %s", regexp.MustCompile(`href="/faults/f1[^"]*"`).FindString(out))
	}
	if !strings.Contains(out, `value="a&amp;b&#34;c&lt;x&gt;"`) {
		t.Error("Suchtext im Feld nicht kodiert")
	}
	if strings.Contains(out, "<b>fett</b>") || !strings.Contains(out, "&lt;b&gt;fett&lt;/b&gt;") {
		t.Error("Titel im Baum nicht kodiert")
	}
}

func TestTreeJSKeys(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"'ArrowUp'", "'ArrowDown'", "'ArrowLeft'", "'ArrowRight'", "'Home'", "'End'", "'Enter'",
		"sessionStorage", "localStorage", "'_at'", "'_scroll'", "'pdh_wt_w'", "'pdh_wt_collapsed'", "'pdh:rectab'",
		"window.recTab", "pdhEdit.guard", "data-wt-chip", "data-wt-filter", "data-wt-grip", "data-wt-collapse",
		".rec-tabs", "wt-tabsel", "T('Reiter')", "MIN_W = 240, MAX_W = 480", "try {"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
	// Auswahl „Reiter“ nur aus der Reiterleiste (.rec-tab[data-tab] steht auch an Verweisen im Inhalt)
	if strings.Contains(js, "querySelectorAll('.rec-tab") {
		t.Error("pdh-tree.js sammelt Reiter außerhalb der Reiterleiste")
	}
}

func TestWorktreeCSSTokensOnly(t *testing.T) {
	css := uiFile(t, "worktree.css")
	if m := colorLiteralRe.FindAllString(css, -1); len(m) > 0 {
		t.Errorf("feste Farbwerte in worktree.css: %v", m)
	}
	for _, want := range []string{"@media (max-width:760px)", "@media (min-width:761px) and (max-width:1100px)",
		"html.pdh-embedded .wt-tree", "html.pdh-embedded .wt{display:block", ".frame-main .main:has(> .wt){overflow:hidden;padding:0",
		"var(--wt-w,300px)", "240px", "480px", `"tree grip main"`, ".wt-main .rec-tabs{display:none}", ".wt .wa-split{display:block}",
		".wt .wa-tree,.wt .wa-peek,.wt .kvp-chips{display:none}", `[data-wt-view="tree"] .wt-main`, `[data-wt-view="list"] .wt-tree`,
		`[data-wt-view="detail"] .wt-tree`, ".wt.wt-collapsed", "@media print", "@media (pointer:coarse)", "var(--accent)",
		// Lager (Paket 2 Material): Notiz am Blatt, Griff in der Zeile (44 px bei Berührung), Ziel „ganz oben“ im Baum
		".wt-note{flex:0 1 auto;min-width:0;overflow:hidden", "color:var(--muted)", ".wt-l2{", ".wt-pill{", ".wt-pill.tone-ok{", ".wt-row.wt-two{min-height:40px", ".wt-lt.wt-late{color:var(--err)}", ".wt-tree .tree-grip{", "@media (pointer:coarse){.wt-tree .tree-grip{width:44px;height:44px",
		".wt-tree .tree-top{position:sticky"} {
		if !strings.Contains(css, want) {
			t.Errorf("worktree.css ohne %q", want)
		}
	}
	// Titel vor Notiz: die Notiz darf nicht mehr starr breit sein, Vorgangsblätter (ohne Notiz) unverändert
	if strings.Contains(css, ".wt-note{flex:none") || !strings.Contains(css, ".wt-lt{flex:1;min-width:0}") {
		t.Error("worktree.css: Notiz am Blatt verdrängt den Titel oder Vorgangsblätter geändert")
	}
	for _, old := range []string{".wt-leaf .act-dot", ".wt-leaf .badge", ".wt-row:has(> .wt-note)", "max-width:40%"} {
		if strings.Contains(css, old) {
			t.Errorf("worktree.css enthält noch die alte Regel %q", old)
		}
	}
	// Schriftgrößen und Ecken nur aus tokens.css
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`font-size:[^;}]*`), regexp.MustCompile(`border-radius:[^;}]*`)} {
		for _, m := range re.FindAllString(css, -1) {
			if !strings.Contains(m, "var(--") {
				t.Errorf("worktree.css: %q nicht aus tokens.css", m)
			}
		}
	}
}

// W1 (Prüfung 1.1–1.4): der unsichtbare Prioritätstext steht mit Trenner vor dem Titel –
// Vorleser und der Filter im Baum (textContent) sehen Priorität und Titel getrennt.
func TestWorkTreeLeafNameSeparated(t *testing.T) {
	out := renderWorkTreeOnly(t, workTreeRenderView())
	m := regexp.MustCompile(`(?s)<a class="wt-row[^"]*"[^>]*href="/faults/f1[^"]*"[^>]*>(.*?)</a>`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal("Blatt f1 nicht gefunden")
	}
	text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(m[1], "")
	if strings.Contains(strings.ToLower(text), "hochpresse") {
		t.Errorf("Priorität und Titel ohne Trenner: %q", text)
	}
	if !strings.Contains(text, "Priorität: Hoch. Presse steht") {
		t.Errorf("Name des Verweises: %q", text)
	}
}

// Aufgabe 1.7: Kopf des Baums – „Alle aufklappen“ und „Alle zuklappen“ (nur Symbol).
func TestTreeHeadExpandCollapse(t *testing.T) {
	out := renderWorkTreeOnly(t, workTreeRenderView())
	for _, want := range []string{
		`data-wt-expand="all"`, `ti-chevrons-down`, `title="Alle aufklappen"`, `aria-label="Alle aufklappen"`,
		`data-wt-expand="none"`, `ti-chevrons-up`, `title="Alle zuklappen"`, `aria-label="Alle zuklappen"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Kopf ohne %q", want)
		}
	}
	// vor dem Knopf zum Einklappen, beides in der Kopfzeile
	head := out[strings.Index(out, `class="wt-headrow"`):strings.Index(out, `class="wt-sum"`)]
	if i, j, k := strings.Index(head, `data-wt-expand="all"`), strings.Index(head, `data-wt-expand="none"`), strings.Index(head, `data-wt-collapse`); !(i > 0 && i < j && j < k) {
		t.Errorf("Reihenfolge in der Kopfzeile: %d %d %d", i, j, k)
	}
	// Knöpfe nur mit Symbol: kein Text neben dem Symbol
	if m := regexp.MustCompile(`(?s)<button[^>]*data-wt-expand[^>]*>(.*?)</button>`).FindAllStringSubmatch(out, -1); len(m) != 2 {
		t.Errorf("zwei Knöpfe erwartet, %d", len(m))
	} else {
		for _, x := range m {
			if strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(x[1], "")) != "" {
				t.Errorf("Knopf mit Text: %q", x[1])
			}
		}
	}
	// ohne Knoten mit Kindern: keine Knöpfe
	v := workTreeRenderView()
	v.Nodes = []workTreeNode{{ID: "i2", Name: "Leere Linie", Path: "Leere Linie", Level: 1, URL: "/faults?tab=items&infra=i2"}}
	v.NoInfra = nil
	if strings.Contains(renderWorkTreeOnly(t, v), "data-wt-expand") {
		t.Error("Knöpfe ohne aufklappbaren Knoten")
	}
	// auch „Ohne Anlage“ allein ist aufklappbar
	v2 := workTreeRenderView()
	v2.Nodes = nil
	if !strings.Contains(renderWorkTreeOnly(t, v2), `data-wt-expand="all"`) {
		t.Error("Knöpfe fehlen bei aufklappbarem „Ohne Anlage“")
	}
}

// runTreeDom: pdh-tree.js gegen die Attrappe des DOM (testdata/tree_dom.js) mit dem HTML der
// echten Baum-Vorlage; which = Fall des Skripts.
func runTreeDom(t *testing.T, which string) {
	t.Helper()
	v := workTreeRenderView()
	l := v.Nodes[0].Children[0].Leaves
	l[0].Note, l[1].Note = "Anna Berg · fällig 12.12.", "Ohne Zuweisung · überfällig seit 03.12."
	page := `<div class="wt" data-wt-kind="fault" data-wt-view="detail">` + renderWorkTreeOnly(t, v) + `<div class="wt-main"></div></div>`
	runTreePages(t, which, map[string]string{"page": page})
}

// runTreePages: ein Fall aus testdata/tree_dom.js mit den gegebenen Seiten.
func runTreePages(t *testing.T, which string, pages map[string]string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	b, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-tree.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "tree_dom.js"), js, f, which).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// Teil 0 (Entwurf 2026-12-24-baum-stammdaten): Start mit den Hauptgruppen, nur ein Ast offen.
func TestTreeJSOneBranch(t *testing.T) {
	// h1 › i1, i2; h2 › i3; je Unterknoten ein Blatt. sel: gewählte Blätter, node: gewählter Knoten.
	page := func(q, node string, leaves [3]string, sel string) string {
		leaf := func(id string) []treeLeaf {
			return []treeLeaf{{ID: id, Title: "Blatt " + id, URL: "/faults/" + id, Active: id == sel}}
		}
		sub := func(id, leafID string) treeNode {
			return treeNode{ID: id, Name: id, Level: 2, Open: true, Active: id == node, URL: "/faults?infra=" + id, Leaves: leaf(leafID)}
		}
		v := &treeView{Kind: "fault", Base: "/faults", Q: q, Nodes: []treeNode{
			{ID: "h1", Name: "Halle 1", Level: 1, Open: true, Children: []treeNode{sub("i1", leaves[0]), sub("i2", leaves[1])}},
			{ID: "h2", Name: "Halle 2", Level: 1, Open: true, Children: []treeNode{sub("i3", leaves[2])}},
		}}
		return `<div class="wt" data-wt-kind="fault">` + renderWorkTreeOnly(t, v) + `<div class="wt-main"><table><tbody><tr data-wa-row="c"><td>c</td></tr></tbody></table></div></div>`
	}
	abc := [3]string{"a", "b", "c"}
	runTreePages(t, "branch", map[string]string{
		"page":   page("", "", abc, ""),
		"leaf":   page("", "", abc, "b"),
		"node":   page("", "i1", abc, ""),
		"multi":  page("", "", [3]string{"a", "b", "a"}, "a"),
		"search": page("blatt", "", abc, ""),
	})
}

// Alles auf- und zuklappen lässt den Fokus im Baum; neu geladen gilt wieder die Regel.
func TestTreeJSExpandAll(t *testing.T) { runTreeDom(t, "expand") }

// F14: der Filter im Baum findet auch die zweite Zeile und den unsichtbaren Prioritätstext.
func TestTreeFilterFindsLine2(t *testing.T) { runTreeDom(t, "filter") }
