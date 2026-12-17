package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tplSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Das „+“ am Hersteller-/Lieferanten-Auswahlfeld (gemeinsames Fenster, pdh-masterdata.js) erscheint nur mit directory.edit
// (die Aufrufer übergeben CanAdd), und kein Aufrufer vergisst die Angabe.
func TestDirectoryPickerPlusNeedsRight(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(canAdd bool) string {
		var buf bytes.Buffer
		if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "directory-picker", map[string]any{
			"Label": "Hersteller", "TargetID": "dp-test", "CanAdd": canAdd}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	with, without := render(true), render(false)
	for _, w := range []string{"ti-plus", `data-md-add="partner"`, `data-md-target="dp-test"`} {
		if !strings.Contains(with, w) {
			t.Errorf("mit Recht fehlt %q", w)
		}
		if strings.Contains(without, w) {
			t.Errorf("ohne Recht wird %q ausgegeben", w)
		}
	}
	if !strings.Contains(without, `data-directory-picker`) {
		t.Error("die Auswahl selbst muss bleiben")
	}
	for _, f := range []string{"infra_detail", "inventory", "inventory_detail", "it", "it_detail"} {
		src := tplSource(t, f+".gohtml")
		if n := strings.Count(src, `{{template "directory-picker"`); n != strings.Count(src, `{{template "directory-picker" (dict "CanAdd" $.CanDirectoryEdit `) {
			t.Errorf("%s: nicht jeder Aufruf übergibt CanAdd (%d Aufrufe)", f, n)
		}
	}
}
