package web

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

// Jeder Schreibweg des Imports steht unter einer Regel; Schriften und Bibliothek nur für den Design-Administrator.
func TestDesignImportWritesAreGated(t *testing.T) {
	for path, want := range map[string]string{
		"/design/import/pack":                                  permDesignEdit,
		"/design/import/font":                                  permDesignAdmin,
		"/design/import/fonts/" + testSlideDocID + "/active":   permDesignAdmin,
		"/design/import/fonts/" + testSlideDocID + "/delete":   permDesignAdmin,
		"/design/import/library/" + testSlideDocID + "/delete": permDesignAdmin,
	} {
		if _, perm, _, _, ok := matchGate("POST", path); !ok || perm != want {
			t.Errorf("POST %s: Recht %q statt %q", path, perm, want)
		}
	}
	if _, _, typ, id, ok := matchGate("POST", "/design/d/"+testSlideDocID+"/block"); !ok || typ == "" || id != testSlideDocID {
		t.Errorf("block: Datensatz = %q/%q", typ, id)
	}
}

func TestDesignImportPageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := designImportData{BaseData: BaseData{Lang: "de", Page: designImportPage, NewFrame: true}, CanSlide: true, CanLib: true,
		Fonts: []designFontRow{
			{ID: "a", Key: "f0123456789ab", Name: "Neu", License: "<script>x</script>", LicenseURL: "https://example.org/ofl", KB: 40, Missing: []string{"Türkisch"}},
			{ID: "b", Key: "f0123456789ac", Name: "Alt", Active: true, Accepted: true, Bold: true}},
		Blocks: []designLibRow{{ID: "c", Name: "Kopf", Info: "3 Objekte"}}, Styles: []designLibRow{{ID: "d", Name: "Titel"}}}
	out := renderPage(t, tmpl, "design_import", d)
	for _, want := range []string{`action="/design/import/pack"`, `action="/design/import/font"`, `/design/import/fonts/a/active`, `/design/import/fonts/b/delete`,
		`/design/import/library/c/delete`, "Es fehlen Buchstaben für", "gesperrt", "Ausschalten", "3 Objekte", "&lt;script&gt;"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Contains(out, `href="https://example.org`) || strings.Contains(out, "<script>x") {
		t.Error("Angaben aus der Schriftdatei nur als Text zeigen")
	}
	d.CanLib = false
	if out = renderPage(t, tmpl, "design_import", d); strings.Contains(out, `/design/import/font"`) || strings.Contains(out, "/design/import/fonts/") || !strings.Contains(out, `action="/design/import/pack"`) {
		t.Error("ohne Design-Administrator keine Schriften und kein Löschen")
	}
}

// Fehlt eine Sprache nur im Fettschnitt, zählt sie als fehlend. Ein vorbehaltener Name erscheint nur als Herkunft.
func TestDesignFontMissingCountsBold(t *testing.T) {
	inter, err := os.ReadFile("../modules/protocol/fonts/inter-bold.ttf")
	if err != nil {
		t.Fatal(err)
	}
	if m := designFontMissing(inter, nil); len(m) != 0 {
		t.Errorf("Inter: %v", m)
	}
	poor := goregular.TTF
	alone := designFontMissing(poor, nil)
	if got := designFontMissing(inter, poor); strings.Join(got, ",") != strings.Join(alone, ",") {
		t.Errorf("Fettschnitt: %v statt %v", got, alone)
	}
	if got := designFontMissing(inter, []byte("kaputt")); len(got) != len(fontLanguages) {
		t.Errorf("nicht lesbar: %v", got)
	}
	if designFontLabel("de", "X", false) != "X" || designFontLabel("de", "X", true) != "Eigene Schrift auf Basis von X" {
		t.Error("Anzeigename")
	}
}

// Keine Seite meldet „Roboto“ oder „Inter“ global an: Altbestand mit diesen Namen in der Schriftliste sähe sonst anders aus.
func TestSlideFontsUseOwnFamilies(t *testing.T) {
	css, err := os.ReadFile("../../web/static/vendor/fonts/pdh-folien.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(css), "\n") {
		if strings.Contains(l, "font-family:") && !strings.Contains(l, "'PDH Inter'") && !strings.Contains(l, "'PDH Roboto'") {
			t.Errorf("fremder Name: %s", l)
		}
	}
	for _, name := range []string{"screensaver", "terminal", "design_slide", "design_form", "design_check", "terminal_slide_form"} {
		b, err := os.ReadFile("../../web/templates/" + name + ".gohtml")
		if err != nil {
			t.Fatal(err)
		}
		if s := string(b); strings.Contains(s, "fonts/roboto.css") || strings.Contains(s, "fonts/inter.css") || !strings.Contains(s, "fonts/pdh-folien.css") {
			t.Errorf("%s: Schriften nicht unter eigenem Namen eingebunden", name)
		}
	}
}
