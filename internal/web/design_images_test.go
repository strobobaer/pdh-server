package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Zeilenumbruch im Freitext des Etiketts (Alt+Enter im Designer, 0.82.371).
func TestLabelFreitextZeilenumbruch(t *testing.T) {
	// Ohne Umbruch bleibt alles wie bisher.
	if got := labelTextSafe("  Hallo\tWelt "); got != printSafe("  Hallo\tWelt ") {
		t.Errorf("ohne Umbruch verändert: %q", got)
	}
	// Mit Umbruch: Zeilen bleiben, Ränder und leere Zeilen am Ende fallen weg, höchstens 4 Zeilen.
	if got := printSafeNL("  eins \r\n zwei\n\n"); got != "eins\nzwei" {
		t.Errorf("printSafeNL = %q", got)
	}
	if got := printSafeNL("a\nb\nc\nd\ne\nf"); got != "a\nb\nc\nd e f" {
		t.Errorf("Obergrenze: %q", got)
	}

	e := labelElement{Key: "text", Text: "Zeile 1\nZeile 2", Lines: 1, W: 40, H: 6}
	txt := e.text(labelItem{})
	if txt != "Zeile 1\nZeile 2" {
		t.Fatalf("text() = %q", txt)
	}
	if e.lineCount(txt) != 2 {
		t.Errorf("lineCount = %d", e.lineCount(txt))
	}
	// Ein Text ohne Umbruch behält die eingestellte Zeilenzahl (auch 0 und 1).
	for _, l := range []int{0, 1, 3} {
		if got := (labelElement{Lines: l}).lineCount("abc"); got != l {
			t.Errorf("Zeilen %d -> %d", l, got)
		}
	}
	// Andere Felder verlieren ihre Umbrüche weiterhin.
	n := labelElement{Key: "name"}.text(labelItem{Name: "a\nb"})
	if strings.Contains(n, "\n") {
		t.Errorf("Name mit Umbruch: %q", n)
	}
	// ZPL: fester Umbruch als \& im Feldblock, gefährliche Zeichen bleiben entschärft.
	if got := zplTextNL("a^b\nc~d"); got != `a b\&c-d` {
		t.Errorf("zplTextNL = %q", got)
	}
}

func TestDesignImageRef(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	ok := map[string][2]string{
		"brand:app": {"brand", "app"}, "brand:login_bg": {"brand", "login_bg"},
		"asset:" + id: {"asset", id}, "file:" + strings.ToUpper(id): {"file", id},
	}
	for in, want := range ok {
		if k, v := imageRef(in); k != want[0] || v != want[1] {
			t.Errorf("%q -> %q %q", in, k, v)
		}
	}
	for _, in := range []string{"", "brand:", "brand:../x", "brand:other", "asset:1", "file:../../etc/passwd", "path:/etc/passwd",
		"asset:" + id + "x", "http://x/y.png", "asset"} {
		if k, v := imageRef(in); k != "" || v != "" {
			t.Errorf("%q wurde angenommen: %q %q", in, k, v)
		}
	}
}

func TestDesignNodeLogicNlImage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden – Logiktests übersprungen")
	}
	for _, f := range []string{"pdh-designer-nl.test.mjs", "pdh-designer-image.test.mjs"} {
		out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", f)).CombinedOutput()
		if err != nil {
			t.Fatalf("node --test %s: %v\n%s", f, err, out)
		}
	}
}

// Die Seiten der Designer laden Alt+Enter und Bildauswahl vor der Leiste; die Dateien tragen keine Vorlagen-Syntax.
func TestDesignNlImageWired(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "insert_bar.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i1, i2, i3 := strings.Index(s, `uiURL "pdh-designer-nl.js"`), strings.Index(s, `uiURL "pdh-designer-image.js"`), strings.Index(s, `uiURL "pdh-designer-insert.js"`)
	if i1 < 0 || i2 < i1 || i3 < i2 {
		t.Errorf("Reihenfolge der Skripte: nl %d, image %d, insert %d", i1, i2, i3)
	}
}
