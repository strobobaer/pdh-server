package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func legalFormValues(change map[string]string) url.Values {
	v := url.Values{"title": {"HGB §240 – Inventar"}, "citation": {"Abs. 1, Abs. 2"},
		"url": {"https://www.gesetze-im-internet.de/hgb/__240.html"}, "retrieved_on": {"2026-12-09"},
		"mark": {"G"}, "kind": {"gesetz"}}
	for k, x := range change {
		v.Set(k, x)
	}
	return v
}

func TestParseLegalForm(t *testing.T) {
	got, err := parseLegalForm(legalFormValues(map[string]string{"title": "  Titel  "}), "2026-12-14")
	if err != nil || got.Title != "Titel" || got.Mark != "G" || got.Kind != "gesetz" || got.Retrieved != "2026-12-09" {
		t.Fatalf("gültige Eingabe: %+v %v", got, err)
	}
	// Link und Datum dürfen fehlen
	if _, err := parseLegalForm(legalFormValues(map[string]string{"url": "", "retrieved_on": ""}), "2026-12-14"); err != nil {
		t.Errorf("ohne Link und Datum: %v", err)
	}
	for name, change := range map[string]map[string]string{
		"ohne Titel":       {"title": " "},
		"Titel zu lang":    {"title": strings.Repeat("x", 201)},
		"Fundstelle lang":  {"citation": strings.Repeat("x", 2001)},
		"javascript-Link":  {"url": "javascript:alert(1)"},
		"Link ohne Server": {"url": "https:///x"},
		"Datum kaputt":     {"retrieved_on": "9.12.2026"},
		"Datum Zukunft":    {"retrieved_on": "2026-12-15"},
		"Kennzeichen":      {"mark": "X"},
		"Art":              {"kind": "x"},
	} {
		if _, err := parseLegalForm(legalFormValues(change), "2026-12-14"); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
}

func TestLegalRights(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for _, c := range []struct {
		fn   http.HandlerFunc
		meth string
	}{{h.LegalPage, "GET"}, {h.LegalSaveWeb, "POST"}, {h.LegalDeleteWeb, "POST"}} {
		rec := httptest.NewRecorder()
		c.fn(rec, withTestUser(httptest.NewRequest(c.meth, "/x", nil)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: HTTP %d", c.meth, rec.Code)
		}
	}
}

// Speichern und Löschen stehen in gateRules; die Liste hat keine Abteilung, das Recht muss überall gelten.
func TestLegalGateRules(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	for path, want := range map[string]string{
		"/rechtsquellen":                     permLegalEdit,
		"/rechtsquellen/" + id:               permLegalEdit,
		"/rechtsquellen/" + id + "/delete":   permLegalAdmin,
	} {
		_, perm, ref, _, hit := matchGate("POST", path)
		if !hit || perm != want || ref != gateEverywhere {
			t.Errorf("%s: Treffer %v Recht %q Typ %q", path, hit, perm, ref)
		}
	}
}

func TestLegalPageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	src := legalSource{ID: "11111111-1111-4111-8111-111111111111", Key: "hgb-240", Title: "HGB §240 – Inventar", Citation: "Abs. 1",
		URL: "https://www.gesetze-im-internet.de/hgb/__240.html", RetrievedText: "09.12.2026", Mark: "G", KindLabel: "Gesetz"}
	d := LegalData{Sources: []legalSource{src}, Kinds: legalKinds, Marks: legalMarks}
	out := renderPage(t, tmpl, "legal", d)
	for _, want := range []string{`id="q-hgb-240"`, src.Title, "09.12.2026", `href="` + src.URL + `"`, `rel="noopener"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	for _, not := range []string{`name="title"`, "/delete"} {
		if strings.Contains(out, `action="/rechtsquellen`) || strings.Contains(out, not) {
			t.Errorf("nur Ansehen, aber %q sichtbar", not)
		}
	}
	d.CanEdit, d.CanDelete, d.ShowForm, d.Form = true, true, true, src
	out = renderPage(t, tmpl, "legal", d)
	for _, want := range []string{`name="title"`, `action="/rechtsquellen/` + src.ID + `"`, `action="/rechtsquellen/` + src.ID + `/delete"`, "?edit=" + src.ID} {
		if !strings.Contains(out, want) {
			t.Errorf("Bearbeiten: %q fehlt", want)
		}
	}
}
