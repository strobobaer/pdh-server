package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Verhalten von pdh-material.js (testdata/material_dom.js) mit dem HTML der echten Vorlagen: Suche,
// Scan, Lagerort, Reservieren, Tastatur, reservierte Teile der Detailseite; Meldungen der Tasten auf
// der Teileseite (pdh-reservation.js).
func TestMaterialScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	h := &Handler{tmpl: loadTestTemplates(t)}
	frag := func(name string, data any) string {
		s, err := h.fragment(name, data)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	card := func(closed bool, m materialView) string {
		return frag("record-material", map[string]any{"Type": "fault", "ID": "f1", "Closed": closed, "M": m})
	}
	fx := map[string]string{
		"pick":     frag("material-pick", map[string]any{"P": "x", "Go": true}),
		"card":     card(false, materialView{Reserve: true, Remove: true}) + frag("work-part-dialog", nil),
		"closed":   card(true, materialView{Remove: true}),
		"archived": card(true, materialView{}),
		// Aufgabe: Karte einer erledigten (task_detail.gohtml)
		"rest": `<div class="card" data-material-rest hidden>` + card(true, materialView{Remove: true}) + `</div>`,
	}
	// Assistent: HTML und Skript der echten Vorlage getrennt
	html, script, ok := strings.Cut(frag("completion-wizard", nil), "<script>")
	if !ok {
		t.Fatal("Assistent ohne Skript")
	}
	fx["wizard"] = regexp.MustCompile(`(?s)<style>.*?</style>`).ReplaceAllString(html, "")
	fx["wizardJS"], _, _ = strings.Cut(script, "</script>")
	b, err := json.Marshal(fx)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	if out, err := exec.Command(node, filepath.Join("testdata", "material_dom.js"), filepath.Join(ui, "pdh-material.js"), f, filepath.Join(ui, "pdh-reservation.js")).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Die ganzen Listen der Teile und Lagerorte lädt nur noch das klassische Inventur-Fenster: Ohne
// Lager-Recht (und am Leitstand) sind sie gesperrt, die Auswahl am Vorgang geht über /api/v1/material.
func TestNoPartListInRecordPages(t *testing.T) {
	list := regexp.MustCompile(`/api/v1/(inventory|storage)\b`)
	root := filepath.Join("..", "..", "web")
	n := 0
	for _, dir := range []string{"templates", "static"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if d != nil && d.Name() == "vendor" {
					return filepath.SkipDir
				}
				return err
			}
			name := filepath.Base(p)
			// inventory.gohtml: klassisches Inventur-Fenster und Anlegen; help.gohtml nennt die Schnittstelle im Text
			if ext := filepath.Ext(p); (ext != ".gohtml" && ext != ".js") || name == "inventory.gohtml" || name == "help.gohtml" {
				return nil
			}
			n++
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if m := list.FindString(string(b)); m != "" {
				t.Errorf("%s lädt %s", p, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 100 {
		t.Fatalf("nur %d Dateien geprüft", n)
	}
}

// Texte und Wege von pdh-material.js: Jeder Text steht im Datenblock pdh-boot (Seiten im Rahmen) und
// im Assistenten (Leitstand und Anlagenterminal haben keinen), jede Vorgangsart hat ihren Weg.
func TestMaterialScriptTexts(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	js := uiFile(t, "pdh-material.js")
	pages := strings.Index(js, "── Detailseiten") // ab hier nur Seiten im Rahmen
	keys := map[string]bool{}                       // Text → braucht ihn auch der Assistent?
	for _, m := range regexp.MustCompile(`\bT\('([^']+)'\)`).FindAllStringSubmatchIndex(js, -1) {
		k := js[m[2]:m[3]]
		keys[k] = keys[k] || m[0] < pages
	}
	if len(keys) < 10 || pages < 0 {
		t.Fatalf("nur %d Texte gefunden", len(keys))
	}
	tmpl := loadTestTemplates(t)
	var wiz bytes.Buffer
	if err := bindLang(tmpl, "en").ExecuteTemplate(&wiz, "completion-wizard", nil); err != nil {
		t.Fatal(err)
	}
	var own map[string]string
	if m := regexp.MustCompile(`(?s)const MAT_T = (\{.*?\});`).FindStringSubmatch(wiz.String()); m == nil || json.Unmarshal([]byte(m[1]), &own) != nil {
		t.Fatal("Assistent ohne MAT_T")
	}
	boot := bootBlockRe.FindStringSubmatch(renderBaseForTest(t))
	var b struct{ T map[string]string }
	if boot == nil || json.Unmarshal([]byte(boot[1]), &b) != nil {
		t.Fatal("pdh-boot nicht lesbar")
	}
	for k, wizard := range keys {
		if b.T[k] == "" {
			t.Errorf("pdh-boot ohne Text %q", k)
		}
		if wizard && (own[k] == "" || own[k] == k) {
			t.Errorf("Assistent ohne Übersetzung für %q: %q", k, own[k])
		}
	}
	for _, k := range completionKinds {
		if want := fmt.Sprintf("%s: '%s'", k.Type, k.PartsAPI); !strings.Contains(js, want) {
			t.Errorf("pdh-material.js ohne %q", want)
		}
	}
}

// Skript und Stil der Auswahl sind überall dabei, wo der Assistent steht.
func TestMaterialAssets(t *testing.T) {
	for _, f := range []string{"widgets/frame_shared.gohtml", "global_dashboard.gohtml", "terminal.gohtml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`<script src="{{uiURL "pdh-material.js"}}"></script>`, `<link rel="stylesheet" href="{{uiURL "pdh-material.css"}}">`} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s ohne %s", f, want)
			}
		}
	}
}

// Störung, Ticket und Aufgabe: „Ersatzteil reservieren“ nur, wo es nach der Regel geht; entfernen auch
// an erledigten, nichts an archivierten Vorgängen.
func TestRecordMaterialButtons(t *testing.T) {
	page := func(kind, status string, m materialView, archived bool) string {
		base := BaseData{Material: m, RecArchived: archived}
		switch kind {
		case "fault": // wieder geöffnet: Die alte Lösung steht noch da
			return workContentRender(t, "fault_detail", FaultDetailData{BaseData: base, Fault: FaultDetailView{ID: "r1", Title: "F", Status: status, Resolution: "alt"}})
		case "ticket":
			return workContentRender(t, "ticket_detail", TicketDetailData{BaseData: base, Ticket: TicketView{ID: "r1", Title: "T", Status: status}})
		}
		return workContentRender(t, "task_detail", TaskDetailData{BaseData: base, Task: TaskView{ID: "r1", Title: "K", Status: status, CanResolve: status == "open"}})
	}
	for _, kind := range []string{"fault", "ticket", "task"} {
		list := `data-material="` + kind + `:r1"`
		for _, c := range []struct {
			name, status             string
			m                        materialView
			archived                 bool
			reserve, remove, isClose bool
		}{
			{"offen", "open", materialView{Reserve: true, Remove: true}, false, true, true, false},
			{"offen ohne Recht", "open", materialView{}, false, false, false, false},
			{"erledigt", "resolved", materialView{Remove: true}, false, false, true, true},
			{"archiviert", "resolved", materialView{}, true, false, false, true},
		} {
			out := page(kind, c.status, c.m, c.archived)
			has := func(s string) bool { return strings.Contains(out, s) }
			if !has(list) || has("data-material-open") != c.reserve || has(`id="material-dialog"`) != c.reserve ||
				has(list+" data-remove") != (c.remove && !c.isClose) || has(list+" data-closed data-remove") != (c.remove && c.isClose) || has(list+" data-closed") != c.isClose {
				t.Errorf("%s %s: %s", kind, c.name, between(out, "data-material=", ">"))
			}
		}
	}
}
