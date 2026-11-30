package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Im Baum gewählt, aber nicht als Chip übernommen: die Anlage geht beim Speichern
// nicht verloren (sf_infra_pick wird mitgelesen), für Vorgänge und Statistiken.
func TestSlideFromRequestReadsInfraPick(t *testing.T) {
	a := "11111111-1111-4111-8111-111111111111"
	b := "22222222-2222-4222-8222-222222222222"
	for _, kind := range []string{slideKindVorgaenge, slideKindStatsFaults} {
		for name, c := range map[string]struct {
			ids, pick string
			want      []string
		}{
			"nur Baum":      {"", b, []string{b}},
			"Chip und Baum": {a, strings.ToUpper(b), []string{a, b}},
			"Baum doppelt":  {a + "," + b, b, []string{a, b}},
			"ohne Auswahl":  {a, "", []string{a}},
			"alles leer":    {"", "", nil},
		} {
			form := url.Values{"kind": {kind}, "infra_ids": {c.ids}, "sf_infra_pick": {c.pick}}
			r := httptest.NewRequest("POST", "/terminal-slides", strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			s, _ := slideFromRequest(httptest.NewRecorder(), r)
			if strings.Join(s.InfraIDs, ",") != strings.Join(c.want, ",") {
				t.Errorf("%s/%s: Anlagen %v, erwartet %v", kind, name, s.InfraIDs, c.want)
			}
		}
	}
}

// Das Formular übernimmt die Wahl im Baum sofort als Chip (change am versteckten Feld);
// der überflüssige Knopf „Anlage hinzufügen“ ist weg.
func TestTerminalSlideFormPickerAddsOnChange(t *testing.T) {
	tmpl := loadTestTemplates(t)
	form := terminalSlideFormData{Slide: terminalSlide{ID: "a", Kind: slideKindVorgaenge, DurationSeconds: 15, Active: true},
		InfraLabels: "{}", MaxBody: slideMaxBody, MaxTitle: slideMaxTitle, MaxMB: 5}
	out := renderPage(t, tmpl, "terminal_slide_form", form)
	for _, want := range []string{`id="sf-infra-pick"`, `name="sf_infra_pick"`, `pick.addEventListener('change'`, `sfInfraAdd(name)`} {
		if !strings.Contains(out, want) {
			t.Errorf("Formular ohne %s", want)
		}
	}
	if strings.Contains(out, "Anlage hinzufügen") {
		t.Error("Knopf „Anlage hinzufügen“ ist noch da")
	}
}
