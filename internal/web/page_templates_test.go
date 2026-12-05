package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Seitenvorlagen (Entwurf 12.1/12.2): jede Seite der Bereiche hat genau eine Vorlage;
// den Hinweis darauf sehen nur Gestaltungs-Administratoren (11.10).

// sourcePages: alle BaseData.Page-Kennungen, die eine Seite mit baseData(r, "…") setzt.
func sourcePages(t *testing.T) map[string]bool {
	t.Helper()
	re := regexp.MustCompile(`(?:baseData|BaseNamed)\(r, "([a-z0-9_-]+)"`)
	out := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(allRouteSource(t), -1) {
		out[m[1]] = true
	}
	if len(out) < 30 {
		t.Fatalf("nur %d Seiten gefunden – Suchmuster veraltet?", len(out))
	}
	return out
}

// allRouteSource: Quelltext aller Dateien des Pakets ohne Tests.
func allRouteSource(t *testing.T) string {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	var sb strings.Builder
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(src)
	}
	return sb.String()
}

// Seitenaufbau (0.82.95): jede Seite gehört zu genau einer Vorlage – alle Menüeinträge,
// alle Seiten aus baseData, Detail-, Aktions- und Druckseiten; ohne stillen Rückfall.
func TestEveryPageExactlyOneTemplate(t *testing.T) {
	known := map[pageTemplate]bool{}
	for _, d := range pageTemplateDefs {
		if known[d.Key] {
			t.Errorf("Vorlage %q doppelt", d.Key)
		}
		known[d.Key] = true
		if d.Label == "" || d.Purpose == "" || d.Icon == "" || len(d.Buttons) == 0 {
			t.Errorf("Vorlage %q unvollständig: %+v", d.Key, d)
		}
	}
	nav := map[string]bool{}
	for _, d := range navDefs {
		nav[d.Key] = true
		if tp, ok := pageTemplateOf[d.Key]; !ok {
			t.Errorf("Menüeintrag %q hat keine Vorlage", d.Key)
		} else if !known[tp] {
			t.Errorf("Menüeintrag %q: unbekannte Vorlage %q", d.Key, tp)
		}
	}
	for k := range pageTemplateOf {
		if !nav[k] {
			t.Errorf("Vorlage für %q, aber kein Menüeintrag", k)
		}
	}
	keys := map[string]bool{}
	routes := allRouteSource(t)
	for _, u := range pageExtraUses {
		if keys[u.Key] || nav[u.Key] {
			t.Errorf("Seite %q doppelt im Register", u.Key)
		}
		keys[u.Key] = true
		if !known[u.Tpl] {
			t.Errorf("%s: unbekannte Vorlage %q", u.Key, u.Tpl)
		}
		if u.Parent != "" && !nav[u.Parent] {
			t.Errorf("%s: Bereich über unbekannten Menüeintrag %q", u.Key, u.Parent)
		}
		if !strings.Contains(routes, `Get("`+u.Href+`"`) {
			t.Errorf("%s: keine Route GET %s", u.Key, u.Href)
		}
	}
	for p := range sourcePages(t) {
		if _, ok := templateForPage(p); !ok {
			t.Errorf("Seite %q (baseData) hat keine Vorlage", p)
		}
	}
	count := map[pageTemplate]int{}
	for _, tp := range pageTemplateOf {
		count[tp]++
	}
	for _, u := range pageExtraUses {
		count[u.Tpl]++
	}
	for _, d := range pageTemplateDefs {
		if count[d.Key] == 0 {
			t.Errorf("Vorlage %q nutzt keine Seite", d.Key)
		}
	}
}

// Detail-, Aktions- und Druckseiten teilen die Kennung ihrer Liste – die Vorlage kommt
// aus der Adresse (Codex 0.82.95).
func TestTemplateForRequest(t *testing.T) {
	for path, want := range map[string]pageTemplate{
		"/inventory": tplListe, "/inventory/01a1-x": tplDetail, "/inventory/01a1-x/booking": tplAktion,
		"/inventory/labels": tplDruck, "/inventory/scan": tplAktion, "/setup": tplListe, "/setup/new": tplAktion,
		"/setup/report": tplCockpit, "/setup/01a1-x": tplDetail, "/faults/01a1-x": tplDetail, "/it/net": tplListe,
		"/kvp/01a1-x/print": tplDruck,
	} {
		page := strings.Split(strings.Trim(path, "/"), "/")[0]
		if got, ok := templateForRequest(path, page); !ok || got != want {
			t.Errorf("%s: %q, erwartet %q", path, got, want)
		}
	}
	if useMatches("/faults/{id}", "/faults/") || useMatches("/faults/{id}", "/faults/a/b") {
		t.Error("Muster passt auf leeren oder zusätzlichen Abschnitt")
	}
}

// Jede Detail-, Druck-, Etiketten-, Buchungs- und Berichtsseite aus dem Router steht im
// Register – eine neue Route mit vorhandener Kennung fällt sonst nicht auf (Codex 0.82.95).
func TestDetailPrintRoutesRegistered(t *testing.T) {
	re := regexp.MustCompile(`\.Get\("(/[^"]*)", h\.([A-Za-z]+?(?:Detail|Print|Labels|Booking|Report|Designer)(?:Page|View)?)\)`)
	byPath := regexp.MustCompile(`\.Get\("(/[^"]*/(?:print|labels|report|booking)(?:/[^"]*)?)", h\.([A-Za-z]+)\)`)
	have := map[string]bool{}
	for _, u := range pageExtraUses {
		have[u.Href] = true
	}
	n := 0
	src := allRouteSource(t)
	navHref := map[string]bool{}
	for _, d := range navDefs {
		navHref[d.Href] = true
	}
	for _, m := range append(re.FindAllStringSubmatch(src, -1), byPath.FindAllStringSubmatch(src, -1)...) {
		if strings.HasPrefix(m[1], "/api/") || strings.HasSuffix(m[2], "Web") || navHref[m[1]] { // Teilabrufe, Menüeinträge
			continue
		}
		n++
		if !have[m[1]] {
			t.Errorf("GET %s (%s) fehlt im Register pageExtraUses", m[1], m[2])
		}
	}
	if n < 10 {
		t.Fatalf("nur %d Routen gefunden – Suchmuster veraltet?", n)
	}
}

// Band „Seitenaufbau“: die gewählte Vorlage bleibt in allen Links erhalten; Unbekanntes
// fällt weg. Links auf Seiten nur mit Recht der Seite.
func TestUILayoutRibbonAndLinks(t *testing.T) {
	links := func(q string) []string {
		v, _ := url.ParseQuery(q)
		var out []string
		for _, g := range pageActions(&BaseData{Page: "ui-layout", Lang: "de", reqQuery: v}).Band {
			for _, it := range g.Items {
				out = append(out, it.Href)
			}
		}
		return out
	}
	for _, h := range links("v=druck") {
		if !strings.Contains(h, "v=druck") {
			t.Errorf("Auswahl verloren: %s", h)
		}
	}
	for _, h := range links("v=%22%3E") {
		if strings.Contains(h, "v=") {
			t.Errorf("unbekannte Auswahl übernommen: %s", h)
		}
	}
	b := BaseData{Lang: "de", navCan: func(p string) bool { return p == permUIDefaults }}
	for _, tp := range uiLayoutTemplates(&b, defaultNavAssignment()) {
		for _, u := range tp.Uses {
			if u.Link && (u.Href == "/admin/backup" || u.Href == "/faults" || u.Href == "/inventory/labels" || u.Href == "/inventory/labels/designer") {
				t.Errorf("%s ohne Recht verlinkt", u.Href)
			}
			if u.Href == "/admin/gestaltung/seitenaufbau" && !u.Link {
				t.Error("eigene Seite nicht verlinkt")
			}
		}
	}
}

// Der alte Buchungsweg /inventory/book-web prüfte weder Abteilung noch Datensatz und
// wurde von keiner Seite mehr benutzt (0.82.95).
func TestNoBookWebRoute(t *testing.T) {
	if src := allRouteSource(t); strings.Contains(src, "/inventory/book-web") || strings.Contains(src, "InventoryBookWeb") {
		t.Error("/inventory/book-web ist wieder da")
	}
}

func TestUILayoutPage(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	rec := httptest.NewRecorder()
	h.UILayoutPage(rec, httptest.NewRequest("GET", "/admin/gestaltung/seitenaufbau", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", rec.Code)
	}
	b := BaseData{Lang: "de", Page: "ui-layout"}
	tpls := uiLayoutTemplates(&b, defaultNavAssignment())
	if len(tpls) != len(pageTemplateDefs) {
		t.Fatalf("%d Vorlagen", len(tpls))
	}
	var det *uiLayoutTpl
	for i := range tpls {
		if tpls[i].Key == string(tplDetail) {
			det = &tpls[i]
		}
	}
	found := false
	for _, u := range det.Uses {
		if u.Href == "/faults/{id}" {
			found = u.Area == "Vorgänge" && !u.Link
		}
	}
	if !found {
		t.Errorf("Störung (Detail) fehlt oder falscher Bereich: %+v", det.Uses)
	}
	out := renderPage(t, loadTestTemplates(t), "ui_layout", UILayoutData{BaseData: b, Templates: tpls, Sel: det, Total: 1})
	for _, want := range []string{"Seitenaufbau", "Seiten mit dieser Vorlage", "/faults/{id}", `href="/admin/gestaltung/seitenaufbau?v=aktion#vorlage"`, "Fertigstellen"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	d, ok := navDefByKey("ui-layout")
	if !ok || !d.show(&BaseData{navCan: func(p string) bool { return p == permUIDefaults }}) || d.show(&BaseData{navCan: func(string) bool { return false }}) {
		t.Error("Menüeintrag Seitenaufbau hängt nicht am Recht system.ui_defaults")
	}
	acts := pageActions(&BaseData{Page: "ui-layout", Lang: "de"})
	if len(acts.Band) != 2 || acts.Band[0].Label != "Seitenaufbau" || acts.Band[1].Label != "Ansichten" {
		t.Errorf("Menüband: %+v", acts.Band)
	}
}

func TestPageTemplateValues(t *testing.T) {
	for k, want := range map[string]pageTemplate{"dashboard": tplCockpit, "leitstand": tplCockpit, "infrastructure": tplBaum,
		"calendar": tplPlanung, "import": tplTabelle, "core": tplEinst, "nextcloud": tplDienst, "faults": tplListe, "time": tplListe,
		"help": tplDetail, "assign": tplAktion} {
		if got := pageTemplateOf[k]; got != want {
			t.Errorf("%s: Vorlage %q, erwartet %q", k, got, want)
		}
	}
}

func TestTemplateTipText(t *testing.T) {
	at := time.Date(2026, 11, 24, 13, 12, 0, 0, time.UTC) // 14:12 in Berlin
	if got := templateTip(tplCockpit, uiMeta{By: "K. Muster", At: at}, true); got != "Vorlage: Cockpit · zuletzt angepasst von K. Muster am 24.11.2026, 14:12" {
		t.Errorf("%q", got)
	}
	if got := templateTip(tplListe, uiMeta{}, false); got != "Vorlage: Liste" {
		t.Errorf("%q", got)
	}
	if got := templateTip(tplTabelle, uiMeta{}, false); got != "Vorlage: Tabelle/Zuordnung" {
		t.Errorf("%q", got)
	}
}

// frameData: Testdaten des neuen Rahmens mit Bereichen und Menüband wie in baseData().
func frameData(t *testing.T, mod func(*BaseData)) ServerConfigData {
	t.Helper()
	d := frameTestData(true)
	d.Page = "dashboard"
	d.navCan = func(string) bool { return true }
	d.coreSec = map[string]bool{"vorgaben": true} // wie baseData für jemanden mit allen Rechten überall
	if mod != nil {
		mod(&d.BaseData)
	}
	d.Rail = buildAreas(&d.BaseData, uiAreaPrefs{})
	d.Ribbon = ribbonFor(&d.BaseData)
	return d
}
