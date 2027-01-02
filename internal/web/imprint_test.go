package web

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh"
)

func testLicenses(t *testing.T) licenseCatalog {
	t.Helper()
	cat, err := licenseCat()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// TestLicenseListMatchesGoMod: Jedes Modul aus go.mod steht mit seiner Version in THIRD_PARTY_LICENSES.md und umgekehrt,
// jeweils mit Lizenztext. Arbeitet ohne Netz. Rot? go mod download && go run ./scripts/thirdpartylicenses
func TestLicenseListMatchesGoMod(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	need := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^(?:require )?\s*([\w.-]+\.[\w.-]+/\S+|[\w-]+\.[\w.-]+) (v\S+)`).FindAllStringSubmatch(string(b), -1) {
		need[m[1]] = m[2]
	}
	if len(need) < 50 {
		t.Fatalf("nur %d Module in go.mod gefunden – Suchmuster kaputt?", len(need))
	}
	if regexp.MustCompile(`(?m)^replace\b`).Match(b) {
		t.Error("go.mod ersetzt Module (replace) – dieser Test und das Skript kennen das noch nicht")
	}
	const hint = "go mod download && go run ./scripts/thirdpartylicenses"
	cat, listed := testLicenses(t), map[string]bool{}
	for _, g := range cat.Groups {
		for _, p := range g.Parts {
			if !strings.HasPrefix(p.ID, "go/") {
				if need[p.Name] != "" {
					t.Errorf("%s steht ohne Lizenztext in der Liste – %s", p.Name, hint)
				}
				continue
			}
			listed[p.Name] = true
			switch v := need[p.Name]; {
			case v == "":
				t.Errorf("%s steht in der Liste, aber nicht in go.mod – %s", p.Name, hint)
			case v != p.Version:
				t.Errorf("%s: Liste nennt %s, go.mod %s – %s", p.Name, p.Version, v, hint)
			}
		}
	}
	for mod := range need {
		if !listed[mod] {
			t.Errorf("%s fehlt in THIRD_PARTY_LICENSES.md – %s", mod, hint)
		}
	}
}

// Jeder Baustein hat Lizenz und lesbaren Text, und jeder mitgelieferte Ordner steht in der Liste.
func TestLicenseCatalogComplete(t *testing.T) {
	cat := testLicenses(t)
	all := 0
	for _, g := range cat.Groups {
		if g.Title == "" || len(g.Parts) == 0 {
			t.Errorf("Gruppe %q ohne Titel oder Inhalt", g.Title)
		}
		for _, p := range g.Parts {
			all++
			if p.Name == "" || p.License == "" {
				t.Errorf("%s: %+v ohne Name oder Lizenz", g.Title, p)
			}
			doc, ok := cat.Docs[p.ID]
			if p.ID == "" || !ok {
				t.Errorf("%s: kein Lizenztext", p.Name)
				continue
			}
			if doc.Title != p.Name {
				t.Errorf("%s: Kennung %q gehört zu %q", p.Name, p.ID, doc.Title)
			}
			for _, x := range doc.Texts {
				if len(strings.TrimSpace(x.Body)) < 100 {
					t.Errorf("%s: Lizenztext %s ist leer oder zu kurz", p.Name, x.File)
				}
			}
		}
	}
	if all != cat.Count {
		t.Errorf("gezählt %d, angezeigt %d", all, cat.Count)
	}
	list := cat.Docs["liste"].Texts[0].Body
	dirs, err := fs.ReadDir(pdh.Static, "web/static/vendor")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if d.IsDir() && !strings.Contains(list, "`web/static/vendor/"+d.Name()+"/") {
			t.Errorf("web/static/vendor/%s steht nicht in THIRD_PARTY_LICENSES.md", d.Name())
		}
	}
}

func TestImprintServices(t *testing.T) {
	if !regexp.MustCompile(`^\d\d\.\d\d\.20\d\d$`).MatchString(imprintServiceDate) {
		t.Errorf("Datum %q", imprintServiceDate)
	}
	for _, s := range imprintServices {
		if s.Name == "" || s.Use == "" || s.Note == "" || len(s.Links) == 0 || (s.Kind != svcFree && s.Kind != svcTerms && s.Kind != svcPaid) {
			t.Errorf("unvollständig: %+v", s)
		}
		for _, l := range s.Links {
			if l.Label == "" || !strings.HasPrefix(l.URL, "https://") {
				t.Errorf("%s: Link %+v", s.Name, l)
			}
		}
	}
}

var imprintTestCompany = companyProfile{Name: "Muster Holz GmbH", Street: "Werkstraße 1", PostalCode: "12345", City: "Musterstadt", Phone: "0123 456",
	Email: "info@example.org", Management: "Kim Muster", TaxNo: "STEUER-77", BankName: "Musterbank", IBAN: "DE00IBAN", BIC: "BICXX"}

func TestImprintPage(t *testing.T) {
	tmpl, cat := loadTestTemplates(t), testLicenses(t)
	page := func(p companyProfile, edit bool) string {
		return renderPage(t, tmpl, "imprint", imprintData{BaseData: BaseData{Page: "imprint", NewFrame: true, Lang: defaultLang}, Provider: imprintProviderOf(p), CanCompany: edit,
			Source: pdhSourceURL, Version: pdh.Version(), Docs: pdhLicenseDocs, Services: imprintServices, ServiceDate: imprintServiceDate, Groups: cat.Groups, Count: cat.Count})
	}
	out := page(imprintTestCompany, false)
	for _, w := range []string{"Muster Holz GmbH", "Werkstraße 1", "Kim Muster", "AGPL-3.0-or-later", pdhSourceURL, imprintServiceDate, "Bezahlter Tarif nötig", "github.com/go-chi/chi/v5", "/impressum/lizenz?id=pdh"} {
		if !strings.Contains(out, w) {
			t.Errorf("%q fehlt", w)
		}
	}
	for _, m := range []string{"STEUER-77", "Musterbank", "DE00IBAN", "BICXX", "noch keine Firmendaten", "%!"} {
		if strings.Contains(out, m) {
			t.Errorf("%q darf nicht erscheinen", m)
		}
	}
	if out = page(companyProfile{}, false); !strings.Contains(out, "noch keine Firmendaten") || strings.Contains(out, "Infrastruktur öffnen") {
		t.Error("ohne Firmendaten: Hinweis fehlt oder Link ohne Recht")
	}
	if out = page(companyProfile{}, true); !strings.Contains(out, "Infrastruktur öffnen") {
		t.Error("mit Recht fehlt der Weg zu den Firmenstammdaten")
	}
}

// Ohne Anmeldung: nur Anbieter, Lizenz und Quellcode – keine Version, keine Bausteine, keine Dienste.
func TestImprintPublic(t *testing.T) {
	p := imprintProviderOf(imprintTestCompany)
	out := renderLogin(t, LoginData{Lang: defaultLang, Mode: "impressum", Imprint: &p, SourceURL: pdhSourceURL})
	for _, w := range []string{"Muster Holz GmbH", "AGPL-3.0-or-later", pdhSourceURL, `href="/login"`, `value="/login/impressum"`} {
		if !strings.Contains(out, w) {
			t.Errorf("%q fehlt", w)
		}
	}
	for _, m := range []string{"v" + pdh.Version(), ">" + pdh.Version(), "go-chi", "Tailscale", "STEUER-77", "DE00IBAN", `name="password"`, `action="/login/rfid"`} {
		if strings.Contains(out, m) {
			t.Errorf("%q darf ohne Anmeldung nicht erscheinen", m)
		}
	}
	if !strings.Contains(renderLogin(t, LoginData{Lang: defaultLang}), `href="/login/impressum"`) {
		t.Error("Link auf der Anmeldeseite fehlt")
	}
}

// Die Kennung wird nur nachgeschlagen: Unbekanntes und Pfade geben 404.
func TestImprintTextUnknown(t *testing.T) {
	for _, id := range []string{"", "gibt-es-nicht", "../go.mod", "go.mod", "third_party/notices/go-modules-licenses.txt/..", "web/static/vendor", "/etc/passwd"} {
		w := httptest.NewRecorder()
		(&Handler{}).ImprintTextPage(w, httptest.NewRequest(http.MethodGet, imprintTextURL+"?id="+url.QueryEscape(id), nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%q: %d", id, w.Code)
		}
	}
}

func TestImprintText(t *testing.T) {
	tmpl, cat := loadTestTemplates(t), testLicenses(t)
	for _, id := range []string{"pdh", "go/github.com/go-chi/chi/v5"} {
		doc, ok := cat.Docs[id]
		if !ok {
			t.Fatalf("%s fehlt", id)
		}
		out := renderPage(t, tmpl, "imprint", imprintData{BaseData: BaseData{Page: "imprint", NewFrame: true, Lang: defaultLang}, Doc: &doc})
		if !strings.Contains(out, doc.Title) || !bytes.Contains([]byte(out), []byte("<pre")) {
			t.Errorf("%s: Text nicht gezeigt", id)
		}
	}
}
