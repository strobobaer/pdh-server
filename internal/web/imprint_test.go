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
		if s.Name == "" || s.Use == "" || s.Note == "" || len(s.Links) == 0 || (s.Kind != svcFree && s.Kind != svcLimit && s.Kind != svcTerms && s.Kind != svcPaid) {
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

// Ab Werk nennt das Impressum ohne Anmeldung keine Firmendaten; nicht lesbar ist nicht dasselbe wie „nichts eingetragen“.
func TestImprintPublicSwitch(t *testing.T) {
	out := renderLogin(t, LoginData{Lang: defaultLang, Mode: "impressum", SourceURL: "https://code.example.org/pdh"})
	for _, m := range []string{"Muster Holz", "Firmendaten", pdhSourceURL} {
		if strings.Contains(out, m) {
			t.Errorf("%q darf ohne Schalter nicht erscheinen", m)
		}
	}
	if !strings.Contains(out, "AGPL-3.0-or-later") || !strings.Contains(out, `href="https://code.example.org/pdh"`) {
		t.Error("Lizenz oder eigene Adresse des Quellcodes fehlt")
	}
	out = renderLogin(t, LoginData{Lang: defaultLang, Mode: "impressum", ImprintError: "Die Firmendaten sind gerade nicht lesbar."})
	if !strings.Contains(out, "gerade nicht lesbar") || strings.Contains(out, "noch keine Firmendaten") || strings.Contains(out, pdhSourceURL) {
		t.Error("Lesefehler wird nicht als solcher gezeigt")
	}
	if (&Handler{}).imprintSettings(t.Context()) != (imprintSettings{}) {
		t.Error("ohne Datenbank muss der Schalter aus sein")
	}
}

func TestImprintSourceURL(t *testing.T) {
	for raw, want := range map[string]string{"": "", "  ": "", pdhSourceURL: "", pdhSourceURL + "/": "", " https://code.example.org/pdh ": "https://code.example.org/pdh"} {
		if got, err := cleanSourceURL(defaultLang, raw); err != nil || got != want {
			t.Errorf("%q: %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://code.example.org", "javascript:alert(1)", "https://", "https:///pfad", "https://a:b@example.org/x", "code.example.org", "https://example.org/a b", "https://example.org/" + strings.Repeat("x", 300)} {
		if got, err := cleanSourceURL(defaultLang, raw); err == nil {
			t.Errorf("%q angenommen als %q", raw, got)
		}
	}
	if s := (imprintSettings{Loaded: true}); s.SourceURL() != pdhSourceURL || (imprintSettings{}).SourceURL() != "" {
		t.Error("Vorgabe nur, wenn die Einstellung gelesen ist")
	}
}

func TestImprintCompanyUnreadable(t *testing.T) {
	out := renderPage(t, loadTestTemplates(t), "imprint", imprintData{BaseData: BaseData{Page: "imprint", NewFrame: true, Lang: defaultLang}, CompanyErr: true})
	if !strings.Contains(out, "Die Firmendaten sind gerade nicht lesbar.") || !strings.Contains(out, "Die Adresse des Quellcodes ist gerade nicht lesbar.") ||
		strings.Contains(out, "noch keine Firmendaten") || strings.Contains(out, "Eintragen kann sie") {
		t.Error("Lesefehler wird als fehlende Firmendaten gezeigt")
	}
	if _, err := (&Handler{}).companyRead(t.Context()); err == nil {
		t.Error("ohne Datenbank muss companyRead einen Fehler nennen")
	}
}

// Reiter „Firma“: Schalter und Adresse nur mit Recht, und der Text nennt, was öffentlich wird.
func TestCompanyPanelImprint(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(d companyPanelData) string {
		var b bytes.Buffer
		if err := tmpl.ExecuteTemplate(&b, "company-panel", d); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	out := render(companyPanelData{CanEdit: true, Imprint: imprintSettings{Loaded: true}})
	for _, w := range []string{`hx-post="/infrastructure/company/imprint"`, "Geschäftsführung, Vorsitz des Aufsichtsrats und USt-IdNr.", `name="source_url"`} {
		if !strings.Contains(out, w) {
			t.Errorf("%q fehlt", w)
		}
	}
	if strings.Contains(out, "checked") {
		t.Error("Schalter muss ab Werk aus sein")
	}
	if !strings.Contains(render(companyPanelData{CanEdit: true, Imprint: imprintSettings{Loaded: true, Public: true}}), "checked") {
		t.Error("eingeschalteter Schalter nicht angehakt")
	}
	if strings.Contains(render(companyPanelData{Imprint: imprintSettings{Loaded: true}}), "/company/imprint") {
		t.Error("Formular ohne Recht")
	}
	w := httptest.NewRecorder()
	h := &Handler{companyEditHook: func(*http.Request) bool { return false }}
	h.CompanyImprintSaveWeb(w, httptest.NewRequest(http.MethodPost, "/infrastructure/company/imprint", nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
}

// Lizenzen in Unterordnern eingebundener Pakete stehen mit Ordner in der Liste und mit Text im Verzeichnis.
func TestLicenseSubfolders(t *testing.T) {
	cat := testLicenses(t)
	parts := map[string]licensePart{}
	groupOf := map[string]string{}
	for _, g := range cat.Groups {
		for _, p := range g.Parts {
			parts[p.Name], groupOf[p.Name] = p, g.Title
		}
	}
	for _, c := range []struct{ mod, dir, license string }{
		{"github.com/microsoft/go-mssqldb", "internal/github.com/swisscom/mssql-always-encrypted", "MIT"},
		{"github.com/go-webauthn/x", "crypto/secp256k1", "ISC"},
		{"github.com/go-jose/go-jose/v4", "json", "BSD-3-Clause"},
		{"github.com/pdfcpu/pdfcpu", "pkg/pdfcpu/pkcs7", "MIT"},
	} {
		if want := "darin " + c.dir + ": " + c.license; !strings.Contains(parts[c.mod].License, want) {
			t.Errorf("%s: %q nennt nicht %q", c.mod, parts[c.mod].License, want)
		}
		found := false
		for _, x := range cat.Docs["go/"+c.mod].Texts {
			found = found || strings.HasPrefix(x.File, c.dir+"/")
		}
		if !found {
			t.Errorf("%s: Lizenztext aus %s fehlt", c.mod, c.dir)
		}
	}
	if g := groupOf["Go (Laufzeit und Standardbibliothek)"]; g != "Go: Laufzeit und Standardbibliothek" {
		t.Errorf("Go steht in der Gruppe %q", g)
	}
	list := cat.Docs["liste"].Texts[0].Body
	for _, f := range haGallery() {
		if !strings.Contains(list, "<"+f.URL+">") {
			t.Errorf("Farbvorlage %s (%s) fehlt in THIRD_PARTY_LICENSES.md", f.Name, f.URL)
		}
	}
	for _, s := range []string{"web/static/ui/pdh-fault.wav", "web/static/ui/pdh-welcome.wav"} {
		if !strings.Contains(list, s) {
			t.Errorf("%s fehlt in THIRD_PARTY_LICENSES.md", s)
		}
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
