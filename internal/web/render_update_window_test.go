package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"pdh"
)

// Während eines Updates sind die Dateien neuer als das laufende Programm. Dann kommt auch bei einem fehlenden
// Feld der Hinweis statt „Template-Fehler“ – erkennbar an der Datei VERSION. Ohne Update bleibt der Fehler sichtbar.
func TestRenderDuringUpdate(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("web/templates", 0o755); err != nil {
		t.Fatal(err)
	}
	page := `{{define "content"}}davor {{.FeldDerNeuenVersion}}{{end}}`
	if err := os.WriteFile("web/templates/neu.gohtml", []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	tm := template.Must(template.New("base.gohtml").Parse(`<main>{{template "content" .}}</main>`))
	template.Must(tm.New("teil").Parse(`<p>{{.FeldDerNeuenVersion}}</p>`))
	h := &Handler{tmpl: tm}
	data := struct{ Lang string }{"de"}
	render := func() (*httptest.ResponseRecorder, *httptest.ResponseRecorder) {
		page, part := httptest.NewRecorder(), httptest.NewRecorder()
		h.render(page, "neu", data)
		h.renderFragment(part, "teil", data)
		return page, part
	}

	for _, disk := range []string{"", pdh.Version() + "\n"} { // keine Datei bzw. gleicher Stand: echter Fehler
		if disk != "" {
			if err := os.WriteFile("VERSION", []byte(disk), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		p, f := render()
		if p.Code != http.StatusInternalServerError || !strings.Contains(p.Body.String(), "Template-Fehler") || strings.Contains(p.Body.String(), "davor<") || strings.Contains(p.Body.String(), "<main>") {
			t.Fatalf("echter Fehler: nur die Meldung mit 500 erwartet (%q): %d %s", disk, p.Code, p.Body.String())
		}
		if !strings.Contains(f.Body.String(), "FeldDerNeuenVersion") {
			t.Fatalf("Teilseite verschluckt den echten Fehler: %s", f.Body.String())
		}
	}

	if err := os.WriteFile("VERSION", []byte("999.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, f := render()
	if p.Code != http.StatusServiceUnavailable || !strings.Contains(p.Body.String(), "wird gerade aktualisiert") ||
		strings.Contains(p.Body.String(), "davor") || strings.Contains(p.Body.String(), "Template-Fehler") {
		t.Fatalf("Seite im Update: %d %s", p.Code, p.Body.String())
	}
	if !strings.Contains(f.Body.String(), "wird gerade aktualisiert") || strings.Contains(f.Body.String(), "FeldDerNeuenVersion") {
		t.Fatalf("Teilseite im Update: %s", f.Body.String())
	}
}
