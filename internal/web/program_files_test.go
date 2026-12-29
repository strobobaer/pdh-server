package web

import (
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh"
)

// newerSourceTree stellt den Arbeitsordner während eines Updates nach: Der Quellordner ist schon weiter, alle
// Vorlagen verlangen eine Funktion, die dieses Programm nicht kennt, und es gibt eine neue Migration.
func newerSourceTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	err := fs.WalkDir(pdh.Files(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return os.WriteFile(to, []byte(`{{railLabelDerNeuenVersion .}}`), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"VERSION": "999.0.0\n", "migrations/9999_neu.up.sql": "SELECT 1/0;"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Beim Update steht der Quellordner auf dem neuen Stand, bevor das neue Programm getauscht ist. Ein Neustart des
// bisherigen Programms in dieser Zeit muss gelingen und Seiten zeigen (Testverbund 0.82.487 → 0.82.492).
func TestOldProgramRunsWithNewerSourceTree(t *testing.T) {
	t.Chdir(newerSourceTree(t))
	tm, err := LoadTemplates()
	if err != nil {
		t.Fatalf("das Programm startet mit einem neueren Quellordner nicht: %v", err)
	}
	for _, name := range []string{"base.gohtml", "frame.gohtml"} {
		if tm.Lookup(name) == nil {
			t.Errorf("Rahmen %s fehlt", name)
		}
	}
	pages, err := fs.Glob(pdh.Files(), "web/templates/*.gohtml")
	if err != nil || len(pages) < 50 {
		t.Fatalf("eingebettete Seiten: %d, %v", len(pages), err)
	}
	for _, p := range pages {
		c := template.Must(tm.Clone())
		if _, err := parsePages(c, strings.TrimPrefix(p, templateDir)); err != nil && !strings.HasSuffix(p, "/setup.gohtml") { // setup: eigene Funktionen (internal/setup)
			t.Errorf("Seite %s: %v", p, err)
		}
	}
	if _, err := (&Handler{}).globalDashboardTemplate(httptest.NewRequest(http.MethodGet, "/global", nil)); err != nil {
		t.Errorf("Leitstand: %v", err)
	}
	for _, l := range supportedLangs {
		if l.Code == defaultLang {
			continue
		}
		if b, err := fs.ReadFile(pdh.Files(), "web/i18n/"+l.Code+".json"); err != nil || !strings.HasPrefix(strings.TrimSpace(string(b)), "{") {
			t.Errorf("Übersetzung %s: %v", l.Code, err)
		}
	}
	if _, err := fs.Stat(pdh.Migrations(), "9999_neu.up.sql"); err == nil {
		t.Error("das Programm sieht eine Migration, die es nicht kennt")
	}
}

// Ein echter Vorlagenfehler bleibt sichtbar, auch wenn die Datei VERSION daneben schon neuer ist. Der Test nutzt
// den Entwicklungsschalter – damit kommen die Vorlagen von der Platte.
func TestDevFilesSwitchAndRealTemplateError(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "web", "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"VERSION": "999.0.0\n", "web/templates/gut.gohtml": `{{define "content"}}von der Platte{{end}}`,
		"web/templates/fehler.gohtml": `{{define "content"}}davor {{.FehlendesFeld}}{{end}}`} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	tm := template.Must(template.New("base.gohtml").Parse(`<main>{{template "content" .}}</main>`))
	template.Must(tm.New("teil").Parse(`<p>{{.FehlendesFeld}}</p>`))
	h := &Handler{tmpl: tm}
	data := struct{ Lang string }{"de"}
	render := func(page string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.render(w, page, data)
		return w
	}
	if w := render("gut"); w.Code != http.StatusInternalServerError {
		t.Fatalf("ohne Schalter von der Platte gelesen: %d %s", w.Code, w.Body.String())
	}
	t.Setenv(pdh.DevFilesEnv, dir)
	t.Setenv("PDH_SERVER_ENV", "Production ")
	if w := render("gut"); w.Code != http.StatusInternalServerError || pdh.DevFilesIgnored() != dir || pdh.FilesSource() != "im Programm" {
		t.Fatalf("Entwicklungsschalter wirkt im Betrieb: %d %s", w.Code, w.Body.String())
	}
	t.Setenv("PDH_SERVER_ENV", "development")
	if w := render("gut"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "von der Platte") {
		t.Fatalf("Entwicklungsschalter wirkt nicht: %d %s", w.Code, w.Body.String())
	}
	if w := render("fehler"); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "Template-Fehler") || strings.Contains(w.Body.String(), "<main>") {
		t.Fatalf("nur die Meldung mit 500 erwartet: %d %s", w.Code, w.Body.String())
	}
	if w := render("fehlt"); !strings.Contains(w.Body.String(), dir) {
		t.Errorf("Ordner fehlt in der Meldung: %s", w.Body.String())
	}
	// Anmeldeseite fehlt oder ist kaputt: verständliche Seite statt Absturz oder leerer Antwort
	for _, body := range []string{"", "{{kenntKeiner .}}", "davor {{.FehlendesFeld}}"} {
		if body != "" {
			if err := os.WriteFile(filepath.Join(dir, "web", "templates", "login.gohtml"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if w := render("login"); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "Anmeldeseite kann gerade nicht") || strings.Contains(w.Body.String(), "davor") {
			t.Errorf("Anmeldeseite %q: %d %s", body, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	h.renderFragment(w, "teil", data)
	if !strings.Contains(w.Body.String(), "FehlendesFeld") {
		t.Fatalf("Teilseite verschluckt den Fehler: %s", w.Body.String())
	}
}
