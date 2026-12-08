package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// „+“ an Auswahlfeldern (fieldsets_options.go, select_add.gohtml, pdh-select-add.js):
// Recht, Sperre, Vorlage und Skript ohne Datenbank.

func TestSelectAddGate(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	_, perm, _, _, hit := matchGate("POST", "/fieldsets/fields/"+id+"/options")
	if !hit || perm != permFieldsetsOptions {
		t.Errorf("POST /fieldsets/fields/{id}/options: Treffer %v Recht %q", hit, perm)
	}
	if permFieldsetsOptions != "fieldsets.options" {
		t.Errorf("Recht heißt %q", permFieldsetsOptions)
	}
	// fieldsets.manage allein reicht nicht für den Knopf (getrennt vergebbar)
	if _, perm, _, _, _ := matchGate("POST", "/fieldsets/fields/"+id+"/options"); perm == "fieldsets.manage" {
		t.Error("Auswahlwerte ergänzen darf nicht am Recht „Feldsätze verwalten“ hängen")
	}
}

func TestSelectAddOptionTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(canAdd bool) string {
		var b strings.Builder
		data := RecordFieldsData{
			Module: "infrastructure", ID: "r1", Edit: true, CanEdit: true, CanAddOption: canAdd,
			Sets: []*FieldSetView{{ID: "s1", Name: "Fahrzeug", Fields: []*FieldView{{
				ID: "f1", Name: "Antrieb", Type: "select", Value: "Diesel",
				Options: []FieldOptionView{{ID: "o1", Value: "Diesel"}, {ID: "o2", Value: "Elektro"}},
			}}}},
		}
		if err := tmpl.ExecuteTemplate(&b, "record-fields", data); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	with := render(true)
	for _, want := range []string{
		`data-opt-field="f1"`, `class="btn btn-small sel-add-btn"`, `data-add-url="/fieldsets/fields/f1/options"`,
		`data-add-perm="fieldsets.options"`, `title="Neuen Eintrag anlegen"`, `aria-label="Neuen Eintrag anlegen"`,
		`<option value="Diesel" selected>`, `name="f_f1"`,
	} {
		if !strings.Contains(with, want) {
			t.Errorf("mit Recht: %q fehlt", want)
		}
	}
	without := render(false)
	if strings.Contains(without, "sel-add-btn") || strings.Contains(without, "data-add-url") {
		t.Error("ohne Recht erscheint das „+“")
	}
	if !strings.Contains(without, `data-opt-field="f1"`) || !strings.Contains(without, `<option value="Elektro"`) {
		t.Error("das Auswahlfeld selbst muss auch ohne Recht da sein")
	}
}

func TestSelectAddScript(t *testing.T) {
	js := uiFile(t, "pdh-select-add.js")
	for _, want := range []string{"data-add-url", "data-opt-field", "pdhT('Neuen Eintrag anlegen')", "pdhT('Bitte einen Namen eingeben')", "pdhT('Nicht angelegt')", "new Event('change'"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-select-add.js ohne %q", want)
		}
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_shared.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	shared := string(b)
	if !strings.Contains(shared, `{{uiURL "pdh-select-add.js"}}`) {
		t.Error("frame_shared bindet pdh-select-add.js nicht ein")
	}
	for _, key := range []string{"Neuen Eintrag anlegen", "Name des neuen Eintrags", "Bitte einen Namen eingeben", "Anlegen", "Nicht angelegt"} {
		if !strings.Contains(shared, `"`+key+`" (t "`+key+`")`) {
			t.Errorf("pdh-boot ohne Text %q", key)
		}
	}
}
