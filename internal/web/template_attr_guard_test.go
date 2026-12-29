package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// html/template wertet auch data-Attribute nach ihrem Namen: „data-profile“ gilt als Adresse (JSON darin wird zu „#ZgotmplZ“),
// „data-on…“ als JavaScript (aus true wird " true "), „data-style“ als CSS. Solche Namen darf eine Vorlage nicht für andere
// Werte benutzen (Browserprüfung 28.12.2026: Prüfseite des Designers leer, Rufbereitschaft beim Bearbeiten verloren).

var dataAttrRe = regexp.MustCompile(`\sdata-([a-z0-9-]+)="[^"{]*\{\{`)

// Namen, die html/template als Adresse, CSS oder HTML wertet (attr.go, attrTypeMap), ohne die üblichen für echte Adressen.
var trickyDataAttr = map[string]bool{"action": true, "archive": true, "background": true, "cite": true, "classid": true, "codebase": true,
	"data": true, "formaction": true, "longdesc": true, "manifest": true, "poster": true, "profile": true, "usemap": true, "xmlns": true,
	"style": true, "srcset": true, "srcdoc": true}

// Geprüft und unschädlich.
var trickyDataAttrOK = map[string]string{
	"widgets/snmp.gohtml profile": "Kennung (UUID) ohne Doppelpunkt",
	"screensaver.gohtml style":    "ein Wort (fiori/fluent)",
}

func trickyAttr(name string) bool {
	if trickyDataAttr[name] || strings.HasPrefix(name, "on") {
		return true
	}
	// „src“, „uri“ und „url“ zählen irgendwo im Namen (auch in „security“): erlaubt nur als eigenes Wort
	for _, w := range []string{"src", "uri", "url"} {
		if strings.Contains(name, w) && !strings.Contains("-"+name+"-", "-"+w+"-") {
			return true
		}
	}
	return false
}

func TestTemplateDataAttrNames(t *testing.T) {
	root := filepath.Join("..", "..", "web", "templates")
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".gohtml" {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range dataAttrRe.FindAllStringSubmatch(string(src), -1) {
			if !trickyAttr(m[1]) {
				continue
			}
			key := rel + " " + m[1]
			seen[key] = true
			if trickyDataAttrOK[key] == "" {
				t.Errorf("%s: data-%s deutet html/template um – anderen Namen nehmen", rel, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key := range trickyDataAttrOK {
		if !seen[key] {
			t.Errorf("Ausnahme %q gibt es nicht mehr", key)
		}
	}
}

func TestDesignCheckProfileReadable(t *testing.T) {
	out := renderPage(t, loadTestTemplates(t), "design_check", designCheckData{ProfileJSON: `{"kind":"slide"}`, DefJSON: "{}", ScreenJSON: "{}"})
	if strings.Contains(out, "ZgotmplZ") || !strings.Contains(out, `data-dc-profile="{&#34;kind&#34;:&#34;slide&#34;}"`) {
		t.Error("Profil der Prüfseite nicht lesbar")
	}
}
