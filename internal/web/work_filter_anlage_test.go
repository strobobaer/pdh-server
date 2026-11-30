package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Anlagenfilter der Vorgänge: statt einer flachen Auswahlliste der kompakte
// Infrastruktur-Picker mit Pfad; der Parameter „infra“ bleibt gleich, damit alte
// Links und Lesezeichen weiter gelten.
func TestWorkFilterUsesCompactInfraPicker(t *testing.T) {
	tmpl := loadTestTemplates(t)
	a := workArea{Kind: workKinds["ticket"], Tab: "items", Chip: "open", Infra: "p1",
		InfraLabel:   workInfraLabel(testInfraTree(), "p1", nil),
		InfraOptions: []UserOption{{ID: "p1", Name: "Presse"}}}
	html := renderFragment(t, tmpl, "wa-items", a)
	for _, want := range []string{
		`data-infra-compact`,         // kompakte Form
		`data-infra-lazy`,            // Baum lädt erst beim Öffnen
		`name="infra"`,               // gleicher Parameter wie bisher
		`value="p1"`,                 // Vorbelegung aus der Adresse
		`data-infra-submit`,          // Auswahl schickt den Filter ab (wie onchange)
		`Halle A › Linie 1 › Presse`, // Pfad statt nur Name
		`aria-expanded="false"`,      // Knopf für Tastatur und Vorleser
		`Alle Anlagen`,               // „Leeren“ = alle Anlagen
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt im Anlagenfilter der Liste", want)
		}
	}
	if strings.Contains(html, `<select name="infra"`) {
		t.Error("die flache Auswahlliste der Anlagen ist noch da")
	}

	// Ohne Filter zeigt der Knopf „Alle Anlagen“.
	empty := renderFragment(t, tmpl, "wa-board", workArea{Kind: workKinds["fault"], Tab: "board"})
	if !strings.Contains(empty, `id="wa-filter-infra-fault-label">Alle Anlagen<`) {
		t.Error("ohne Filter muss der Knopf „Alle Anlagen“ zeigen")
	}
	if !strings.Contains(empty, `data-infra-submit`) {
		t.Error("im Board muss die Auswahl den Filter abschicken")
	}
}

// Archiv der Vorgänge: Picker ohne sofortiges Abschicken (dort gibt es „Filtern“).
func TestWorkArchiveFilterUsesCompactInfraPicker(t *testing.T) {
	a := workArea{Kind: workKinds["task"], Tab: "items", Chip: "archive", InfraLabel: "Halle B › Säge"}
	a.Archive.Infra = "p4"
	html := renderFragment(t, loadTestTemplates(t), "wa-archive", a)
	for _, want := range []string{`data-infra-compact`, `id="wa-arch-infra-task"`, `name="infra"`, `value="p4"`, `Halle B › Säge`} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt im Archiv-Filter", want)
		}
	}
	if strings.Contains(html, `<select name="infra"`) {
		t.Error("die flache Auswahlliste der Anlagen ist im Archiv noch da")
	}
	if strings.Contains(html, `data-infra-submit`) {
		t.Error("im Archiv schickt erst „Filtern“ ab")
	}
}

// Archiv der Wartung: gleicher Picker, Beschriftung aus der Pfadliste.
func TestMaintenanceArchiveFilterUsesCompactInfraPicker(t *testing.T) {
	html := renderPage(t, loadTestTemplates(t), "maintenance", MaintenancePageData{View: "archive",
		Area:         workArea{Kind: workKinds["maintenance"]},
		InfraOptions: []UserOption{{ID: "p3", Name: "Halle A › Linie 2 › Ofen"}},
		Archive:      maintArchive{Infra: "p3", Filtered: true}})
	for _, want := range []string{`data-infra-compact`, `id="mt-arch-infra"`, `name="infra"`, `value="p3"`, `>Halle A › Linie 2 › Ofen<`} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt im Archiv-Filter der Wartung", want)
		}
	}
	if strings.Contains(html, `<select name="infra"`) {
		t.Error("die flache Auswahlliste der Anlagen ist im Wartungsarchiv noch da")
	}
}

// Die normale Form bleibt unverändert: sofort geladen, ohne Aufklappfeld.
func TestInfraPickerDefaultUnchanged(t *testing.T) {
	html := renderFragment(t, loadTestTemplates(t), "infra-tree-picker", map[string]any{
		"TargetID": "x-id", "SelectedLabelID": "x-label", "Label": "Anlage"})
	for _, want := range []string{`class="widget-field infra-picker-widget"`, `Keine Infrastruktur ausgewählt`, `data-infra-filter`, `data-infra-tree`, `name="infrastructure_id"`} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der normalen Form", want)
		}
	}
	for _, bad := range []string{`data-infra-compact`, `data-infra-lazy`, `data-infra-submit`} {
		if strings.Contains(html, bad) {
			t.Errorf("%q gehört nicht in die normale Form", bad)
		}
	}
}

func TestWorkInfraLabel(t *testing.T) {
	tree := testInfraTree()
	if got := workInfraLabel(tree, "p3", nil); got != "Halle A › Linie 2 › Ofen" {
		t.Errorf("Pfad aus dem Baum: %q", got)
	}
	if got := workInfraLabel(tree, "weg", []UserOption{{ID: "weg", Name: "Alte Presse"}}); got != "Alte Presse" {
		t.Errorf("Rückfall auf die Auswahlliste: %q", got)
	}
	if got := workInfraLabel(tree, "", nil); got != "" {
		t.Errorf("ohne Filter keine Beschriftung: %q", got)
	}
}

// Skript der kompakten Form: Esc schließt, Laden erst beim Öffnen, Abschicken
// nach der Auswahl, Pfad als Beschriftung.
func TestInfraPickerCompactScript(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-app.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{
		"function toggleInfraCompact(", "function openInfraCompact(", "function closeInfraCompact(",
		"event.key!=='Escape'",                       // Esc schließt
		"[data-infra-picker]:not([data-infra-lazy])", // kompakte Picker laden nicht sofort
		"input[data-infra-submit]", "requestSubmit",  // Auswahl schickt den Filter ab
		"function infraPathNames(", "root.dataset.pathLabel", // Pfad statt Name
	} {
		if !strings.Contains(js, want) {
			t.Errorf("%q fehlt in pdh-app.js", want)
		}
	}
	css, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".infra-compact-panel{") || !strings.Contains(string(css), ".infra-compact-panel[hidden]{display:none}") {
		t.Error("Regeln der kompakten Form fehlen in pdh.css")
	}
}

// Gefilterte Anlage ohne Beschriftung (deaktiviert, gelöscht, nicht in der
// Liste): der Knopf darf nicht „Alle Anlagen“ zeigen, obwohl gefiltert wird.
func TestInfraPickerCompactUnknownValueLabel(t *testing.T) {
	tmpl := loadTestTemplates(t)
	html := renderFragment(t, tmpl, "infra-tree-picker-compact", map[string]any{
		"TargetID": "x-id", "SelectedLabelID": "x-label", "Label": "Anlage", "Name": "infra", "Value": "weg"})
	if !strings.Contains(html, `id="x-label">Gewählte Anlage<`) {
		t.Error("gefiltert ohne Beschriftung muss der Knopf „Gewählte Anlage“ zeigen")
	}
	if !strings.Contains(html, `title="Anlage: Gewählte Anlage"`) {
		t.Error("auch der Tooltip darf nicht „Alle Anlagen“ zeigen")
	}
	// Der Knopf „Alle Anlagen“ zum Leeren bleibt im Aufklappfeld.
	if !strings.Contains(html, `Alle Anlagen`) {
		t.Error("„Alle Anlagen“ zum Leeren fehlt")
	}
	empty := renderFragment(t, tmpl, "infra-tree-picker-compact", map[string]any{
		"TargetID": "x-id", "SelectedLabelID": "x-label", "Label": "Anlage", "Name": "infra"})
	if !strings.Contains(empty, `id="x-label">Alle Anlagen<`) || strings.Contains(empty, `Gewählte Anlage`) {
		t.Error("ohne Filter muss der Knopf „Alle Anlagen“ zeigen")
	}
}

// jsFunc schneidet eine Funktion samt Rumpf aus dem Quelltext (Klammern zählen).
func jsFunc(t *testing.T, js, name string) string {
	t.Helper()
	i := strings.Index(js, "function "+name+"(")
	if i < 0 {
		t.Fatalf("function %s fehlt in pdh-app.js", name)
	}
	open := strings.Index(js[i:], "{") + i
	depth := 0
	for j := open; j < len(js); j++ {
		switch js[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return js[i : j+1]
			}
		}
	}
	t.Fatalf("Rumpf von %s nicht gefunden", name)
	return ""
}

// Enter im Suchfeld wählt den ersten eigenen Treffer, nicht den obersten
// Vorfahren, der nur wegen eines Treffers darunter sichtbar bleibt.
func TestInfraPickerEnterPicksOwnHit(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-app.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if !strings.Contains(js, ".infra-picker-select[data-infra-hit]") {
		t.Fatal("Enter muss nach einem eigenen Treffer (data-infra-hit) suchen")
	}
	// Fokus nach dem Auf-/Zuklappen auf demselben Knopf (Pfeil oder Gruppe)
	if !strings.Contains(js, "btn.classList.contains('infra-picker-group')") {
		t.Error("toggleInfraBranch muss den gedrückten Knopf wieder fokussieren")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden – nur Quelltextprüfung")
	}
	script := `const escapeHtml=s=>String(s??'');const INFRA_TYPE_LABEL={};const infraIcon=()=>'';
const findInfraPath=()=>null;
` + jsFunc(t, js, "infraNodeMatches") + "\n" + jsFunc(t, js, "filterInfraTree") + "\n" + jsFunc(t, js, "renderInfraNodes") + `
const tree=[{id:'w',name:'Werk',type:'site',children:[{id:'h',name:'Halle A',type:'hall',children:[{id:'p',name:'Presse 1',type:'machine',children:[]},{id:'s',name:'Säge',type:'machine',children:[]}]}]}];
const q='presse';
const root={__infraExpanded:new Set(),querySelector:()=>({value:q})};
const html=renderInfraNodes(root, filterInfraTree(tree,q), 0);
const hits=[...html.matchAll(/<button type="button" class="infra-picker-select"( data-infra-hit)? data-infra-id="([^"]+)"/g)].map(m=>(m[1]?'+':'-')+m[2]);
console.log(hits.join(','));
`
	dir := t.TempDir()
	f := filepath.Join(dir, "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "-w,-h,+p" {
		t.Errorf("Treffer-Markierung: %q, erwartet „-w,-h,+p“ (nur die Presse ist eigener Treffer)", got)
	}
}
