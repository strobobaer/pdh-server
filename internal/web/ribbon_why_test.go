package web

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// Menüband-Bausteine für die Vorgangsseiten (0.82.98, Plan A2): ausgegraut mit Grund,
// gewählter Eintrag, Suchfeld rechts neben den Reitern, neue Aktionen.

func renderRibbonItem(t *testing.T, it ribbonItem) string {
	t.Helper()
	var buf bytes.Buffer
	if err := loadTestTemplates(t).ExecuteTemplate(&buf, "frame-ribbon-item", it); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

const testWhy = "Dafür fehlt das Recht ‚Störungen bearbeiten‘."

func whyVariants() map[string]ribbonItem {
	return map[string]ribbonItem{
		"aktion":   {Key: "a", Label: "Beheben", Icon: "ti-check", Action: "complete", Arg: "fault:1", Why: testWhy},
		"link":     {Key: "l", Label: "Material", Icon: "ti-package", Href: "/inventory/book?ref=fault:1", Why: testWhy},
		"formular": {Key: "p", Label: "Beenden", Icon: "ti-player-stop", Post: "/setup/1/do", Why: testWhy},
		"menü": {Key: "m", Label: "Baum", Icon: "ti-binary-tree", Why: testWhy, Menu: []ribbonItem{
			{Key: "m1", Label: "Vollständig", Icon: "ti-list", Action: "tree-mode", Arg: "full"}}},
	}
}

func TestRibbonWhyRendersAllVariants(t *testing.T) {
	for name, it := range whyVariants() {
		out := renderRibbonItem(t, it)
		for _, want := range []string{`aria-disabled="true"`, `title="` + testWhy + `"`, `aria-label="` + it.Label + ` – ` + testWhy + `"`, `class="ribbon-item off"`} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: ohne %q: %s", name, want, out)
			}
		}
		for _, gone := range []string{"href=", "<form", "data-ribbon-menu", "data-ribbon-action", "ribbon-menu", "Vollständig"} {
			if strings.Contains(out, gone) {
				t.Errorf("%s: graue Taste mit %q: %s", name, gone, out)
			}
		}
	}
	// ohne Grund bleibt alles wie vorher
	plain := renderRibbonItem(t, ribbonItem{Key: "l", Label: "Material", Icon: "ti-package", Href: "/x"})
	if strings.Contains(plain, "aria-disabled") || !strings.Contains(plain, `href="/x"`) || strings.Contains(plain, " on\"") {
		t.Errorf("Link ohne Grund verändert: %s", plain)
	}
}

// Graue Tasten sind per Tab erreichbar: <button> ohne disabled, ohne tabindex="-1".
func TestRibbonWhyFocusable(t *testing.T) {
	dis := regexp.MustCompile(`\sdisabled[\s>=]`)
	for name, it := range whyVariants() {
		out := renderRibbonItem(t, it)
		if !strings.HasPrefix(out, `<button type="button"`) || dis.MatchString(out) || strings.Contains(out, `tabindex="-1"`) {
			t.Errorf("%s: nicht fokussierbar: %s", name, out)
		}
	}
	// das alte Disabled (z. B. Rückgängig) bleibt ein echtes disabled
	if out := renderRibbonItem(t, ribbonItem{Key: "undo", Label: "Rückgängig", Action: "undo", Disabled: true}); !dis.MatchString(out) {
		t.Errorf("Disabled ohne disabled: %s", out)
	}
}

func TestRibbonOnMarked(t *testing.T) {
	link := renderRibbonItem(t, ribbonItem{Key: "v", Label: "Liste", Href: "/faults?tab=items", On: true})
	if !strings.Contains(link, `aria-current="page"`) || !strings.Contains(link, `class="ribbon-item on"`) || strings.Contains(link, "aria-pressed") {
		t.Errorf("Link gewählt: %s", link)
	}
	btn := renderRibbonItem(t, ribbonItem{Key: "b", Label: "Vollständig", Action: "tree-mode", Arg: "full", On: true})
	if !strings.Contains(btn, `aria-pressed="true"`) || !strings.Contains(btn, `class="ribbon-item on"`) || strings.Contains(btn, "aria-current") {
		t.Errorf("Knopf gewählt: %s", btn)
	}
	post := renderRibbonItem(t, ribbonItem{Key: "p", Label: "Beenden", Post: "/x", On: true})
	if !strings.Contains(post, `aria-pressed="true"`) {
		t.Errorf("Formular gewählt: %s", post)
	}
	grey := renderRibbonItem(t, ribbonItem{Key: "g", Label: "Liste", Href: "/x", On: true, Why: testWhy})
	if !strings.Contains(grey, `class="ribbon-item off on"`) {
		t.Errorf("grau und gewählt: %s", grey)
	}
	for _, it := range []ribbonItem{{Key: "v", Label: "Liste", Href: "/x"}, {Key: "b", Label: "B", Action: "noop"}} {
		if out := renderRibbonItem(t, it); strings.Contains(out, "aria-current") || strings.Contains(out, "aria-pressed") {
			t.Errorf("nicht gewählt, aber markiert: %s", out)
		}
	}
}

func TestRibbonSearchField(t *testing.T) {
	out := renderFrameForTest(t, "server_config", frameData(t, nil))
	for _, want := range []string{`class="ribbon-head"`, `class="ribbon-search" role="search"`, `data-frame-search role="combobox"`,
		`aria-controls="rs-list"`, `data-frame-search-toggle`, `<ul id="rs-list" class="rs-list" role="listbox"`} {
		if !strings.Contains(out, want) {
			t.Errorf("neuer Rahmen ohne %q", want)
		}
	}
	if !regexp.MustCompile(`placeholder="Suchen \(Strg(\+|&#43;)K\)"`).MatchString(out) { // html/template schreibt + als &#43;
		t.Error("Suchfeld ohne Platzhalter „Suchen (Strg+K)“")
	}
	if strings.Contains(out, "data-palette-open") {
		t.Error("Suchfeld öffnet die Befehlszeile (data-palette-open)")
	}
	// nicht in der Reiterliste: role="tablist" darf nur Reiter enthalten
	i := strings.Index(out, `role="tablist"`)
	if i < 0 {
		t.Fatal("Reiterliste fehlt")
	}
	tabs := out[i:]
	tabs = tabs[:strings.Index(tabs, "</div>")] // die Reiterliste hat keine eingebetteten div
	if strings.Contains(tabs, "data-frame-search") || strings.Contains(tabs, "ribbon-search") {
		t.Error("Suchfeld steht in der Reiterliste")
	}
	head := between(out, `<div class="ribbon-head">`, `data-ribbon-panel=`)
	if !strings.Contains(head, `role="tablist"`) || !strings.Contains(head, "data-frame-search") {
		t.Error("Reiter und Suchfeld nicht gemeinsam in der Kopfzeile des Bands")
	}
	// Trefferliste hinter dem Band, nicht im waagerecht scrollenden Teil
	if strings.Index(out, `id="rs-list"`) < strings.Index(out, "</section>") {
		t.Error("Trefferliste steht im Menüband")
	}
	classic := renderFrameForTest(t, "server_config", frameTestData(false))
	for _, gone := range []string{"data-frame-search", `id="rs-list"`, "ribbon-search", "frame-search"} {
		if strings.Contains(classic, gone) {
			t.Errorf("klassischer Rahmen mit %q", gone)
		}
	}
	// Texte für pdh-tree.js und pdh-frame.js im Datenblock (beide Rahmen, unsichtbar)
	boot := between(out, `<script id="pdh-boot" type="application/json">`, `</script>`)
	for _, k := range []string{"Suchen (Strg+K)", "Reiter", "Diesen Reiter gibt es hier nicht.", "Diese Funktion gibt es hier nicht.",
		"Baum einklappen", "Baum aufklappen", "Breite des Baums ändern", "Vorgang endgültig löschen?", "Gelöscht.", "Zurück zur Liste",
		"Zeit läuft.", "Nicht gespeichert", "Keine Treffer"} {
		if !strings.Contains(boot, `"`+k+`"`) {
			t.Errorf("pdh-boot ohne %q", k)
		}
	}
	// Strg+K und „Suchen“: sichtbares Suchfeld, sonst die Befehlszeile
	js := uiFile(t, "pdh-frame.js")
	for _, want := range []string{"function searchCtl(inp, ul, o)", "function searchFocus()", "if (pal || !searchFocus()) palOpen();",
		"'search': function () { searchOpen(); }", "e.preventDefault(); searchOpen(); return;", "searchCtl(rsInp, rsList,", "searchCtl(inp, $('.fp-list', pal)"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-frame.js ohne %q", want)
		}
	}
	css := uiFile(t, "frame.css")
	for _, want := range []string{".ribbon-head{display:flex;", ".ribbon-head .ribbon-tabs{flex:1 1 auto;min-width:0;", ".ribbon-search{flex:0 1000 320px;min-width:160px;",
		".rs-list{position:fixed;", ".rs-list[hidden]{display:none}", ".ribbon-search.open{position:absolute;",
		".ribbon-item.on{box-shadow:inset 0 -2px 0 var(--accent)}"} {
		if !strings.Contains(css, want) {
			t.Errorf("frame.css ohne %q", want)
		}
	}
	if strings.Contains(css, ".ribbon > .ribbon-tabs") {
		t.Error("Kind-Selektor .ribbon > .ribbon-tabs greift mit der Hülle .ribbon-head nicht mehr")
	}
}

func TestRibbonActionsNew(t *testing.T) {
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	js := uiFile(t, "pdh-frame.js")
	for _, a := range []string{"rec-tab", "rec-focus", "rec-edit", "complete", "rec-post", "rec-time", "tree-mode"} {
		if !known[a] {
			t.Errorf("%q fehlt in ribbonActions", a)
		}
		if !strings.Contains(js, "'"+a+"': function") {
			t.Errorf("pdh-frame.js kennt die Aktion %q nicht", a)
		}
	}
	for _, want := range []string{"window.recTab(arg)", "window.mdToggleEdit()", "window.pdhComplete(p[0], p[1])",
		"T('Vorgang endgültig löschen?')", "addEventListener('pdh:rectab'", "T('Diesen Reiter gibt es hier nicht.')",
		"T('Diese Funktion gibt es hier nicht.')", "'.rec-tabs > .rec-tab[data-tab]'"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-frame.js ohne %q", want)
		}
	}
}

// actionBody: Text einer Aktion in ACTIONS (bis zur nächsten Aktion).
func actionBody(t *testing.T, js, name string) string {
	t.Helper()
	i := strings.Index(js, "'"+name+"': function")
	if i < 0 {
		t.Fatalf("Aktion %q fehlt", name)
	}
	rest := js[i+len(name)+2:]
	if j := strings.Index(rest, "\n    '"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestFrameJSBlocksAriaDisabled(t *testing.T) {
	js := uiFile(t, "pdh-frame.js")
	for _, want := range []string{
		// samt Baustein „Schnellstart“ des Rastermodus (.wt-rb): Antippen nennt den Grund
		`t.closest('.ribbon [aria-disabled="true"], .fbar [aria-disabled="true"], .ribbon-menu [aria-disabled="true"], .wt-rb [aria-disabled="true"]')`,
		"off.closest('.fbar, .wt-rb')",
		"if (off) { e.preventDefault();",
		"act.getAttribute('aria-disabled') !== 'true'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-frame.js ohne %q", want)
		}
	}
	// die Sperre steht vor dem Ausführen der Aktion und vor den Aufklappmenüs
	if strings.Index(js, "if (off) { e.preventDefault();") > strings.Index(js, "if (mb) { menuToggle(mb); return; }") {
		t.Error("Sperre greift erst nach den Aufklappmenüs")
	}
	css := uiFile(t, "frame.css")
	if !strings.Contains(css, `.ribbon-item.off,.ribbon-item[aria-disabled="true"]{opacity:.45;cursor:not-allowed}`) {
		t.Error("graue Taste ohne Aussehen")
	}
}

func TestTreeModeSavesPerUserJS(t *testing.T) {
	js := uiFile(t, "pdh-frame.js")
	body := actionBody(t, js, "tree-mode")
	for _, want := range []string{"save('/account/ui-areas', { tree: arg }, true)", "withGuard(", "arg === 'full' || arg === 'plant'"} {
		if !strings.Contains(body, want) {
			t.Errorf("tree-mode ohne %q: %s", want, body)
		}
	}
	if strings.Contains(js, "document.cookie") {
		t.Error("Baum-Ansicht im Cookie statt je Benutzer")
	}
}

func TestRecTimeUsesStartWeb(t *testing.T) {
	body := actionBody(t, uiFile(t, "pdh-frame.js"), "rec-time")
	if !strings.Contains(body, "timePost('/time/start-web', { ref_type: p[0], ref_id: p[1] }") {
		t.Errorf("rec-time nicht über /time/start-web: %s", body)
	}
	if regexp.MustCompile(`/(faults|tickets|tasks)/`).MatchString(body) {
		t.Errorf("rec-time über den Weg je Art (antwortet immer 200): %s", body)
	}
	// Löschen nur an eigene Pfade, Fehler über die Weiterleitung erkannt
	js := uiFile(t, "pdh-frame.js")
	for _, want := range []string{"function ownPath(u)", "if (!ownPath(url)) return;", "ask(question || T('Vorgang endgültig löschen?'))", "u.pathname === location.pathname", "location.href = ownPath(dest) ? dest : '/';"} {
		if !strings.Contains(js, want) {
			t.Errorf("rec-post ohne %q", want)
		}
	}
}
