package web

// Aktualisierung der Vorschriften (legal_updates.go, legal_catalog.go): Teile ohne Datenbank.
// Kein Test ruft das Netz auf – der Abruf läuft über eine Attrappe (http.RoundTripper).

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// giiZip baut eine xml.zip wie bei gesetze-im-internet.de; angaben = Paare aus Art und Text.
func giiZip(t *testing.T, build string, angaben ...string) []byte {
	t.Helper()
	x := `<?xml version="1.0" encoding="UTF-8" ?><!DOCTYPE dokumente SYSTEM "https://www.gesetze-im-internet.de/dtd/1.01/gii-norm.dtd">` +
		`<dokumente builddate="` + build + `" doknr="BJNR0"><norm builddate="` + build + `" doknr="BJNR0"><metadaten><jurabk>Muster</jurabk>`
	for i := 0; i+1 < len(angaben); i += 2 {
		x += `<standangabe checked="ja"><standtyp>` + angaben[i] + `</standtyp><standkommentar>` + angaben[i+1] + `</standkommentar></standangabe>`
	}
	x += `</metadaten><textdaten><text>Inhalt</text></textdaten></norm></dokumente>`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("BJNR0.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(x))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type legalRoundTrip func(*http.Request) (*http.Response, error)

func (f legalRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func legalReply(code int, body []byte, header ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(bytes.NewReader(body))}
}

func TestLegalGIISlug(t *testing.T) {
	for raw, want := range map[string]string{
		"https://www.gesetze-im-internet.de/betrsichv_2015/":              "betrsichv_2015",
		"https://www.gesetze-im-internet.de/betrsichv_2015/anhang_3.html": "betrsichv_2015",
		"https://gesetze-im-internet.de/hgb/__239.html":                   "hgb",
		"https://www.gesetze-im-internet.de/stvzo_2012/__29.html":         "stvzo_2012",
	} {
		if got, ok := legalGIISlug(raw); !ok || got != want {
			t.Errorf("%s: %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{
		"", "http://www.gesetze-im-internet.de/hgb/", "https://www.gesetze-im-internet.de/",
		"https://www.gesetze-im-internet.de.example.org/hgb/", "https://example.org/hgb/",
		"https://user@www.gesetze-im-internet.de/hgb/", "https://www.gesetze-im-internet.de:8443/hgb/",
		"https://www.gesetze-im-internet.de/../x", "https://www.gesetze-im-internet.de/%2e%2e/x",
		"https://publikationen.dguv.de/regelwerk/", "https://www.gesetze-im-internet.de/aktuDienst-rss-feed.xml",
	} {
		if got, ok := legalGIISlug(raw); ok {
			t.Errorf("%s: angenommen als %q", raw, got)
		}
	}
}

func TestLegalStateFromZip(t *testing.T) {
	got, err := legalStateFromZip(giiZip(t, "20260101", "Stand", "Zuletzt geändert durch Art. 1 G v. 1.1.2026 I Nr. 1",
		"Sonst", "Ersetzt V 1", "Sonst", "Mittelbare Änderung durch Art. 2 ist berücksichtigt", "Hinweis", "Änderung durch Art. 3 noch nicht berücksichtigt"))
	want := "Zuletzt geändert durch Art. 1 G v. 1.1.2026 I Nr. 1; Mittelbare Änderung durch Art. 2 ist berücksichtigt; Änderung durch Art. 3 noch nicht berücksichtigt"
	if err != nil || got != want {
		t.Fatalf("Stand: %q %v", got, err)
	}
	// ohne Standangabe: Inhalt zählt, das Erstellungsdatum der Datei nicht
	a, err1 := legalStateFromZip(giiZip(t, "20260101"))
	b, err2 := legalStateFromZip(giiZip(t, "20261231"))
	if err1 != nil || err2 != nil || a != b || !strings.HasPrefix(a, "ohne Standangabe") {
		t.Errorf("ohne Standangabe: %q / %q (%v %v)", a, b, err1, err2)
	}
	for name, data := range map[string][]byte{"kein Zip": []byte("<html>Wartung</html>"), "leeres Zip": {'P', 'K', 5, 6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}} {
		if _, err := legalStateFromZip(data); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
}

func TestLegalFetch(t *testing.T) {
	var seen []string
	body := giiZip(t, "1", "Stand", "Stand A")
	h := &Handler{legalTransport: legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.URL.String())
		if r.Method != http.MethodGet || r.Header.Get("User-Agent") != legalUserAgent || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.URL.RawQuery != "" {
			t.Errorf("Anfrage mit Angaben zum Betrieb: %v %v", r.Method, r.Header)
		}
		return legalReply(200, body), nil
	})}
	state, err := h.legalFetchState(context.Background(), "hgb")
	if err != nil || state != "Stand A" || len(seen) != 1 || seen[0] != "https://www.gesetze-im-internet.de/hgb/xml.zip" {
		t.Fatalf("%q %v %v", state, err, seen)
	}

	// Fehlerstatus, zu groß, Weiterleitung auf einen fremden Rechner oder auf http
	for name, reply := range map[string]func() *http.Response{
		"404":     func() *http.Response { return legalReply(404, nil) },
		"zu groß": func() *http.Response { return legalReply(200, make([]byte, legalMaxZip+1)) },
		"fremd":   func() *http.Response { return legalReply(302, nil, "Location", "https://example.org/xml.zip") },
		"nur http": func() *http.Response {
			return legalReply(302, nil, "Location", "http://www.gesetze-im-internet.de/x.zip")
		},
	} {
		var hosts []string
		h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
			hosts = append(hosts, r.URL.Scheme+"://"+r.URL.Host)
			return reply(), nil
		})
		if _, err := h.legalFetchState(context.Background(), "hgb"); err == nil {
			t.Errorf("%s: angenommen", name)
		}
		for _, x := range hosts {
			if x != "https://www.gesetze-im-internet.de" {
				t.Errorf("%s: Abruf bei %s", name, x)
			}
		}
	}
}

// Mitgelieferte Vorschriften: jede mit Quelle (Fundstelle, Link, Stand); automatisch nur gesetze-im-internet.de.
func TestLegalCatalog(t *testing.T) {
	if len(legalCatalog) < 15 {
		t.Fatalf("nur %d Einträge", len(legalCatalog))
	}
	// Prüftag ist das späteste Abrufdatum im Katalog, nicht die Systemuhr.
	day := ""
	for _, e := range legalCatalog {
		day = max(day, e.Retrieved)
	}
	keys := map[string]bool{}
	for _, e := range legalCatalog {
		if keys[e.Key] || !strings.HasPrefix(e.Key, "bm-") {
			t.Errorf("%s: Schlüssel doppelt oder ohne Vorsatz", e.Key)
		}
		keys[e.Key] = true
		f := e.form()
		if _, err := parseLegalForm(f, day); err != nil {
			t.Errorf("%s: %v", e.Key, err)
		}
		if e.Rev < 1 || e.Title == "" || e.Citation == "" || e.Edition == "" || !strings.HasPrefix(e.URL, "https://") || e.Retrieved == "" {
			t.Errorf("%s: Quelle unvollständig: %+v", e.Key, e)
		}
		if _, gii := legalGIISlug(e.URL); gii != e.Auto {
			t.Errorf("%s: automatisch=%v, gesetze-im-internet=%v", e.Key, e.Auto, gii)
		}
	}
}

func TestParseLegalFormCheck(t *testing.T) {
	got, err := parseLegalForm(legalFormValues(nil), "2026-12-14")
	if err != nil || got.CheckMode != "manual" || got.Months != 12 {
		t.Fatalf("Vorgabe von Hand: %+v %v", got, err)
	}
	got, err = parseLegalForm(legalFormValues(map[string]string{"check_mode": "auto", "edition": " Stand 1 ", "responsible_id": "11111111-1111-4111-8111-111111111111"}), "2026-12-14")
	if err != nil || got.Months != 1 || got.Edition != "Stand 1" || got.CheckURL != got.URL || got.ResponsibleID == "" {
		t.Fatalf("Vorgabe automatisch: %+v %v", got, err)
	}
	for name, change := range map[string]map[string]string{
		"automatisch bei fremder Stelle": {"check_mode": "auto", "check_url": "https://publikationen.dguv.de/x"},
		"automatisch ohne Adresse":       {"check_mode": "auto", "url": ""},
		"Prüfadresse ohne https":         {"check_url": "http://example.org"},
		"Prüfart":                        {"check_mode": "x"},
		"Abstand 0":                      {"interval_months": "0"},
		"Abstand zu groß":                {"interval_months": "121"},
		"Abstand Text":                   {"interval_months": "monatlich"},
		"Person":                         {"responsible_id": "x"},
		"Stand zu lang":                  {"edition": strings.Repeat("x", 1001)},
	} {
		if _, err := parseLegalForm(legalFormValues(change), "2026-12-14"); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
}

// Ohne erfolgreiche Prüfung steht nie „aktuell“ da.
func TestLegalStatus(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	day := func(d int) *time.Time { x := now.AddDate(0, 0, -d); return &x }
	for name, c := range map[string]struct {
		s      legalSource
		autoOn bool
		want   string
	}{
		"geprüft":           {legalSource{CheckMode: "auto", Months: 1, CheckedAt: day(3)}, true, "current"},
		"nie geprüft":       {legalSource{CheckMode: "auto", Months: 1}, true, "never"},
		"nicht prüfbar":     {legalSource{CheckMode: "auto", Months: 1, CheckedAt: day(3), FailedSince: day(1)}, true, "failed"},
		"überfällig":        {legalSource{CheckMode: "auto", Months: 1, CheckedAt: day(60)}, true, "due"},
		"ausgeschaltet":     {legalSource{CheckMode: "auto", Months: 1, CheckedAt: day(3)}, false, "off"},
		"von Hand geprüft":  {legalSource{CheckMode: "manual", Months: 12, CheckedAt: day(3)}, true, "checked"},
		"von Hand fällig":   {legalSource{CheckMode: "manual", Months: 12, CreatedAt: *day(400)}, true, "due"},
		"von Hand offen":    {legalSource{CheckMode: "manual", Months: 12, CreatedAt: *day(3)}, true, "never"},
		"Änderung gefunden": {legalSource{CheckMode: "auto", Months: 1, CheckedAt: day(3), OpenProposal: true}, true, "changed"},
		"ersetzt":           {legalSource{CheckMode: "auto", ReplacedBy: "Neu"}, true, "replaced"},
	} {
		if got := legalStatus(c.s, c.autoOn, now); got != c.want {
			t.Errorf("%s: %q statt %q", name, got, c.want)
		}
	}
}

func TestLegalUpdateRightsAndGate(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for name, fn := range map[string]http.HandlerFunc{"übernehmen": h.LegalProposalAcceptWeb, "verwerfen": h.LegalProposalRejectWeb,
		"geprüft": h.LegalCheckedWeb, "schalten": h.LegalAutoWeb} {
		rec := httptest.NewRecorder()
		fn(rec, withTestUser(httptest.NewRequest("POST", "/x", nil)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: HTTP %d", name, rec.Code)
		}
	}
	id := "11111111-1111-4111-8111-111111111111"
	for path, want := range map[string]string{
		"/rechtsquellen/vorschlag/" + id + "/uebernehmen": permLegalEdit,
		"/rechtsquellen/vorschlag/" + id + "/verwerfen":   permLegalEdit,
		"/rechtsquellen/" + id + "/geprueft":              permLegalEdit,
		"/rechtsquellen/pruefung":                         permLegalAdmin,
	} {
		_, perm, ref, _, hit := matchGate("POST", path)
		if !hit || perm != want || ref != gateEverywhere {
			t.Errorf("%s: Treffer %v Recht %q Typ %q", path, hit, perm, ref)
		}
	}
}

func TestLegalPageRendersUpdates(t *testing.T) {
	tmpl := loadTestTemplates(t)
	src := legalSource{ID: "11111111-1111-4111-8111-111111111111", Title: "BetrSichV", URL: "https://www.gesetze-im-internet.de/betrsichv_2015/",
		Edition: "Stand A", CheckMode: "auto", Months: 1, Status: "failed", StatusText: "nicht prüfbar seit 01.12.2026"}
	d := LegalData{Sources: []legalSource{src}, Kinds: legalKinds, Marks: legalMarks, AutoOn: true,
		Proposals: []legalProposal{{ID: "22222222-2222-4222-8222-222222222222", Kind: "change", KindLabel: "Änderung", Title: "BetrSichV",
			Old: "Stand A", New: "Stand B", Link: src.URL, FoundText: "14.12.2026"}}}
	out := renderPage(t, tmpl, "legal", d)
	for _, want := range []string{"nicht prüfbar seit 01.12.2026", "Stand A", "Stand B", "14.12.2026"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	if strings.Contains(out, "/uebernehmen") || strings.Contains(out, "/geprueft") || strings.Contains(out, "/rechtsquellen/pruefung") {
		t.Error("nur Ansehen, aber Knöpfe sichtbar")
	}
	d.CanEdit, d.CanDelete = true, true
	out = renderPage(t, tmpl, "legal", d)
	for _, want := range []string{"/rechtsquellen/vorschlag/22222222-2222-4222-8222-222222222222/uebernehmen", "/verwerfen",
		"/rechtsquellen/" + src.ID + "/geprueft", "/rechtsquellen/pruefung"} {
		if !strings.Contains(out, want) {
			t.Errorf("Bearbeiten: %q fehlt", want)
		}
	}
}

// Maschinenverordnung und -richtlinie stehen nebeneinander: Für Altmaschinen bleibt die Richtlinie
// die Fassung, nach der sie in Verkehr gebracht wurden, sie darf also nicht als „ersetzt“ gelten.
func TestLegalCatalogMachinery(t *testing.T) {
	found := map[string]legalShipped{}
	for _, e := range legalCatalog {
		if strings.HasPrefix(e.Key, "bm-masch-") {
			found[e.Key] = e
		}
		if strings.HasPrefix(e.Replaces, "bm-masch-") {
			t.Errorf("%s ersetzt %s", e.Key, e.Replaces)
		}
	}
	for key, want := range map[string]string{"bm-masch-vo": "ab 20.01.2027", "bm-masch-rl": "bis 19.01.2027", "bm-masch-dg": "MaschinenDG"} {
		e, ok := found[key]
		if !ok || !strings.Contains(e.Title, want) || e.Replaces != "" || e.Retrieved < "2026-12-28" {
			t.Errorf("%s: %+v", key, e)
		}
		if (e.Seen != "") != (key == "bm-masch-dg") || (e.Seen != "" && !regexp.MustCompile(`^ohne Standangabe \(Inhalt [0-9a-f]{12}\)$`).MatchString(e.Seen)) {
			t.Errorf("%s: mitgelieferter Inhaltsstand %q", key, e.Seen)
		}
		// Eine Adresse mit festem Fassungsdatum zeigte bei der Wiedervorlage keine spätere Änderung.
		if regexp.MustCompile(`-20\d{6}`).MatchString(e.URL) {
			t.Errorf("%s: Link auf eine fest datierte Fassung: %s", key, e.URL)
		}
	}
	if len(found) != 3 {
		t.Errorf("%d Einträge zu Maschinen", len(found))
	}
}
