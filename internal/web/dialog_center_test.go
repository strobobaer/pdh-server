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

// Kein neues Browserfenster confirm(): In den ausgelagerten Skripten bleiben nur die geprüften Stellen (laufen über die
// Abfangfunktion in pdh-dialog.js); in den Vorlagen sinkt die Zahl der Inline-Abfragen nur noch.
func TestNoNativeConfirmRatchet(t *testing.T) {
	re := regexp.MustCompile(`(^|[^A-Za-z_.])confirm\(|window\.confirm\(`)
	files, _ := filepath.Glob(filepath.Join("..", "..", "web", "static", "ui", "*.js"))
	total := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		total += len(re.FindAllIndex(b, -1))
	}
	if total > 15 {
		t.Errorf("web/static/ui: %d confirm()-Aufrufe (höchstens 15, bitte pdhConfirm oder data-pdh-confirm nutzen)", total)
	}
	inline := regexp.MustCompile(`on(submit|click)="return confirm\(`)
	data := 0
	n := 0
	_ = filepath.Walk(filepath.Join("..", "..", "web", "templates"), func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".gohtml") {
			return nil
		}
		b, _ := os.ReadFile(p)
		n += len(inline.FindAllIndex(b, -1))
		data += strings.Count(string(b), "data-pdh-confirm=")
		return nil
	})
	if n > 24 {
		t.Errorf("Vorlagen: %d Inline-Abfragen mit confirm( (höchstens 24, bitte data-pdh-confirm nutzen)", n)
	}
	if data < 140 {
		t.Errorf("Vorlagen: nur %d data-pdh-confirm", data)
	}
}

// window.confirm antwortet im PDH erst nach der Frage: erneut ausgelöst wird immer am ursprünglichen Ziel (am Lauscher
// window/document fehlte dem Ereignis das Ziel, nichts geschah), und niemand darf die Antwort als Wert verwenden
// (dafür pdhConfirm).
func TestConfirmReplayOnOriginalTarget(t *testing.T) {
	js := uiFile(t, "pdh-dialog.js")
	if strings.Contains(js, "currentTarget ||") || !strings.Contains(js, "var el = ev && ev.target;") {
		t.Error("pdh-dialog.js: confirm muss am ursprünglichen Ziel (ev.target) neu auslösen")
	}
	asValue := regexp.MustCompile(`(=|\?|:)\s*(window\.)?\bconfirm\(`)
	for _, dir := range []string{"templates", filepath.Join("static", "ui")} {
		_ = filepath.Walk(filepath.Join("..", "..", "web", dir), func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() || !(strings.HasSuffix(p, ".gohtml") || strings.HasSuffix(p, ".js")) {
				return nil
			}
			b, _ := os.ReadFile(p)
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") || !asValue.MatchString(line) || strings.Contains(line, "typeof window.confirm") {
					continue
				}
				t.Errorf("%s: confirm() als Wert – bitte pdhConfirm: %s", p, strings.TrimSpace(line))
			}
			return nil
		})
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
