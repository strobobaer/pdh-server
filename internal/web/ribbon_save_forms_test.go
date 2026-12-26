package web

import (
	"regexp"
	"strings"
	"testing"
)

// Vorgangs-Detailseiten haben „Speichern“ im Menüband (recSaveItems, ohne Standardgruppe): jede braucht ein Formular,
// das diese Taste erfasst (POST bzw. hx-post ohne data-band-action oder Zeilen .rec-edit), und pdh-std.js darf dafür
// nicht die Standardgruppe verlangen (Wartung meldete sonst „Keine Änderung zu speichern“).
func TestRibbonSaveHasForm(t *testing.T) {
	re := regexp.MustCompile(`<form[^>]*(hx-post=|method="(post|POST)")[^>]*>`)
	for _, f := range []string{"fault_detail.gohtml", "ticket_detail.gohtml", "task_detail.gohtml", "maintenance_detail.gohtml"} {
		src := readTemplate(t, f)
		ok := strings.Contains(src, `class="rec-edit"`)
		for _, form := range re.FindAllString(src, -1) {
			ok = ok || !strings.Contains(form, "data-band-action")
		}
		if !ok {
			t.Errorf("%s: „Speichern“ im Menüband ohne passendes Formular", f)
		}
	}
	if js := uiFile(t, "pdh-std.js"); !strings.Contains(js, "!saveKey()") {
		t.Error("pdh-std.js: Formulare müssen auch ohne Standardgruppe erfasst werden")
	}
}
