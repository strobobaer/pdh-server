package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Das Bearbeiten-Formular eines Wartungsauftrags nutzt den Infra-Picker als
// Pflichtfeld: Ein Wartungsauftrag hat immer eine Anlage (wie beim Anlegen),
// deshalb gibt es kein „Leeren“, das beim Speichern still übergangen würde.
func TestMaintenanceTaskEditInfraPickerRequired(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := MaintenanceTaskDetailData{Task: MaintenanceTaskDetailView{ID: "t1", Title: "Kompressor", Status: "open",
		InfraID: "11111111-1111-1111-1111-111111111111", InfraName: "Halle 1 › Kompressor"}}
	out := renderPage(t, tmpl, "maintenance_detail", d)
	input := regexp.MustCompile(`<input type="hidden" id="md-infra"[^>]*>`).FindString(out)
	if input == "" {
		t.Fatal("verstecktes Feld md-infra fehlt")
	}
	for _, want := range []string{`name="infrastructure_id"`, `value="11111111-1111-1111-1111-111111111111"`,
		`data-initial="11111111-1111-1111-1111-111111111111"`} {
		if !strings.Contains(input, want) {
			t.Errorf("Feld md-infra ohne %s: %s", want, input)
		}
	}
	form := out[strings.Index(out, `id="md-edit"`):]
	form = form[:strings.Index(form, "</form>")]
	if strings.Contains(form, "clearInfraPicker") {
		t.Error("Formular bietet „Leeren“ der Anlage an, obwohl der Auftrag eine Anlage braucht")
	}
	// Pflichtfeld sichtbar markieren; erzwungen wird es am Server
	// (required wirkt bei type=hidden im Browser nicht).
	if !strings.Contains(form, `<label class="form-label">Anlage *</label>`) {
		t.Error("Anlage nicht als Pflichtfeld markiert")
	}
	if !strings.Contains(form, "Halle 1 › Kompressor") {
		t.Error("gewählte Anlage wird nicht angezeigt")
	}
}

// Ohne Anlage wird nicht gespeichert, sondern ein Hinweis gezeigt (vorher
// blieb die alte Anlage still stehen und es hieß „Gespeichert“).
func TestMaintenanceTaskEditWebRejectsEmptyInfra(t *testing.T) {
	h := &Handler{}
	form := url.Values{"title": {"Kompressor"}, "infrastructure_id": {""}, "priority": {"medium"}}
	req := httptest.NewRequest(http.MethodPost, "/maintenance/tasks/t1/edit-web", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.MaintenanceTaskEditWeb(rec, req) // h.maint ist nil: würde der Handler speichern, gäbe es eine Panik
	if !strings.Contains(rec.Body.String(), "Bitte eine Anlage wählen") {
		t.Fatalf("Hinweis fehlt: %s", rec.Body.String())
	}
	if rec.Header().Get("HX-Refresh") != "" {
		t.Error("Seite darf ohne Speichern nicht neu laden")
	}
}

// deptsWithin: Grundlage für Beteiligte ohne Bearbeiten-Recht – die neue Anlage
// darf in keiner Abteilung liegen, in der die bisherige nicht liegt.
func TestDeptsWithin(t *testing.T) {
	cases := []struct {
		inner, outer []string
		want         bool
	}{
		{nil, nil, true},
		{nil, []string{"a"}, false},
		{[]string{"a"}, nil, false},
		{[]string{"a"}, []string{"a", "b"}, true},
		{[]string{"a", "c"}, []string{"a", "b"}, false},
	}
	for _, c := range cases {
		if got := deptsWithin(c.inner, c.outer); got != c.want {
			t.Errorf("deptsWithin(%v, %v) = %v, erwartet %v", c.inner, c.outer, got, c.want)
		}
	}
}
