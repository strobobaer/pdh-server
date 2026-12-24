package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Verhalten von pdh-settings.js mit pdh-edit.js im kleinen DOM-Gerüst (testdata/settings_dom.js):
// Speichern und Verwerfen aus dem Menüband, Nachfrage beim Weggehen, Aktionsformulare ohne Schritte,
// alte Anker der Core-Einstellungen.
func TestSettingsScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	dir := filepath.Join("..", "..", "web", "static", "ui")
	out, err := exec.Command(node, filepath.Join("testdata", "settings_dom.js"),
		filepath.Join(dir, "pdh-settings.js"), filepath.Join(dir, "pdh-edit.js"),
		filepath.Join(dir, "pdh-save.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Jeder Text, den pdh-settings.js über T('…') holt, steht im Datenblock pdh-boot (frame_shared.gohtml)
// und in allen Übersetzungen – sonst sieht die Person in Englisch, Rumänisch, Türkisch oder Mazedonisch
// den deutschen Satz. (pdh-edit.js stammt aus 0.82.68 und ist noch nicht übersetzt – Bestand.)
func TestSettingsScriptTextsInBoot(t *testing.T) {
	shared, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_shared.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	cats := map[string]map[string]string{}
	for _, lang := range []string{"en", "ro", "tr", "mk"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		cats[lang] = m
	}
	re := regexp.MustCompile(`\bT\('([^']+)'\)`)
	n := 0
	for _, f := range []string{"pdh-settings.js", "pdh-raster.js", "pdh-save.js"} {
		for _, m := range re.FindAllStringSubmatch(uiFile(t, f), -1) {
			k := m[1]
			n++
			if !strings.Contains(string(shared), `"`+k+`" (t "`+k+`")`) {
				t.Errorf("%s: pdh-boot ohne Text %q", f, k)
			}
			for lang, c := range cats {
				if c[k] == "" {
					t.Errorf("%s: Übersetzung %s fehlt für %q", f, lang, k)
				}
			}
		}
	}
	if n < 6 {
		t.Fatalf("nur %d Texte gefunden – Muster passt nicht mehr", n)
	}
}
