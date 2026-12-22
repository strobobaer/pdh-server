package web

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

// Die Prüfseite bindet Zeichenfunktion, Kern, Kern-Stil und Verbindungsskript über uiURL ein.
func TestDesignCheckEmbedsCore(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "design_check.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"pdh-slide-draw.js", "pdh-designer.js", "pdh-designer-check.js", "pdh-designer.css", "pdh-design-wp.css"} {
		if !strings.Contains(string(b), `{{uiURL "`+f+`"}}`) {
			t.Errorf("design_check.gohtml bindet %s nicht ein", f)
		}
		if _, err := os.Stat(filepath.Join("..", "..", "web", "static", "ui", f)); err != nil {
			t.Errorf("%s fehlt", f)
		}
	}
}

// Die Schriftschlüssel des Dokumentmodells, der Zeichenfunktion und der Folien-Textstile sind dieselben.
func TestDesignFontKeysAgree(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-slide-draw.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)var FONTS = \{(.*?)\};`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("FONTS nicht gefunden")
	}
	var js []string
	for _, k := range regexp.MustCompile(`(?m)^\s*(\w+):`).FindAllStringSubmatch(m[1], -1) {
		js = append(js, k[1])
	}
	var goKeys []string
	goKeys = append(goKeys, document.FontKeys...)
	sort.Strings(js)
	sort.Strings(goKeys)
	if strings.Join(js, ",") != strings.Join(goKeys, ",") {
		t.Errorf("Schriften: Zeichenfunktion %v, Dokumentmodell %v", js, goKeys)
	}
	var sf []string
	for _, f := range slideTextFonts {
		sf = append(sf, f.Key)
	}
	sort.Strings(sf)
	if strings.Join(sf, ",") != strings.Join(goKeys, ",") {
		t.Errorf("Schriften: Folien-Textstile %v, Dokumentmodell %v", sf, goKeys)
	}
}
