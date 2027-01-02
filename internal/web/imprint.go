package web

// Seite „Impressum & Lizenzen“ (/impressum): Anbieter aus den Firmenstammdaten, Lizenz des PDH, Dienste mit eigenen
// Bedingungen und alle mitgelieferten Bausteine mit Lizenztext. Die Liste kommt aus THIRD_PARTY_LICENSES.md und den
// Lizenzdateien im Programm (pdh.Licenses, pdh.Static) – nie aus dem Quellordner und nie von Hand doppelt gepflegt.
//
// Rechte: bewusst kein eigenes Recht. Die Seite ist ein reines Lese-Impressum ohne Betriebsdaten und soll für jede
// angemeldete Person jederzeit offen sein. Ohne Anmeldung zeigt /login/impressum nur Lizenz und Quellcode, den Anbieter
// erst, wenn das im Reiter „Firma“ eingeschaltet ist (imprint_settings.go).

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"pdh"
)

const (
	imprintURL     = "/impressum"
	imprintTextURL = "/impressum/lizenz"
	pdhSourceURL   = "https://github.com/" + updateRepository // Vorgabe; es gilt imprintSettings.SourceURL
)

// licensePart: ein mitgelieferter Baustein aus THIRD_PARTY_LICENSES.md.
type licensePart struct {
	Name, Version, License, Source string
	ID                             string // Kennung des Lizenztexts (?id=)
}

type licenseGroup struct {
	Title string
	Parts []licensePart
}

type licenseText struct{ File, Body string }

type licenseDoc struct {
	Title string
	Texts []licenseText
}

type licenseCatalog struct {
	Groups []licenseGroup
	Docs   map[string]licenseDoc
	Count  int
}

// pdhLicenseDocs: die Lizenzdateien des PDH selbst.
var pdhLicenseDocs = []struct{ ID, Title, File string }{
	{"pdh", "GNU Affero General Public License, Version 3", "LICENSE"},
	{"pdh-urheber", "Urheberrecht und Lizenz des PDH", "COPYING.md"},
	{"pdh-ausnahme", "Ausnahme für erzeugte Ausgaben", "LICENSE-EXCEPTION.md"},
	{"liste", "Lizenzen der Fremdbestandteile", "THIRD_PARTY_LICENSES.md"},
}

var (
	licHeadRe = regexp.MustCompile(`^## \d+\. (.+)$`)
	licFileRe = regexp.MustCompile("`((?:web/static|third_party)/[^`]+)`")
	licURLRe  = regexp.MustCompile(`<(https://[^>]+)>`)
	licSepRe  = regexp.MustCompile(`^={20,}$`)
	licDashRe = regexp.MustCompile(`^-{20,}$`)
)

// licenseCat: einmal je Programm gelesen; die Dateien stecken im Programm und ändern sich nie.
var licenseCat = sync.OnceValues(func() (licenseCatalog, error) { return readLicenses(pdh.Licenses(), pdh.Static) })

func licFile(fsys fs.FS, name string) (string, error) {
	b, err := fs.ReadFile(fsys, name)
	return strings.ReplaceAll(string(b), "\r\n", "\n"), err
}

// readLicenses baut das Verzeichnis: jede Tabelle der Liste ist eine Gruppe, jede Zeile ein Baustein mit Lizenztext.
func readLicenses(lic, static fs.FS) (licenseCatalog, error) {
	cat := licenseCatalog{Docs: map[string]licenseDoc{}}
	for _, d := range pdhLicenseDocs {
		body, err := licFile(lic, d.File)
		if err != nil {
			return cat, err
		}
		cat.Docs[d.ID] = licenseDoc{Title: d.Title, Texts: []licenseText{{d.File, body}}}
	}
	all, err := licFile(lic, "third_party/notices/go-modules-licenses.txt")
	if err != nil {
		return cat, err
	}
	modTexts := goModuleTexts(all)

	var cols map[string]int
	title := ""
	for _, line := range strings.Split(cat.Docs["liste"].Texts[0].Body, "\n") {
		if m := licHeadRe.FindStringSubmatch(line); m != nil {
			title, _, _ = strings.Cut(m[1], " (")
			cols = nil
			continue
		}
		if !strings.HasPrefix(line, "| ") {
			cols = nil
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), " | ")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if cols == nil {
			cols = map[string]int{}
			for i, c := range cells {
				cols[c] = i
			}
			cat.Groups = append(cat.Groups, licenseGroup{Title: title})
			continue
		}
		if strings.HasPrefix(cells[0], "---") {
			continue
		}
		cell := func(name string) string {
			if i, ok := cols[name]; ok && i < len(cells) {
				return cells[i]
			}
			return ""
		}
		p := licensePart{Name: strings.ReplaceAll(cells[0], "`", ""), Version: strings.ReplaceAll(cell("Version"), "`", ""), License: strings.ReplaceAll(cell("Lizenz"), "`", "")}
		if m := licURLRe.FindStringSubmatch(cell("Quelle")); m != nil {
			p.Source = m[1]
		}
		doc := licenseDoc{Title: p.Name}
		if _, isModule := cols["Modul"]; isModule {
			p.ID, doc.Texts = "go/"+p.Name, modTexts[p.Name]
		} else {
			for _, m := range licFileRe.FindAllStringSubmatch(cell("Lizenztext"), -1) {
				from := lic
				if strings.HasPrefix(m[1], "web/static/") {
					from = static
				}
				body, err := licFile(from, m[1])
				if err != nil {
					return cat, err
				}
				if p.ID == "" {
					p.ID = m[1]
				}
				doc.Texts = append(doc.Texts, licenseText{m[1], body})
			}
			if _, taken := cat.Docs[p.ID]; taken { // zwei Bausteine mit demselben ersten Text
				p.ID += "#" + p.Name
			}
		}
		if len(doc.Texts) == 0 {
			p.ID = ""
		} else {
			cat.Docs[p.ID] = doc
		}
		g := &cat.Groups[len(cat.Groups)-1]
		g.Parts = append(g.Parts, p)
		cat.Count++
	}
	return cat, nil
}

// goModuleTexts zerlegt go-modules-licenses.txt (scripts/thirdpartylicenses): unter einer Zeile „====“ stehen die
// Module (pfad@version/datei), nach „----“ der gemeinsame Text.
func goModuleTexts(all string) map[string][]licenseText {
	out := map[string][]licenseText{}
	lines := strings.Split(all, "\n")
	// head: Beginnt hier ein Block? Lizenztexte enthalten selbst Linien – es zählt nur eine, auf die Modulnamen folgen.
	head := func(i int) (names []string, next int) {
		if !licSepRe.MatchString(lines[i]) {
			return nil, 0
		}
		for j := i + 1; j < len(lines); j++ {
			if licDashRe.MatchString(lines[j]) {
				return names, j + 1
			}
			if !strings.Contains(lines[j], "@v") || strings.Contains(lines[j], " ") {
				return nil, 0
			}
			names = append(names, lines[j])
		}
		return nil, 0
	}
	for i := 0; i < len(lines); {
		names, next := head(i)
		if len(names) == 0 {
			i++
			continue
		}
		end := next
		for end < len(lines) {
			if n, _ := head(end); len(n) > 0 {
				break
			}
			end++
		}
		body := strings.TrimSpace(strings.Join(lines[next:end], "\n"))
		for _, n := range names {
			mod, rest, _ := strings.Cut(n, "@")
			_, file, _ := strings.Cut(rest, "/")
			out[mod] = append(out[mod], licenseText{file, body})
		}
		i = end
	}
	return out
}

// imprintProvider: Anbieter aus den Firmenstammdaten (ohne Steuernummer und Bank).
type imprintProvider struct {
	Name, Addition, Address, Phone, Fax, Email, Website, Legal string
}

func imprintProviderOf(p companyProfile) imprintProvider {
	return imprintProvider{Name: strings.TrimSpace(p.Name), Addition: strings.TrimSpace(p.NameAddition), Address: companyAddressLine(p),
		Phone: p.Phone, Fax: p.Fax, Email: p.Email, Website: p.Website, Legal: companyLegalLine(p)}
}

type imprintData struct {
	BaseData
	Provider    imprintProvider
	CompanyErr  bool // Firmendaten nicht lesbar
	CanCompany  bool
	Source      string // Quellcode des PDH; "" = Einstellung nicht lesbar
	SourceBuild string // Quellcode genau dieses Programmstands; "" = Stand unbekannt
	Version     string
	Docs        []struct{ ID, Title, File string }
	Services    []imprintService
	ServiceDate string
	Groups      []licenseGroup
	Count       int
	Error       string
	// Seite mit einem Lizenztext (imprintTextURL)
	Doc *licenseDoc
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (h *Handler) imprintBase(r *http.Request) imprintData {
	return imprintData{BaseData: h.baseData(r, "imprint", "Impressum & Lizenzen", "Impressum & Lizenzen")}
}

// ImprintPage: GET /impressum – für jede angemeldete Person.
func (h *Handler) ImprintPage(w http.ResponseWriter, r *http.Request) {
	d := h.imprintBase(r)
	p, err := h.companyRead(r.Context())
	if err != nil {
		componentLog("web").Error().Err(err).Msg("firmendaten für das impressum nicht lesbar")
	}
	d.Provider, d.CompanyErr = imprintProviderOf(p), err != nil
	d.CanCompany = h.canEditCompany(r)
	d.Source, d.Version, d.Docs = h.imprintSettings(r.Context()).SourceURL(), pdh.Version(), pdhLicenseDocs
	// Der Verweis auf den genauen Stand stimmt nur im Repository der Vorgabe.
	if d.Source == pdhSourceURL && commitRe.MatchString(h.buildCommit) {
		d.SourceBuild = pdhSourceURL + "/tree/" + h.buildCommit
	}
	d.Services, d.ServiceDate = imprintServices, imprintServiceDate
	cat, err := licenseCat()
	if err != nil {
		componentLog("web").Error().Err(err).Msg("lizenzverzeichnis nicht lesbar")
		d.Error = tr(d.Lang, "Das Verzeichnis der Bausteine ist gerade nicht lesbar.")
	}
	d.Groups, d.Count = cat.Groups, cat.Count
	h.render(w, "imprint", d)
}

// ImprintTextPage: GET /impressum/lizenz?id=… – ein Lizenztext. Die Kennung wird nur nachgeschlagen, nie als Pfad benutzt.
func (h *Handler) ImprintTextPage(w http.ResponseWriter, r *http.Request) {
	cat, _ := licenseCat()
	doc, ok := cat.Docs[r.URL.Query().Get("id")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	d := h.imprintBase(r)
	d.Doc = &doc
	h.render(w, "imprint", d)
}

// ImprintPublicPage: GET /login/impressum – ohne Anmeldung: Lizenz und Quellcode, der Anbieter nur mit Schalter; keine
// Version, keine Bausteine.
func (h *Handler) ImprintPublicPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	set := h.imprintSettings(r.Context())
	d := LoginData{Brand: h.branding(), Lang: lang, Mode: "impressum", SourceURL: set.SourceURL()}
	if set.Public {
		if p, err := h.companyRead(r.Context()); err != nil {
			componentLog("web").Error().Err(err).Msg("firmendaten für das impressum nicht lesbar")
			d.ImprintError = tr(lang, "Die Firmendaten sind gerade nicht lesbar.")
		} else {
			v := imprintProviderOf(p)
			d.Imprint = &v
		}
	}
	h.render(w, "login", d)
}
