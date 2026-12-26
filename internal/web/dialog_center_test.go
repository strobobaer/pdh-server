package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Das gemeinsame Abfragefenster (pdh-dialog.js/.css) ist in beiden Rahmen eingebunden, bekommt Logo und Texte aus pdh-boot
// und nutzt die oberste Ebene des Browsers (natives dialog) statt eines mitscrollenden Bereichs.
func TestDialogWiring(t *testing.T) {
	shared := readTemplate(t, "widgets/frame_shared.gohtml")
	for _, s := range []string{`uiURL "pdh-dialog.js"`, `uiURL "pdh-dialog.css"`, `"brandLogo" .Brand.AppLogo`} {
		if !strings.Contains(shared, s) {
			t.Errorf("frame_shared.gohtml ohne %q", s)
		}
	}
	for _, k := range []string{"Bitte bestätigen", "Bestätigen", "Abbrechen", "Löschen", "Entfernen", "Sperren", "Verwerfen", "Trennen", "Ablehnen", "Zurücksetzen"} {
		if !strings.Contains(shared, `"`+k+`" (t "`+k+`")`) {
			t.Errorf("Text %q fehlt im Datenblock pdh-boot", k)
		}
	}
	js := uiFile(t, "pdh-dialog.js")
	for _, s := range []string{"createElement('dialog')", "showModal()", "document.body.appendChild(d)", "htmx:confirm", "data-pdh-confirm", "window.pdhConfirm", "textContent"} {
		if !strings.Contains(js, s) {
			t.Errorf("pdh-dialog.js ohne %q", s)
		}
	}
	if strings.Contains(js, "innerHTML") {
		t.Error("pdh-dialog.js darf keinen Text als HTML einsetzen")
	}
	css := uiFile(t, "pdh-dialog.css")
	for _, s := range []string{".pdh-ask{position:fixed;inset:0;margin:auto", "max-height:calc(100dvh", "overflow:auto", "prefers-reduced-motion", "pdh-ask-open", ".btn-danger"} {
		if s == ".btn-danger" {
			continue
		}
		if !strings.Contains(css, s) {
			t.Errorf("pdh-dialog.css ohne %q", s)
		}
	}
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`).MatchString(css) {
		t.Error("pdh-dialog.css: feste Farbwerte, bitte Variablen aus tokens.css")
	}
	// Dialog-Überlagerungen der Seiten bleiben fest im Fenster (nie position:absolute) und zentriert
	for _, f := range []string{"chat.gohtml", "connection_detail.gohtml", "inventory_detail.gohtml", "planner.gohtml", "widgets/completion_wizard.gohtml", "widgets/kvp.gohtml"} {
		src := readTemplate(t, f)
		m := regexp.MustCompile(`\.(chat-modal|cd-modal|ip-modal|pl-modal|cw-overlay|kvp-modal)\{[^}]*\}`).FindString(src)
		if m == "" || !strings.Contains(m, "position:fixed") || strings.Contains(m, "position:absolute") {
			t.Errorf("%s: Dialog-Überlagerung nicht position:fixed: %q", f, m)
		}
	}
}

// Kein neues confirm(): Rückfragen laufen ausdrücklich über data-pdh-confirm, hx-confirm, pdhConfirm (mit await/then)
// oder onsubmit="return pdhSubmitAsk(event, …)". Das Browserfenster window.confirm bleibt nur an diesen Stellen
// (Rückfall ohne pdh-dialog.js auf eigenständigen Seiten und in Logiktests; pdh-settings.js fragt mitten im Senden, pdh-book.js hält mit dem Fenster die laufende Buchung an
// und braucht die Antwort sofort). Neue Stellen nicht eintragen, sondern umstellen.
var allowedConfirm = map[string]int{
	"static/ui/pdh-designer-form.js":             1,
	"static/ui/pdh-designer-slide.js":            1,
	"static/ui/pdh-book.js":                      2,
	"static/ui/pdh-frame.js":                     1,
	"static/ui/pdh-protocol.js":                  1,
	"static/ui/pdh-raster.js":                    1,
	"static/ui/pdh-settings.js":                  1,
	"static/ui/pdh-signature.js":                 1,
	"static/ui/pdh-std.js":                       1,
	"static/ui/pdh-stocktake.js":                 1,
	"static/ui/pdh-time-manual.js":               1,
	"templates/widgets/completion_wizard.gohtml": 1,
	"templates/maint_lock.gohtml":                1, // Sperrseite ohne pdh-dialog.js
}

var confirmCall = regexp.MustCompile(`(^|[^A-Za-z0-9_$])confirm\s*\(`)

// In Go-Dateien nur Skripttext (window.confirm(, „return confirm(“), nicht Go-Methoden namens confirm.
var confirmInGo = regexp.MustCompile(`window\.confirm\s*\(|[" ;{!]confirm\s*\(`)

func TestNoNewConfirmCalls(t *testing.T) {
	found := map[string]int{}
	root := filepath.Join("..", "..", "web")
	for _, dir := range []string{filepath.Join(root, "templates"), filepath.Join(root, "static", "ui"), "."} {
		err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			n := fi.Name()
			if fi.IsDir() || strings.HasSuffix(n, "_test.go") || strings.HasSuffix(n, ".test.mjs") ||
				!(strings.HasSuffix(n, ".gohtml") || strings.HasSuffix(n, ".js") || (dir == "." && strings.HasSuffix(n, ".go"))) ||
				strings.Contains(filepath.ToSlash(p), "testdata/") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue
				}
				re := confirmCall
				if strings.HasSuffix(n, ".go") {
					re = confirmInGo
				}
				if c := len(re.FindAllString(line, -1)); c > 0 {
					rel, _ := filepath.Rel(root, p)
					found[filepath.ToSlash(rel)] += c
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for f, n := range found {
		if n > allowedConfirm[f] {
			t.Errorf("%s: %d× confirm( (erlaubt %d) – data-pdh-confirm, pdhConfirm oder pdhSubmitAsk nutzen", f, n, allowedConfirm[f])
		}
	}
	js := uiFile(t, "pdh-dialog.js")
	if regexp.MustCompile(`window\.confirm\s*=|window\.event`).MatchString(js) {
		t.Error("pdh-dialog.js: window.confirm nicht ersetzen und keine Ereignisse erneut auslösen")
	}
	if !strings.Contains(js, "window.pdhSubmitAsk") {
		t.Error("pdh-dialog.js ohne pdhSubmitAsk")
	}
}

// Logiktest des Abfragefensters ohne Browser (nur wenn node vorhanden ist).
func TestDialogNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-dialog.test.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// Jede eigenständige Seite, die (auch über eingebundene Vorlagen) eine PDH-Rückfrage nutzt, lädt pdh-dialog.js;
// sonst läuft die Aktion ungefragt.
func TestConfirmPagesLoadDialog(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "web", "templates", "*.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	widgets, _ := filepath.Glob(filepath.Join("..", "..", "web", "templates", "widgets", "*.gohtml"))
	src, defines, file := map[string]string{}, map[string]string{}, map[string]string{}
	define := regexp.MustCompile(`\{\{-?\s*define\s+"([^"]+)"`)
	include := regexp.MustCompile(`\{\{-?\s*(?:template|block)\s+"([^"]+)"`)
	for _, f := range append(files, widgets...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src[f] = string(b)
		// je define-Block (bis zum nächsten), damit nicht die ganze Datei als eingebunden zählt
		m := define.FindAllStringSubmatchIndex(src[f], -1)
		for i, x := range m {
			end := len(src[f])
			if i+1 < len(m) {
				end = m[i+1][0]
			}
			if name := src[f][x[2]:x[3]]; name != "content" {
				defines[name], file[name] = src[f][x[0]:end], f
			}
		}
	}
	// der allgemeine Knopf (action_buttons.gohtml) fragt nur, wenn der Aufrufer „Confirm“ übergibt
	uses := regexp.MustCompile(`data-pdh-confirm=|pdhSubmitAsk\(|\(dict [^\n]*"Confirm" `)
	const generic = `data-pdh-confirm="{{.Confirm}}"`
	pages := 0
	for _, f := range files {
		if !strings.Contains(strings.ToLower(src[f]), "<!doctype") {
			continue
		}
		pages++
		seen, asks, loads := map[string]bool{}, "", false
		type part struct{ from, body string }
		todo := []part{{f, src[f]}}
		for len(todo) > 0 {
			cur := todo[0]
			todo = todo[1:]
			if uses.MatchString(strings.ReplaceAll(cur.body, generic, "")) {
				asks = cur.from
			}
			loads = loads || strings.Contains(cur.body, "pdh-dialog.js")
			for _, m := range include.FindAllStringSubmatch(cur.body, -1) {
				if d, ok := defines[m[1]]; ok && !seen[m[1]] {
					seen[m[1]] = true
					todo = append(todo, part{file[m[1]], d})
				}
			}
		}
		if asks != "" && !loads {
			t.Errorf("%s: Rückfrage in %s, aber pdh-dialog.js wird nicht geladen", filepath.Base(f), filepath.Base(asks))
		}
	}
	if pages == 0 {
		t.Fatal("keine eigenständigen Seiten gefunden")
	}
}

// Nachladende Karten mit Rückfrage fragen nicht ab, solange die Frage offen ist.
func TestConfirmCardsPauseWhileAsking(t *testing.T) {
	for _, name := range []string{"ha.gohtml", "esppdh_build.gohtml", "os_update_card.gohtml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", name))
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`hx-trigger="every \ds \[!document\.documentElement\.classList\.contains\('pdh-ask-open'\)\]"`).Match(b) {
			t.Errorf("%s: Abruf läuft bei offener Rückfrage weiter", name)
		}
	}
}
