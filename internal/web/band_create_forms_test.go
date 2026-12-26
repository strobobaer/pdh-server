package web

import (
	"regexp"
	"testing"
)

// „Speichern“ im Menüband darf nichts anlegen; „Zeitraum ändern“ beim geplanten Stillstand ist dagegen Bearbeiten.
func TestBandSaveCreateForms(t *testing.T) {
	for _, c := range []struct{ file, action, mark string }{
		{"widgets/project_milestones.gohtml", `/projects/{{.ProjectID}}/milestones"`, "data-band-action"},
		{"project_detail.gohtml", `/projects/{{.Project.ID}}/members"`, "data-band-action"},
		{"kvp_detail.gohtml", `/kvp/{{$k.ID}}/actions"`, "data-band-action"},
		{"widgets/planned_stop.gohtml", `{{.Base}}/period" style="display:flex`, "data-band-save"},
	} {
		src := readTemplate(t, c.file)
		var tag string
		for _, m := range regexp.MustCompile(`<form\b(?:\{\{[^}]*\}\}|[^>{])*(?:\{\{[^}]*\}\}(?:\{\{[^}]*\}\}|[^>{])*)*>`).FindAllString(src, -1) {
			if regexp.MustCompile(regexp.QuoteMeta(c.action)).MatchString(m) {
				tag = m
			}
		}
		if !regexp.MustCompile(regexp.QuoteMeta(c.mark)).MatchString(tag) {
			t.Errorf("%s: Formular %s ohne %s: %q", c.file, c.action, c.mark, tag)
		}
	}
	ha := readTemplate(t, "widgets/ha.gohtml")
	for _, s := range []string{`every 5s [!document.documentElement.classList.contains('pdh-ask-open')]`, `hx-on::before-swap="if(document.documentElement.classList.contains('pdh-ask-open'))event.detail.shouldSwap=false"`} {
		if !regexp.MustCompile(regexp.QuoteMeta(s)).MatchString(ha) {
			t.Errorf("widgets/ha.gohtml: lädt während einer Rückfrage nach (%q fehlt)", s)
		}
	}
}
