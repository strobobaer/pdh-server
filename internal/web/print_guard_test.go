package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// goFuncs: der Quelltext jeder Funktion des Pakets (ohne Tests), Name → Text.
func goFuncs(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("keine Quelldateien", err)
	}
	head := regexp.MustCompile(`(?m)^func (?:\([^)]*\) )?(\w+)`)
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		at := head.FindAllStringSubmatchIndex(src, -1)
		for i, m := range at {
			end := len(src)
			if i+1 < len(at) {
				end = at[i+1][0]
			}
			out[src[m[2]:m[3]]] += src[m[0]:end]
		}
	}
	return out
}

var printRouteCall = regexp.MustCompile(`h\.printRoute\(r, "([^"]+)", h\.(\w+)\)`)

// Nichts druckt an der Vorschau vorbei: Der Browser druckt nur aus pdh-print.js, eine PDF kommt nur über printRoute, und
// Drucker spricht nur die bekannte Liste von Funktionen an.
func TestPrintOnlyViaPreview(t *testing.T) {
	// 1. print() im Browser
	call := regexp.MustCompile(`(?:window|\bW|self|contentWindow|parent|top)\.print\s*\(|[^.\w]print\(\)`)
	root := filepath.Join("..", "..", "web")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "vendor" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(p); ext != ".js" && ext != ".gohtml" && ext != ".html" || d.Name() == "pdh-print.js" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if call.MatchString(line) {
				t.Errorf("%s:%d druckt selbst – pdhPrint.page() oder die Leiste der Druckvorschau nehmen", filepath.ToSlash(p), i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. PDF als Antwort
	funcs := goFuncs(t)
	routed := map[string]bool{}
	for _, body := range funcs {
		for _, m := range printRouteCall.FindAllStringSubmatch(body, -1) {
			routed[m[2]] = true
		}
		if strings.Contains(body, "window.print(") {
			t.Error("window.print() im Go-Quelltext")
		}
	}
	pdf := regexp.MustCompile(`"Content-Type", "application/pdf"|stServe\(w`)
	allowed := map[string]string{
		"printFile":              "Baustein selbst (Speichern der Etiketten)",
		"stServe":                "Hilfsfunktion der Inventurunterlagen",
		"formServe":              "Hilfsfunktion der Scheine",
		"docSpecialPreview":      "Hilfsfunktion der Vorlagen-Vorschau",
		"serveStocktakeFile":     "Hilfsfunktion der Inventurunterlagen (abgelegte Datei)",
		"serveStocktakeUnstored": "Hilfsfunktion der Inventurunterlagen",
	}
	for name, body := range funcs {
		if pdf.MatchString(body) && !routed[name] && allowed[name] == "" {
			t.Errorf("%s liefert eine PDF, ist aber nicht mit printRoute eingehängt", name)
		}
	}
	for name := range allowed {
		if _, ok := funcs[name]; !ok {
			t.Errorf("Ausnahme %s gibt es nicht mehr", name)
		}
	}

	// 3. Senden an Drucker
	send := regexp.MustCompile(`\b(?:rawSend|sendToNetworkPrinter|ippPrintPDF)\(`)
	senders := map[string]string{
		"rawSend": "Baustein", "sendToNetworkPrinter": "Baustein", "ippPrintPDF": "Baustein",
		"printLabelOutput": "nach der Bestätigung, je Kennung einmal", "printConfirm": "nach der Bestätigung, je Kennung einmal",
		"deliverPrint": "automatische Zustellung von Protokollen", "deliverFormPrint": "automatische Zustellung von Formularen",
		"PrinterTestWeb": "Testdruck der Druckerverwaltung",
	}
	for name, body := range funcs {
		if send.MatchString(body) && senders[name] == "" {
			t.Errorf("%s sendet an einen Drucker, ohne über printOnce zu gehen", name)
		}
	}
	for name := range senders {
		if !send.MatchString(funcs[name]) {
			t.Errorf("Ausnahme %s sendet nicht mehr", name)
		}
	}
	for _, name := range []string{"printLabelOutput", "printConfirm"} {
		if !strings.Contains(funcs[name], "h.printOnce(") {
			t.Errorf("%s sendet ohne printOnce", name)
		}
	}
}

// Jeder mit printRoute eingehängte Weg steht in printConfirmRe: Sonst greifen beim „Drucken“ die Regeln für schreibende
// Wege, obwohl nichts geändert wird.
func TestPrintRoutesKnown(t *testing.T) {
	const id = "0a1b2c3d-0a1b-4c2d-8e3f-0a1b2c3d4e5f"
	n := 0
	for _, body := range goFuncs(t) {
		for _, m := range printRouteCall.FindAllStringSubmatch(body, -1) {
			n++
			p := strings.NewReplacer("{rev}", "3", "{kind}", "ticket", "{doc}", "vertrag").Replace(m[1])
			p = regexp.MustCompile(`\{\w+\}`).ReplaceAllString(p, id) + printConfirmSuffix
			if !isPrintConfirm("POST", p) {
				t.Errorf("%s fehlt in printConfirmRe", m[1])
			}
			if isPrintConfirm("GET", p) || isPrintConfirm("POST", strings.TrimSuffix(p, printConfirmSuffix)) || isPrintConfirm("POST", p+"/x") {
				t.Errorf("%s: printConfirmRe trifft zu viel", m[1])
			}
			if _, _, _, _, ok := matchGate("POST", p); ok {
				t.Errorf("%s: die Bestätigung braucht dieselben Rechte wie die Vorschau, nicht die einer Schreibregel", m[1])
			}
		}
	}
	if n < 15 {
		t.Errorf("nur %d Wege gefunden", n)
	}
	for _, p := range []string{"/lab/" + id + "/protocol", "/documents/" + id + "/drucken", "/admin/printers/" + id + "/drucken"} {
		if isPrintConfirm("POST", p) {
			t.Errorf("%s ist keine Bestätigung eines Ausdrucks", p)
		}
	}
}

// Ausdruck einer Seite: Gespeicherte Angaben bleiben, leere Formulare fallen weg, die Filterzeile nennt nur angewandte Filter.
func TestPrintPaperScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-print.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "print_paper.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Aufträge der Vorschau im Browser: verlorene Antwort, Erneut drucken, Abbrechen beim Senden, Teilstand bei DYMO.
func TestPrintOrdersScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-print.js")
	dymo := filepath.Join("..", "..", "web", "templates", "widgets", "dymo_connect.gohtml")
	if out, err := exec.Command(node, filepath.Join("testdata", "print_orders.js"), js, dymo).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
