package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Aufgabe 5 (Baum und Detail Paket 3a): jede Karte der Core-Einstellungen gehört zu genau
// einem Abschnitt; im neuen Rahmen zeigt die Seite nur den gewählten Abschnitt.

func TestCoreSectionsInTemplate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "core_settings.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, k := range coreSectionKeys {
		want := 1
		if k == "updates" { // GitHub-Updates und automatische Prüfung
			want = 2
		}
		if got := strings.Count(src, `{{if $.Sec "`+k+`"}}`); got != want {
			t.Errorf("Abschnitt %q: %d Karten-Bedingungen statt %d", k, got, want)
		}
	}
}

func TestCoreSettingsSectionRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := func(section string) CoreSettingsPageData {
		d := CoreSettingsPageData{Origin: "Störungen", Notice: "Gespeichert-Hinweis", Section: section,
			CanSetupEdit: true, CanDowntimeEdit: true, CanTimeAdmin: true, CanTerminalSettings: true}
		d.NewFrame = true
		return d
	}
	const tile = "/core/settings/microsoft" // Kachel-Karte „Verwaltung“

	one := renderPage(t, tmpl, "core_settings", base("push"))
	if !strings.Contains(one, "Push-Benachrichtigungen aufs Handy") {
		t.Error("Abschnitt push: Karte fehlt")
	}
	// W2 (Aufgabe 12, Korrekturrunde 1): keine zweite Überschrift, die Karte in voller Breite
	for _, no := range []string{"Standard-Fälligkeiten", tile, "<h1", "Systemweite Einstellungen und Updates", "grid-template-columns:1fr 1fr;gap:14px"} {
		if strings.Contains(one, no) {
			t.Errorf("Abschnitt push: %q darf nicht vorkommen", no)
		}
	}
	if !strings.Contains(one, `class="grid2" style="grid-template-columns:1fr;gap:14px"`) {
		t.Error("Abschnitt push: Karte nicht in voller Breite")
	}
	if !strings.Contains(one, "Gespeichert-Hinweis") {
		t.Error("Abschnitt push: Hinweis (Notice) fehlt")
	}
	if !strings.Contains(one, "Du kommst gerade aus: <b>Störungen</b>") { // origin_hint steht oben
		t.Error("Abschnitt push: Herkunftshinweis fehlt")
	}

	// Ohne gültigen Abschnitt (nur noch über ein nicht erlaubtes ?abschnitt= – sonst Cockpit bzw.
	// erstes Blatt, Ruling W1) zeigt der neue Rahmen alle eigenen Karten zweispaltig.
	all := renderPage(t, tmpl, "core_settings", base(""))
	if !strings.Contains(all, "grid-template-columns:1fr 1fr;gap:14px") {
		t.Error("ohne Abschnitt: nicht zweispaltig")
	}
	for _, no := range []string{tile, "<h1", "Systemweite Einstellungen und Updates"} {
		if strings.Contains(all, no) {
			t.Errorf("ohne Abschnitt: %q darf nicht vorkommen", no)
		}
	}
	for _, yes := range []string{"Standard-Fälligkeiten", "Push-Benachrichtigungen aufs Handy", "GitHub-Updates",
		"Auto-Logout", "Leitstand: Wer führt aus?"} {
		if !strings.Contains(all, yes) {
			t.Errorf("ohne Abschnitt: Karte %q fehlt", yes)
		}
	}

	// Klassisch: Kacheln (nur mit Rollenverwaltung, Aufgabe 8) und Überschrift bleiben.
	cl := base("push")
	cl.NewFrame, cl.CanManageRoles = false, true
	classic := renderPage(t, tmpl, "core_settings", cl)
	if !strings.Contains(classic, tile) || !strings.Contains(classic, "<h1") || !strings.Contains(classic, "Systemweite Einstellungen und Updates") ||
		!strings.Contains(classic, "grid-template-columns:1fr 1fr;gap:14px") {
		t.Error("klassischer Rahmen: Kachel-Karte oder Überschrift fehlt")
	}
}

// Je Abschnitt genau seine Karten: eine vertauschte Zuordnung in der Vorlage fällt auf.
func TestCoreSettingsEachSection(t *testing.T) {
	titles := map[string][]string{
		"vorgaben":        {"Standards für alle"},
		"faelligkeiten":   {"Standard-Fälligkeiten"},
		"verantwortliche": {"Verantwortliche aus der Infrastruktur"},
		"abschluss":       {"Instandhaltung: Zuweisungen und „Wer war dabei?“"},
		"easy":            {"Easy-Mode: Melden per QR-Code"},
		"abmelden":        {"Inaktivität bis Auto-Logout"},
		"push":            {"Push-Benachrichtigungen aufs Handy"},
		"updates":         {"Repository: strobobaer/pdh-server", "Regelmäßig nach Updates suchen"},
		"betriebssystem":  {`ti-cpu"></i> Betriebssystem`},
		"nextcloud":       {"Nextcloud-Updates"},
		"ruestzeiten":     {"Rüstzeiten: Höchstdauer und Karenzzeit"},
		"stillstaende":    {"Stillstände: automatisch archivieren"},
		"zeiterfassung":   {"Zeiterfassung: Regelarbeitszeit"},
		"terminal":        {"Anlagenterminal: Rückkehrzeit"},
		"leitstand":       {"Leitstand: Wer führt aus?"},
	}
	for _, k := range coreSectionKeys { // Wächter: neuer Schlüssel braucht einen Tabelleneintrag
		if len(titles[k]) == 0 {
			t.Fatalf("Abschnitt %q fehlt in der Tabelle", k)
		}
	}
	if len(titles) != len(coreSectionKeys) {
		t.Fatalf("Tabelle hat %d Einträge, coreSectionKeys %d", len(titles), len(coreSectionKeys))
	}
	tmpl := loadTestTemplates(t)
	for _, k := range coreSectionKeys {
		d := CoreSettingsPageData{Section: k, CanSetupEdit: true, CanDowntimeEdit: true, CanTimeAdmin: true, CanTerminalSettings: true,
			Defaults: DefaultsView{Allowed: true}, OS: &osView{}, NC: &ncUpdateView{}}
		d.NewFrame = true
		page := renderPage(t, tmpl, "core_settings", d)
		for key, list := range titles {
			for _, title := range list {
				if has := strings.Contains(page, title); has != (key == k) {
					t.Errorf("Abschnitt %q: Karte %q (Abschnitt %q) %s", k, title, key,
						map[bool]string{true: "fehlt", false: "darf nicht erscheinen"}[key == k])
				}
			}
		}
	}
}

func TestCoreSecFormula(t *testing.T) {
	d := CoreSettingsPageData{}
	if !d.Sec("push") {
		t.Error("ohne Abschnitt und ohne secOK sind alle Karten da")
	}
	d.Section = "push"
	if !d.Sec("push") || d.Sec("easy") {
		t.Error("Abschnitt push zeigt nur push")
	}
	d.secOK = map[string]bool{"push": false}
	if d.Sec("push") {
		t.Error("secOK=false sperrt die Karte")
	}
}
