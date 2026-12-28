package web

import (
	"strings"
	"testing"
)

// Jeder Schreibweg des Imports steht unter einer Regel; Schriften und Bibliothek nur für den Design-Administrator.
func TestDesignImportWritesAreGated(t *testing.T) {
	for path, want := range map[string]string{
		"/design/import/pack": permDesignEdit,
		"/design/import/font": permDesignAdmin,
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
