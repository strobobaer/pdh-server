package web

import (
	"bytes"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestEasyValidate(t *testing.T) {
	ok := easyReportIn{Type: "fault", Name: "  Ayşe Yılmaz ", Text: " Band steht ", Kind: "electrical", State: "stopped"}
	if err := easyValidate(&ok); err != nil || ok.Name != "Ayşe Yılmaz" || ok.Text != "Band steht" {
		t.Fatalf("gültige Meldung abgelehnt: %v %+v", err, ok)
	}
	for field, bad := range map[string]easyReportIn{
		"type":  {Type: "task", Name: "Max", Text: "abc", Kind: "electrical", State: "running"},
		"name":  {Type: "fault", Name: strings.Repeat("M", 81), Text: "abc", Kind: "electrical", State: "running"},
		"text":  {Type: "ticket", Name: "Max", Text: "x", Kind: "mechanical", State: "running"},
		"kind":  {Type: "fault", Name: "Max", Text: "abc", Kind: "hydraulic", State: "running"},
		"state": {Type: "fault", Name: "Max", Text: "abc", Kind: "mechanical", State: "broken"},
	} {
		if err := easyValidate(&bad); err == nil || err.Error() != field {
			t.Errorf("%s: Fehler erwartet, erhalten %v", field, err)
		}
	}
	// ohne Namen: die Seite fragt nicht mehr danach
	anon := easyReportIn{Type: "ticket", Text: "Handschuhe fehlen", Kind: "mechanical", State: "running"}
	if err := easyValidate(&anon); err != nil {
		t.Errorf("Meldung ohne Namen abgelehnt: %v", err)
	}
	if _, desc := easyCompose(anon, anon.Text, "Deutsch", true); !strings.Contains(desc, "Gemeldet per QR-Code (Easy-Mode) · mechanisch") || strings.Contains(desc, " von") {
		t.Errorf("Meldung ohne Namen falsch:\n%s", desc)
	}
}

func TestEasyCompose(t *testing.T) {
	in := easyReportIn{Name: "Ayşe", Text: "Bant durdu, motor çok ısındı", Kind: "electrical", State: "stopped"}
	title, desc := easyCompose(in, "Band steht, Motor sehr heiß geworden", "Türkçe", true)
	if title != "Band steht, Motor sehr heiß geworden" {
		t.Errorf("Titel = %q", title)
	}
	de, orig := strings.Index(desc, "Band steht"), strings.Index(desc, "Bant durdu")
	if de < 0 || orig < 0 || de > orig {
		t.Errorf("deutscher Text muss über dem Original stehen:\n%s", desc)
	}
	for _, want := range []string{"Original (Türkçe)", "von: Ayşe", "elektrisch", "Anlage steht"} {
		if !strings.Contains(desc, want) {
			t.Errorf("Beschreibung ohne %q:\n%s", want, desc)
		}
	}
	// ohne Übersetzung: Original bleibt, mit Hinweis
	_, desc = easyCompose(in, "", "Türkçe", false)
	if !strings.HasPrefix(desc, "Bant durdu") || !strings.Contains(desc, "Übersetzung nicht verfügbar") {
		t.Errorf("Rückfall ohne Übersetzung falsch:\n%s", desc)
	}
	// deutsch eingegeben: kein Original-Block
	_, desc = easyCompose(easyReportIn{Name: "Max", Text: "Kette gerissen", Kind: "mechanical", State: "running"}, "Kette gerissen", "Deutsch", true)
	if strings.Contains(desc, "Original") || !strings.Contains(desc, "mechanisch · Anlage läuft") {
		t.Errorf("deutsche Meldung falsch:\n%s", desc)
	}
	// langer Text: Titel gekürzt
	long := strings.Repeat("Sehr lange Beschreibung ", 10)
	if title, _ := easyCompose(easyReportIn{Text: long, Kind: "mechanical", State: "running"}, long, "Deutsch", true); len([]rune(title)) > 80 {
		t.Errorf("Titel zu lang: %d", len([]rune(title)))
	}
}

func TestEasyLimiter(t *testing.T) {
	l := &easyLimiter{hits: map[string][]time.Time{}}
	now := time.Now()
	for i := 0; i < 3; i++ {
		if !l.allow("ip:1", 3, time.Minute, now) {
			t.Fatalf("Meldung %d abgelehnt", i+1)
		}
	}
	if l.allow("ip:1", 3, time.Minute, now) {
		t.Error("vierte Meldung in der Minute hätte gebremst werden müssen")
	}
	if !l.allow("ip:2", 3, time.Minute, now) {
		t.Error("andere Adresse darf nicht gebremst sein")
	}
	if !l.allow("ip:1", 3, time.Minute, now.Add(61*time.Second)) {
		t.Error("nach Ablauf wieder erlaubt")
	}
	// Weitergereichte Adressen zählen nur vom eigenen Rechner (Tunnel/nginx);
	// von außen sind sie frei erfunden und dürfen die Bremse nicht umgehen.
	for _, c := range []struct{ remote, xff, cf, want string }{
		{"192.0.2.1:1234", "10.0.0.7", "", "192.0.2.1"},                       // fremder Absender: Kopfzeile ignorieren
		{"192.0.2.1:1234", "", "10.0.0.9", "192.0.2.1"},                       // auch CF-Connecting-IP nicht
		{"127.0.0.1:5000", "6.6.6.6, 10.0.0.7", "", "10.0.0.7"},               // Tunnel: letzter Eintrag (vom Proxy angehängt)
		{"127.0.0.1:5000", "6.6.6.6, 10.0.0.7", "203.0.113.5", "10.0.0.7"},    // CF-Connecting-IP ist nur ein Merkmal, nie die Quelle
		{"[::1]:5000", "", "", "::1"},                                         // lokal ohne Kopfzeile
		{"127.0.0.1:5000", "kein-ip", "", "127.0.0.1"},                        // Unsinn wird ignoriert
	} {
		r := httptest.NewRequest("POST", "/e/x/report", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.cf != "" {
			r.Header.Set("CF-Connecting-IP", c.cf)
		}
		if got := easyClient(r); got != c.want {
			t.Errorf("remote=%s xff=%q cf=%q: Absender = %q, erwartet %q", c.remote, c.xff, c.cf, got, c.want)
		}
	}
}

func TestEasyPageRenders(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	for _, lang := range []string{"de", "tr"} {
		c, _ := tmpl.Clone()
		c = bindLang(c, lang)
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "easy.gohtml")); err != nil {
			t.Fatal(err)
		}
		d := EasyPageData{AssetID: "11111111-1111-4111-8111-111111111111", AssetName: "Bandsäge 2", AssetPath: "Halle A › Linie 1", TypeIcon: "⚙️",
			LoginURL: "/login?next=/a/11111111-1111-4111-8111-111111111111", Recent: []easyRecent{{Type: "Störung", Title: "Kette gerissen", When: "08.10. 09:12", Status: "Offen"}}}
		d.Lang = lang
		var buf bytes.Buffer
		if err := c.ExecuteTemplate(&buf, "easy.gohtml", d); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		out := buf.String()
		checkScripts(t, "easy", out)
		if strings.Contains(out, `id="ez-name"`) {
			t.Errorf("%s: Easy-Mode fragt noch nach dem Namen", lang)
		}
		for _, want := range []string{"Bandsäge 2", "Kette gerissen", `data-start="fault"`, `data-start="ticket"`, `href="/login?next=/a/11111111-1111-4111-8111-111111111111"`,
			`'X-PDH-Easy': '1'`, `data-value="electrical"`, `data-value="stopped"`, `id="ez-website"`} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: Seite ohne %q", lang, want)
			}
		}
		if lang == "tr" && (!strings.Contains(out, "Makine durdu") || !strings.Contains(out, `lang="tr"`)) {
			t.Error("türkische Oberfläche nicht übersetzt")
		}
		// kein Zugang zu internen Seiten: keine Navigation, kein Chat
		if strings.Contains(out, `id="pdh-nav"`) || strings.Contains(out, "/chat") {
			t.Error("Easy-Mode zeigt interne Navigation")
		}
	}
}

func TestEasyTestModeForAdmins(t *testing.T) {
	tmpl := loadTestTemplates(t)
	c, _ := tmpl.Clone()
	c = bindLang(c, "de")
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "easy.gohtml")); err != nil {
		t.Fatal(err)
	}
	d := EasyPageData{AssetID: "11111111-1111-4111-8111-111111111111", AssetName: "Bandsäge 2", Test: true}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "easy.gohtml", d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !regexp.MustCompile(`TEST =\s*true\b`).MatchString(out) {
		t.Error("Test-Kennzeichen fehlt im Skript")
	}
	for _, want := range []string{"Testansicht (Admin)", "test: TEST", `value="/e/11111111-1111-4111-8111-111111111111?test=1"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Testansicht ohne %q", want)
		}
	}

	// Knopf an der Anlage nur für Admins
	d2 := InfraDetailData{Node: InfraNodeView{ID: "n1", Name: "Presse 3"}, Types: infraTypes}
	if strings.Contains(renderPage(t, tmpl, "infra_detail", d2), "Easy-Mode testen") {
		t.Error("Knopf ohne Admin-Recht sichtbar")
	}
	d2.CanManageRoles = true
	if !strings.Contains(renderPage(t, tmpl, "infra_detail", d2), `href="/e/n1?test=1"`) {
		t.Error("Knopf „Easy-Mode testen“ fehlt für Admins")
	}
}
