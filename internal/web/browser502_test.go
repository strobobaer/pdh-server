package web

import (
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/core/costcenters"
	"pdh/internal/core/directory"
	"pdh/internal/core/infrastructure"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/response"
)

// Funde aus der Browserprüfung 0.82.499 und 0.82.502.

// Die Schnittstelle lehnt Unbekanntes und Fehlendes vor der Datenbank ab und nennt das Feld – nie ein Datenbanktext.
func TestAPIRefusalsNameTheField(t *testing.T) {
	infra := infrastructure.NewHandler(infrastructure.NewService(nil))
	cc := costcenters.NewHandler(costcenters.NewService(nil))
	dir := directory.NewHandler(directory.NewService(nil))
	maint := maintenance.NewHandler(maintenance.NewService(nil))
	zeit := timetracking.NewHandler(timetracking.NewService(nil))
	const id = `"019b1f6e-7a10-7c3e-9d55-0f2f6a1c8b77"`
	for _, c := range []struct {
		name, body, field string
		call              func(*httptest.ResponseRecorder, string)
	}{
		{"Anlage: Typ unbekannt", `{"name":"Presse","type":"halle"}`, "type", func(w *httptest.ResponseRecorder, b string) { infra.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Anlage: ohne Typ", `{"name":"Presse"}`, "type", func(w *httptest.ResponseRecorder, b string) { infra.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Anlagen: Filter unbekannt", ``, "type", func(w *httptest.ResponseRecorder, _ string) { infra.List(w, httptest.NewRequest("GET", "/?type=halle", nil)) }},
		{"Kostenstelle ohne Nummer", `{"name":"Halle"}`, "number", func(w *httptest.ResponseRecorder, b string) { cc.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Partner ohne Namen", `{"name":" "}`, "name", func(w *httptest.ResponseRecorder, b string) { dir.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Partner: Art unbekannt", `{"name":"X","kind":"kunde"}`, "kind", func(w *httptest.ResponseRecorder, b string) { dir.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Wartung ohne Titel", `{"title":"","infrastructure_id":` + id + `}`, "title", func(w *httptest.ResponseRecorder, b string) { maint.CreateTask(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Wartung ohne Anlage", `{"title":"Ölwechsel"}`, "infrastructure_id", func(w *httptest.ResponseRecorder, b string) { maint.CreateTask(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Wartung: Art unbekannt", `{"title":"Ölwechsel","type":"quatsch","infrastructure_id":` + id + `}`, "type", func(w *httptest.ResponseRecorder, b string) { maint.CreateTask(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Wartung: Priorität unbekannt", `{"title":"Ölwechsel","priority":"quatsch","infrastructure_id":` + id + `}`, "priority", func(w *httptest.ResponseRecorder, b string) { maint.CreateTask(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Zeit: Art unbekannt", `{"ref_type":"quatsch","ref_id":` + id + `}`, "ref_type", func(w *httptest.ResponseRecorder, b string) { zeit.Start(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
		{"Zeit: Vorgang fehlt", `{"ref_type":"ticket"}`, "ref_id", func(w *httptest.ResponseRecorder, b string) { zeit.Start(w, httptest.NewRequest("POST", "/", strings.NewReader(b))) }},
	} {
		w := httptest.NewRecorder()
		c.call(w, c.body)
		if w.Code != 400 || w.Header().Get("X-PDH-Field") != c.field || strings.Contains(w.Body.String(), "SQLSTATE") {
			t.Errorf("%s: %d Feld %q %s", c.name, w.Code, w.Header().Get("X-PDH-Field"), w.Body.String())
		}
	}
}

// Kostenstellen: Die Ablehnung nennt das Feld in der Adresse, das Formular bleibt stehen, und das Feld des gesendeten Formulars
// geht vor (die Seite hat dieselben Feldnamen in jedem Formular).
func TestCostCenterRefusalJumpsToField(t *testing.T) {
	w := httptest.NewRecorder()
	costCenterBack(w, httptest.NewRequest("POST", "/core/costcenters", nil), "centers", "", response.Need("number", " ", "Bitte eine Nummer angeben"))
	to, err := url.Parse(w.Header().Get("Location"))
	if err != nil || to.Query().Get("feld") != "number" || to.Query().Get("err") == "" {
		t.Errorf("Adresse %q", w.Header().Get("Location"))
	}
	page := readTemplate(t, "core_costcenters.gohtml")
	if forms, stay := strings.Count(page, `class="cc-form"`), strings.Count(page, `class="cc-form" data-refuse-stay`); forms == 0 || forms != stay {
		t.Errorf("%d von %d Formularen bleiben bei einer Ablehnung stehen", stay, forms)
	}
	if !strings.Contains(uiFile(t, "pdh-save.js"), "el.form === a.el") {
		t.Error("das Feld des gesendeten Formulars geht nicht vor")
	}
}

// Nur ein neuerer Commit derselben Version ist für Anwender keine neue Version.
func TestNoNewVersion(t *testing.T) {
	for _, c := range []struct {
		available       bool
		latest, current string
		want            bool
	}{{true, "0.82.502", "0.82.502", true}, {true, "0.82.503", "0.82.502", false}, {false, "0.82.502", "0.82.502", false}, {true, "", "0.82.502", false}} {
		d := CoreSettingsPageData{UpdateAvailable: c.available, LatestVersion: c.latest}
		d.CurrentVersion = c.current
		if d.NoNewVersion() != c.want {
			t.Errorf("%+v", c)
		}
	}
}

// Schild eines Löschauftrags nach dem heutigen Stand seiner Geräte.
func TestITDeletionSettle(t *testing.T) {
	for _, c := range []struct {
		state, now, want string
		ended            bool
	}{
		{"vorgemerkt", "vorgemerkt", "alt", false}, {"vorgemerkt", "aufgehoben", "aufgehoben", true}, {"vorgemerkt", "vorgemerkt aufgehoben", "alt", false},
		{"vorgemerkt", "aufgehoben spaeter_geloescht", "teilweise aufgehoben", true}, {"vorgemerkt", "neu_vorgemerkt", "neu vorgemerkt", true},
		{"vorgemerkt", "spaeter_geloescht", "inzwischen gelöscht", true}, {"fertig", "geloescht", "alt", false}, {"fertig", "bleibt", "nichts gelöscht", false},
		{"fertig", "geloescht bleibt", "teilweise gelöscht", false}, {"laeuft", "offen", "alt", false},
	} {
		d := itDelHead{State: c.state, StateLabel: "alt"}
		d.settle("de", strings.Fields(c.now))
		if d.StateLabel != c.want || d.Ended != c.ended {
			t.Errorf("%s / %s: %q %v", c.state, c.now, d.StateLabel, d.Ended)
		}
	}
	for s := range itDelNotes {
		if itDelAssetStates[s][0] == "" {
			t.Errorf("%s ohne Schild", s)
		}
	}
}

// Zeitstrahl des Projekts: Einfach- und Doppelklick laufen über eigene Ereignisse (die Bibliothek öffnet beim ersten Klick
// schon die Aufgabe), und das Fenster zeigt keine englischen Werte.
func TestProjectTimelineDoubleClick(t *testing.T) {
	page := readTemplate(t, "project_detail.gohtml")
	if regexp.MustCompile(`on_click\s*:`).MatchString(page) || strings.Contains(page, "'dblclick'") || !strings.Contains(page, "if(again){ openTaskEditModal(id); return; }") {
		t.Error("Doppelklick erreicht das Fenster nicht")
	}
	for _, v := range []string{"low", "medium", "high", "critical"} {
		if !regexp.MustCompile(`<option value="` + v + `">\{\{t "`).MatchString(page) {
			t.Errorf("Priorität %s ohne deutsche Bezeichnung", v)
		}
	}
}

// Offenes steht vor dem Filter; danach kommt die Zeile neu vom Server (Titel und Angaben zum Bearbeiten).
func TestTimeTextCardBeforeFilter(t *testing.T) {
	page := readTemplate(t, "timetracking.gohtml")
	filter := strings.Index(page, `class="lb-filter"`)
	for _, id := range []string{"te-text-card", "te-confirm-card"} {
		if i := strings.Index(page, `id="`+id+`"`); i < 0 || i > filter {
			t.Errorf("%s steht nicht vor dem Filter", id)
		}
	}
	if !strings.Contains(page, "refreshTimeRow(id);") {
		t.Error("die Zeile bleibt alt")
	}
	if off, put := strings.Index(page, "[data-col].lb-off"), strings.Index(page, "row.replaceWith("); off < 0 || off > put {
		t.Error("die neue Zeile zeigt ausgeblendete Spalten")
	}
}

// Jede Rückfrage vor dem endgültigen Löschen eines Datensatzes nennt seinen Namen.
func TestFinalDeleteAsksWithName(t *testing.T) {
	// Ausgenommen: Sammel-Löschen (Anhänge) und die Bestätigung eines KI-Auftrags – dort steht der Name nicht für einen einzelnen Eintrag.
	re := regexp.MustCompile(`data-pdh-confirm="(\{\{t ")?[^"{?]*endgültig löschen\?[^"]*"`)
	collective := map[string]bool{"attachments_cleanup.gohtml": true, "mcp_access.gohtml": true}
	files, err := os.ReadDir("../../web/templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".gohtml") || collective[f.Name()] {
			continue
		}
		for _, m := range re.FindAllString(readTemplate(t, f.Name()), -1) {
			t.Errorf("%s: Rückfrage ohne Namen: %s", f.Name(), m)
		}
	}
}

// Schmales Teile-Etikett: Ein üblicher Platzname steht ganz in der Hauptzeile, auch wenn er dafür zwei Zeilen braucht.
func TestNarrowPartLabelKeepsPlace(t *testing.T) {
	s := labelSizeByKey("29x62")
	it := labelTextItem("part", "typisch")
	it.LocationLeaf = "ZZ-499 Regal 12 Platz 3"
	for _, e := range defaultKindLayout("part", s).Elements {
		if e.Key != "loc" {
			continue
		}
		if f := e.fit(e.text(it)); f.Cut || len(f.Lines) != 2 {
			t.Errorf("Platzname gekürzt oder nicht zweizeilig: %q", f.Lines)
		}
		return
	}
	t.Fatal("Hauptzeile fehlt")
}
