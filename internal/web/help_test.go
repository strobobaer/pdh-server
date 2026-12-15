package web

import (
	"bytes"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Wird eine neue Seite (BaseData.Page) eingefuehrt, muss das Handbuch ein
// Kapitel mit passendem data-pages-Eintrag bekommen - sonst schlaegt dieser
// Test fehl. So bleibt das Handbuch bei Aenderungen vollstaendig.
func TestHelpCoversAllPages(t *testing.T) {
	pageRe := regexp.MustCompile(`baseData\(r, "([a-z-]+)"`)
	pages := map[string]bool{}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pageRe.FindAllStringSubmatch(string(src), -1) {
			pages[m[1]] = true
		}
	}
	delete(pages, "help")
	if len(pages) < 10 {
		t.Fatalf("zu wenige Seiten gefunden (%d) - Regex veraltet?", len(pages))
	}
	tmpl, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "help.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-pages="([^"]*)"`).FindAllStringSubmatch(string(tmpl), -1) {
		for _, p := range strings.Fields(m[1]) {
			covered[p] = true
		}
	}
	var missing []string
	for p := range pages {
		if !covered[p] {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("Handbuch: kein Kapitel für die Seite(n) %v - in web/templates/help.gohtml ergänzen (data-pages)", missing)
	}
}

func TestHelpChaptersMatch(t *testing.T) {
	tmpl, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "help.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range regexp.MustCompile(`<section class="hb-ch" id="([a-z-]+)"`).FindAllStringSubmatch(string(tmpl), -1) {
		ids = append(ids, m[1])
	}
	if strings.Join(ids, ",") != strings.Join(helpChapterIDs, ",") {
		t.Errorf("Kapitel im Template %v ≠ helpChapterIDs %v", ids, helpChapterIDs)
	}
	for _, id := range helpChapterIDs {
		if !strings.Contains(string(tmpl), `(index $s "`+id+`")`) {
			t.Errorf("Kapitel %s ohne Bildschirmfoto-Bereich", id)
		}
	}
	if a, b := helpChapterRef("faults"), helpChapterRef("faults"); a != b || len(a) != 36 || helpChapterRef("tickets") == a {
		t.Errorf("helpChapterRef nicht stabil/eindeutig: %s", a)
	}
}

func TestHelpPageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	shots := map[string]string{}
	for _, id := range helpChapterIDs {
		shots[id] = helpChapterRef(id)
	}
	qr, _ := qrSVG("https://pdh/inventory/beispiel")
	d := HelpPageData{
		FieldModules: fieldModules, LabelSizes: labelSizes, FieldTypes: fieldTypeOrder, TypeLabels: fieldTypeLabels,
		Shots: shots, CanShots: true, SampleQR: qr, Version: "abc1234", CurrentVersion: "0.15.0", Releases: installedChangelog(),
		PermGroups: []helpPermGroup{{Category: "Chat", Items: []helpPerm{{"chat.use", "Chat & Teams nutzen"}}}},
	}
	out := renderPage(t, tmpl, "help", d)
	for _, want := range []string{"PDH-Handbuch", "Stand Version abc1234", `id="faults"`, "chat.use", labelSizes[0].Label,
		"<svg", "hb-arrow", `id="versions"`, "Version 0.15.0", "installiert", "Einrichtungsassistent", "Bildschirmfoto zu diesem Kapitel", `data-attach-ref="help:` + shots["faults"] + `"`, "4711-A"} {
		if !strings.Contains(out, want) {
			t.Errorf("Handbuch enthält %q nicht", want)
		}
	}
	// Kontexthilfe (Fragment) ohne Upload-Recht: keine Upload-Knoepfe
	c, _ := tmpl.Clone()
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "help.gohtml")); err != nil {
		t.Fatal(err)
	}
	d.CanShots = false
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "help-chapters", d); err != nil {
		t.Fatalf("help-chapters: %v", err)
	}
	if strings.Contains(buf.String(), "Bildschirmfoto zu diesem Kapitel") {
		t.Error("Upload ohne Berechtigung angeboten")
	}
}

func TestHelpSettingsTreeFigure(t *testing.T) {
	root := filepath.Join("..", "..", "web", "templates")
	help, err := os.ReadFile(filepath.Join(root, "help.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	figs, err := os.ReadFile(filepath.Join(root, "widgets", "help_figures.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	// Die Skizze gehört in das Kapitel „Administration“.
	i := strings.Index(string(help), `<section class="hb-ch" id="admin"`)
	if i < 0 {
		t.Fatal("Kapitel admin fehlt")
	}
	rest := string(help)[i+10:]
	end := strings.Index(rest, `<section class="hb-ch"`)
	if end < 0 {
		end = len(rest)
	}
	if !strings.Contains(rest[:end], `{{template "hb-fig-settingstree" .}}`) {
		t.Error("Kapitel admin bindet hb-fig-settingstree nicht ein")
	}
	if !strings.Contains(string(figs), `{{define "hb-fig-settingstree"}}`) {
		t.Error("help_figures.gohtml definiert hb-fig-settingstree nicht")
	}
}

// Die Skizze darf nur Namen zeigen, die es in der Oberfläche gibt: Gruppen und
// Blätter aus settingsGroups, Feldnamen aus core_settings.gohtml, Menüband
// nur Speichern und Verwerfen.
func TestHelpSettingsTreeFigureNames(t *testing.T) {
	root := filepath.Join("..", "..", "web", "templates")
	figsRaw, err := os.ReadFile(filepath.Join(root, "widgets", "help_figures.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	core, err := os.ReadFile(filepath.Join(root, "core_settings.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	figs := string(figsRaw)
	a := strings.Index(figs, `{{define "hb-fig-settingstree"}}`)
	if a < 0 {
		t.Fatal("hb-fig-settingstree fehlt")
	}
	fig := figs[a:]
	if b := strings.Index(fig, `{{end}}`); b > 0 {
		fig = fig[:b]
	}
	// Das erste {{end}} beendet die Skizze nur, solange sie keine eigenen Vorlagen-Aktionen hat
	if strings.Count(fig, "{{") != 1 || !strings.Contains(fig, "</svg>") {
		t.Fatal("hb-fig-settingstree: Ende der Skizze nicht sicher bestimmbar (Vorlagen-Aktion in der Skizze?)")
	}
	fig = strings.ReplaceAll(fig, "&amp;", "&")
	// Gruppen und Blätter: jede Zeile der Skizze mit ▾/▸/● muss in der Tabelle stehen.
	groups := map[string]bool{}
	leaves := map[string]map[string]bool{} // Gruppe -> Blattnamen
	for _, g := range settingsGroups {
		groups[g.Label] = true
		leaves[g.Label] = map[string]bool{}
		for _, l := range g.Leaves {
			leaves[g.Label][l.Label] = true
		}
	}
	group, chosen := "", ""
	n := 0
	for _, m := range regexp.MustCompile(`(class="t-b")?>([▾▸●]) ([^<]+)<`).FindAllStringSubmatch(fig, -1) {
		bold, mark, name := m[1] != "", m[2], strings.TrimSpace(m[3])
		n++
		if mark != "●" {
			group = name
			if !groups[name] {
				t.Errorf("Skizze nennt die Gruppe %q – gibt es im Einstellbaum nicht", name)
			}
			continue
		}
		if bold {
			chosen = name // hervorgehobenes Blatt = gewähltes Blatt
		}
		if !leaves[group][name] {
			t.Errorf("Skizze zeigt %q unter %q – gibt es dort im Einstellbaum nicht", name, group)
		}
	}
	if n < 4 {
		t.Errorf("zu wenige Baumzeilen gefunden: %d", n)
	}
	// Überschrift der Mitte (font-size 10) = das hervorgehobene Blatt im Baum
	head := regexp.MustCompile(`class="t-b" font-size="10">([^<]+)<`).FindStringSubmatch(fig)
	if chosen == "" || head == nil || head[1] != chosen {
		t.Errorf("Überschrift der Mitte %v passt nicht zum gewählten Blatt %q", head, chosen)
	}
	// Feldnamen: jeder Text in font-size 9, der kein Wert ist (Zahlen stehen in den Eingabefeldern)
	fields := 0
	for _, m := range regexp.MustCompile(`class="t-m" font-size="9">([^<]+)<`).FindAllStringSubmatch(fig, -1) {
		if regexp.MustCompile(`^[\d\s.,]+$`).MatchString(m[1]) {
			continue
		}
		fields++
		if !strings.Contains(string(core), ">"+m[1]+"<") {
			t.Errorf("Feldname %q steht nicht in core_settings.gohtml", m[1])
		}
	}
	if fields == 0 {
		t.Error("keine Feldnamen in der Skizze gefunden – Muster passt nicht mehr")
	}
	// Menüband: nur Speichern und Verwerfen.
	if strings.Contains(fig, "Update prüfen") {
		t.Error("Skizze zeigt „Update prüfen“ im Menüband")
	}
}

// Aufgabe 20: Skizze „Personenbaum“ – definiert und im Kapitel Benutzer eingebunden.
func TestHelpPeopleTreeFigure(t *testing.T) {
	figs, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "help_figures.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(figs), `{{define "hb-fig-peopletree"}}`) {
		t.Error("help_figures.gohtml definiert hb-fig-peopletree nicht")
	}
	help := readTemplate(t, "help.gohtml")
	// Die Skizze wird gerendert (K4): sie läuft ohne Fehler, ist ein SVG und trägt keinen festen Farbwert.
	tpl, err := template.New("figs").Parse(string(figs))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := tpl.ExecuteTemplate(&out, "hb-fig-peopletree", nil); err != nil {
		t.Fatalf("Skizze lässt sich nicht rendern: %v", err)
	}
	if !strings.Contains(out.String(), "<svg") || regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).MatchString(out.String()) {
		t.Errorf("Skizze ohne <svg oder mit festem Farbwert: %.120s", out.String())
	}
	// und das Howto bindet sie ein – bis zu seinem Ende, ohne festen Zeichenausschnitt
	a := strings.Index(help, `id="hb-peopletree"`)
	if a < 0 {
		t.Fatal("hb-peopletree fehlt")
	}
	end := strings.Index(help[a:], "</div>")
	if end < 0 || !strings.Contains(help[a:a+end], `{{template "hb-fig-peopletree"}}`) {
		t.Error("hb-peopletree bindet die Skizze nicht ein")
	}
}

// Das Kapitel Abgleich erklärt das Zurücknehmen von Importen.
func TestHelpMentionsPurge(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "help.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"sync-imports", "Importe verwalten", "Datensicherung", "Zeit- und Materialbuchungen"} {
		if !strings.Contains(s, want) {
			t.Errorf("Handbuch nennt %q nicht", want)
		}
	}
}
