package web

import (
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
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
	if w := render("gut"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "von der Platte") {
		t.Fatalf("Entwicklungsschalter wirkt nicht: %d %s", w.Code, w.Body.String())
	}
	if w := render("fehler"); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "Template-Fehler") || strings.Contains(w.Body.String(), "<main>") {
		t.Fatalf("nur die Meldung mit 500 erwartet: %d %s", w.Code, w.Body.String())
	}
	w := httptest.NewRecorder()
	h.renderFragment(w, "teil", data)
	if !strings.Contains(w.Body.String(), "FehlendesFeld") {
		t.Fatalf("Teilseite verschluckt den Fehler: %s", w.Body.String())
	}
}

// sourceReadRe: Aufrufe, die Dateien relativ zum Arbeitsordner lesen; sourcePathRe: Pfade, die zum Programmstand
// gehören. Vorlagen von der Platte (ParseFiles, ParseGlob) sind im Programm grundsätzlich nicht erlaubt.
var (
	diskTemplateRe = regexp.MustCompile(`\.Parse(Files|Glob)\(`)
	sourceReadRe   = regexp.MustCompile(`\b(os\.(ReadFile|Open|OpenFile|ReadDir|Stat|Lstat|DirFS|OpenRoot)|filepath\.(Join|Glob|Walk|WalkDir)|http\.(Dir|ServeFile)|RunMigrations)\(`)
	sourcePathRe   = regexp.MustCompile(`["\x60](\./)?((web/(templates|i18n|static)|migrations|scripts|docs|deploy|nextcloud-app)(["\x60/])|web["\x60], *["\x60](templates|i18n|static)|(VERSION|CHANGELOG\.md)["\x60])`)
)

func sourceTreeRead(line string) bool {
	if i := strings.Index(line, "//"); i >= 0 && strings.TrimSpace(line[:i]) == "" {
		return false
	}
	return diskTemplateRe.MatchString(line) || strings.Contains(line, "database.RunMigrations(") ||
		(sourceReadRe.MatchString(line) && sourcePathRe.MatchString(line)) ||
		(strings.Contains(line, `"web/templates`) && !strings.Contains(line, "embed") && !strings.Contains(line, "ParseFS(pdh.Files()"))
}

// Wächter: Der Server liest Vorlagen, Übersetzungen, Migrationen usw. nie aus dem Quellordner, sondern über
// pdh.Files() bzw. parsePages (program_files.go) – sonst startet er mitten in einem Update nicht mehr.
func TestNoRuntimeReadsFromSourceTree(t *testing.T) {
	for line, want := range map[string]bool{
		`t.ParseFiles("web/templates/x.gohtml")`:                true,
		`t.ParseGlob(muster)`:                                   true,
		`b, err := os.ReadFile("VERSION")`:                      true,
		`os.ReadDir("migrations")`:                              true,
		`p := filepath.Join("web", "i18n")`:                     true,
		`for _, p := range []string{"web/templates/" + name} {`: true,
		`database.RunMigrations(ctx, pool, dir)`:                true,
		`parsePages(t, "x.gohtml")`:                             false,
		`fs.ReadFile(pdh.Static, "web/static/x.js")`:            false,
		`os.ReadFile(filepath.Join(dir, "status"))`:             false,
		`// früher: t.ParseFiles("web/templates/x.gohtml")`:     false,
	} {
		if got := sourceTreeRead(line); got != want {
			t.Errorf("Erkennung %q: %v statt %v", line, got, want)
		}
	}
	root := filepath.Join("..", "..")
	allowed := map[string]bool{"internal/web/program_files.go": true} // der Helfer selbst
	seen := 0
	for _, top := range []string{"cmd/server", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(top)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			seen++
			for i, line := range strings.Split(string(b), "\n") {
				if !allowed[rel] && sourceTreeRead(line) {
					t.Errorf("%s:%d liest aus dem Quellordner – stattdessen parsePages bzw. pdh.Files()/pdh.Migrations() nehmen: %s", rel, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 300 {
		t.Fatalf("nur %d Dateien geprüft", seen)
	}
}
