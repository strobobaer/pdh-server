package web

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/ha"
)

// Ausnahmen: Formulare in den Einstellseiten, die nichts Dauerhaftes aus Eingaben speichern
// (Aktion ohne Eingaben, Prüfen, Suchen). Schlüssel: Teil der Adresse (action oder hx-post).
// Jedes andere Formular muss data-settings-form (Speichern im Band) oder – in einem Bereich mit
// data-settings-watch – die Überwachung tragen, sonst gehen Eingaben still verloren (W1/N1).
var settingsFormExceptions = map[string]string{
	"/core/settings/defaults":                 "Standards für alle: Aktion („Auf Vorgabe setzen“), keine Eingaben",
	"/core/settings/check-update":             "Update prüfen: Aktion",
	"/core/settings/install-update":           "Update einspielen: Aktion",
	"/core/settings/nextcloud/check":          "Nextcloud-Update prüfen: Aktion",
	"/core/settings/nextcloud/update":         "Nextcloud-Update einspielen: Aktion",
	"/core/settings/os-update/":               "Betriebssystem: Prüfen, Einspielen und der Haken (speichert sofort beim Anklicken)",
	"/admin/branding/ha-import":               "Erscheinungsbild: Import legt beim Absenden Vorlagen an",
	"/admin/branding/gallery/":                "Erscheinungsbild: Galerie – ein Klick wendet die Vorlage an",
	"/admin/branding/upload":                  "Erscheinungsbild: Logo hochladen (Datei, eigener Knopf)",
	"/admin/branding/app/upload":              "Erscheinungsbild: App-Symbol hochladen (Datei, eigener Knopf)",
	"/admin/branding/export/upload":           "Erscheinungsbild: Exportlogo hochladen (Datei, eigener Knopf)",
	"/admin/branding/print/upload":            "Erscheinungsbild: Druckkopf hochladen (Datei, eigener Knopf)",
	"/admin/branding/login-bg/upload":         "Erscheinungsbild: Anmelde-Hintergrund hochladen (Datei, eigener Knopf)",
	"/admin/branding/work-bg/upload":          "Erscheinungsbild: Arbeitsflächen-Hintergrund hochladen (Datei, eigener Knopf)",
	"/admin/branding/start-image/upload":      "Erscheinungsbild: Startbild der App hochladen (Datei, eigener Knopf)",
	"/admin/server-config/ha/setup":           "Ausfallschutz: Einrichtung des Verbunds, eigener Knopf",
	"/admin/server-config/ha/join-code":       "Ausfallschutz: Beitrittscode erzeugen, Aktion",
	"/admin/server-config/ha/maintenance":     "Ausfallschutz: Automatik an/aus, Aktion ohne Eingaben",
	"/admin/server-config/ha/command":         "Ausfallschutz: Rollen tauschen bzw. Übernahme erzwingen (mit Bestätigung), Aktion",
	"/admin/server-config/ha/remove":          "Ausfallschutz: Knoten entfernen, Aktion",
	"/admin/server-config/ha/faulty-allow":    "Ausfallschutz: fehlerhaften Stand wieder zulassen, Aktion",
	"/admin/server-config/ha/catch-up":        "Ausfallschutz: passiven Server nachziehen (mit Bestätigung), Aktion",
	"/admin/server-config/update-window":      "Update-Fenster des Einzelservers: nur „Wieder zulassen“ ist unmarkiert (das Fensterformular trägt data-settings-form)",
	"/admin/server-config/ha/vip-test":        "Ausfallschutz: Adresse testen (Prüfung, speichert nichts)",
	"/admin/server-config/ha/hooks-run":       "Ausfallschutz: Skripte jetzt ausführen, Aktion",
	"/admin/server-config/ha/diverged-delete": "Ausfallschutz: abgezweigte Daten löschen (mit Bestätigung), Aktion",
	"/admin/server-config/ha/mirror-":         "Ausfallschutz: Dateispiegelung – Abgleichen, Bestätigen, Papierkorb leeren, Aktionen",
	"/wartung/":                               "Update-Fortschritt: Durchführen bzw. Absagen, Aktion",
	"/vpn/peers":                              "VPN: legt Zugänge an bzw. sperrt/löscht sie, eigener Knopf",
	"/vpn/bulk":                               "VPN: legt Zugänge für mehrere Personen an, eigener Knopf",
	"/admin/server-config/nextcloud/":         "Nextcloud: Konto einrichten/abgleichen bzw. Mailversand, eigener Knopf",
	"/admin/server-config/nextcloud-theming":  "Nextcloud: Erscheinungsbild übertragen, eigener Knopf",
}

var formOpenRe = regexp.MustCompile(`(?s)<form\b[^>]*>`)
var formAttrRe = regexp.MustCompile(`(?:action|hx-post)="([^"]*)"`)

// formsOf: <form>-Tags im Text samt Adresse (action oder hx-post).
func formsOf(s string) (tags, targets []string) {
	for _, m := range formOpenRe.FindAllString(s, -1) {
		t := ""
		if a := formAttrRe.FindStringSubmatch(m); a != nil {
			t = a[1]
		}
		tags, targets = append(tags, m), append(targets, t)
	}
	return tags, targets
}

// exceptionFor: Ausnahme nach Anfang der Adresse (nicht „irgendwo enthalten“). Ein Formular ohne
// Adresse gilt nur als Ausnahme, wenn es ausdrücklich ein Suchformular (method="get") ist.
func exceptionFor(target, tag string) (string, bool) {
	if target == "" {
		if strings.Contains(tag, `method="get"`) || strings.Contains(tag, `method="dialog"`) { // Suche bzw. Dialog (schließt nur)
			return "Suche oder Filter ohne Speicherwirkung", true
		}
		return "", false
	}
	for k, why := range settingsFormExceptions {
		if strings.HasPrefix(target, k) {
			return why, true
		}
	}
	return "", false
}

// Jedes gerenderte Formular der Einstellseiten (je Reiter der Server-Einstellungen und je
// Abschnitt der Core-Einstellungen, abgeleitet aus dem Einstellbaum) trägt data-settings-form,
// steht in einem Bereich mit data-settings-watch oder hat eine begründete Ausnahme; „Speichern“
// im Band gibt es genau dann, wenn ein Formular mit data-settings-form da ist (W1/N1/N3).
func TestSettingsFormRendered(t *testing.T) {
	var tabs, cores []string
	for _, k := range allSettingsLeafKeys() {
		switch {
		case strings.HasPrefix(k, "srv:"):
			tabs = append(tabs, strings.TrimPrefix(k, "srv:"))
		case strings.HasPrefix(k, "core:"):
			cores = append(cores, strings.TrimPrefix(k, "core:"))
		}
	}
	if len(tabs) < 10 || len(cores) != len(coreSectionKeys) {
		t.Fatalf("Einstellbaum: %d Reiter, %d Abschnitte (Kernabschnitte %d)", len(tabs), len(cores), len(coreSectionKeys))
	}
	var groups []envGroupView
	for _, g := range envGroups {
		groups = append(groups, envGroupView{Key: g.Key, Label: g.Label, Icon: "ti-settings"})
	}
	check := func(leaf, where, body string, watch bool) {
		tags, targets := formsOf(body)
		marked := 0
		seen := map[string]bool{}
		for i, tag := range tags {
			switch {
			case strings.Contains(tag, "data-settings-form="):
				marked++
			case watch || strings.Contains(tag, "data-settings-watch"):
			default:
				if _, ok := exceptionFor(targets[i], tag); !ok && !seen[tag] {
					seen[tag] = true
					t.Errorf("%s (%s): Formular %q ohne data-settings-form, Überwachung oder Ausnahme: %s", leaf, where, targets[i], tag)
				}
			}
		}
		// Zwischenspeicher: nur Karten mit eigenem Knopf (überwacht) – das Band sendet sie mit diesem Knopf
		if got, want := marked > 0 || leaf == "srv:cache" || leaf == "srv:vault", settingsLeafHasForm(leaf); got != want {
			t.Errorf("%s (%s): Formulare mit data-settings-form: %v, settingsLeafHasForm: %v", leaf, where, got, want)
		}
	}
	for _, tab := range tabs {
		d := frameTestData(true)
		d.Page = "server-config"
		d.Tab = tab
		d.Groups = groups
		d.Policy = &users.PasswordPolicy{}
		d.Unifi.Can, d.Omada.Can, d.SNMP.Can, d.Vault.Can, d.InternetCan = true, true, true, true, true
		d.Unifi.NewFrame, d.Omada.NewFrame, d.SNMP.NewFrame = true, true, true // im Betrieb setzt sie der Handler (newFrameFor)
		d.SNMP.Profiles = []snmpProfileRow{{SNMPProfile: SNMPProfile{ID: "p1", Name: "Drucker"}}}
		d.VPN.Admin, d.VPN.NewFrame, d.DR.NewFrame, d.VPN.Base = true, true, true, "/vpn" // im Betrieb ist Base „/vpn“
		out := renderFrameForTest(t, "server_config", d)
		marker := `data-pane="` + tab + `"`
		i := strings.Index(out, marker)
		if i < 0 {
			t.Errorf("srv:%s: Fläche fehlt", tab)
			continue
		}
		start := strings.LastIndex(out[:i], "<div")
		rest := out[i+len(marker):]
		end := len(out)
		if j := strings.Index(rest, `data-pane="`); j >= 0 {
			end = i + len(marker) + j
		}
		pane := out[start:end]
		open := pane[:strings.Index(pane, ">")+1]
		watch := strings.Contains(open, "data-settings-watch")
		check("srv:"+tab, "Reiter", pane, watch)
		switch tab {
		case "esppdh", "unifi", "omada", "snmp":
			if !watch {
				t.Errorf("srv:%s: Bereich ohne data-settings-watch", tab)
			}
		}
	}
	var full CoreSettingsPageData
	for _, c := range classicAdminCases(t)["core_settings"] {
		if c.name == "full" {
			full = c.data.(CoreSettingsPageData)
		}
	}
	for _, k := range cores {
		d := full
		d.NewFrame, d.Section, d.secOK = true, k, nil
		check("core:"+k, "Abschnitt", renderCoreContent(t, d), false)
	}
}

// haFilledViews: Ausfallschutz mit Daten – beide Äste der Vorlagen (aktiv/Verbund mit Wartungsfenster,
// Fingerabdruck der Hooks, Spiegel, abgezweigte Daten, Nachfrage; passiv mit Wartung). Ohne diese
// Daten bliebe der Großteil der Formulare im Test unsichtbar.
func haFilledViews() []haView {
	now := time.Now()
	win := ha.DefaultWindow()
	win.Mode = "daily"
	a := haView{NewFrame: true, Installed: true, JoinCode: "code", JoinCmd: "cmd", JoinExpires: now.Add(time.Hour),
		Window: win, Faulty: []string{"abc123"}, Update: ha.UpdateView{Active: true, Phase: "nachfrage", AskUntil: now.Add(time.Hour), ToVersion: "1.0.0"},
		CanConfirmUpdate: true, CanAbortUpdate: true, MirrorCan: true, MirrorAdmin: true, WitnessStale: "Zeuge veraltet", WitnessCmd: "cmd"}
	a.Status = haStatus{Configured: true, Mode: "duo", CAHolder: true, Observe: true,
		Self:   haNode{ID: "pdh", Kind: "node", Role: "aktiv", Commit: "abc"},
		Peers:  []haNode{{ID: "pdh-server", Kind: "node", Role: "passiv", PG: "standby", Diverged: []haDiverged{{ID: "d1", At: now, Tables: []haTableChange{{Table: "t", Insert: 1}}}}}},
		Mirror: &haMirror{On: true}}
	a.Status.Access.VIP, a.Status.Access.VIPOn = "10.77.1.50/24", true
	a.Status.Access.Hooks.Names = []string{"skript"}
	b := a
	b.Update, b.JoinCode, b.Faulty = ha.UpdateView{}, "", nil
	b.Status.Self.Role, b.Status.Maint, b.Status.Observe, b.Status.CAHolder = "passiv", true, false, false
	b.Status.Peers = append([]haNode{{ID: "wz", Kind: "witness"}}, b.Status.Peers...)
	return []haView{a, b}
}

// Das Ausfallschutz-Reiter mit gefüllten Daten: Formulare mit Eingaben tragen data-settings-form
// (Wartungsfenster, Zeiten, Zugangsweg, Skripte, Dateispiegelung), alles andere ist eine begründete
// Ausnahme (reine Aktionen).
func TestSettingsFormRenderedHAFilled(t *testing.T) {
	var groups []envGroupView
	for _, g := range envGroups {
		groups = append(groups, envGroupView{Key: g.Key, Label: g.Label, Icon: "ti-settings"})
	}
	want := []string{"Wartungsfenster", "Ausfallschutz: Zeiten", "Ausfallschutz: Zugangsweg", "Ausfallschutz: Skripte bei Umschaltung", "Ausfallschutz: Dateispiegelung"}
	for i, v := range haFilledViews() {
		d := frameTestData(true)
		d.Page, d.Tab, d.Groups, d.Policy = "server-config", "dr", groups, &users.PasswordPolicy{}
		d.DR.NewFrame, d.DR.HA = true, v
		d.DR.Single = maintSingle{Available: true, Window: v.Window, Faulty: []string{"x"}}
		if i == 0 { // Verbund: das Fenster des Einzelservers gibt es nur dort ohne Verbund
			d.DR.Single.Available = false
		}
		out := renderFrameForTest(t, "server_config", d)
		pane := out
		if j := strings.Index(out, `data-pane="dr"`); j >= 0 {
			pane = out[j:]
		}
		tags, targets := formsOf(pane)
		marked := map[string]bool{}
		for k, tag := range tags {
			if m := regexp.MustCompile(`data-settings-form="([^"]*)"`).FindStringSubmatch(tag); m != nil {
				marked[m[1]] = true
				continue
			}
			if _, ok := exceptionFor(targets[k], tag); !ok && !strings.Contains(tag, "data-settings-watch") {
				t.Errorf("Ansicht %d: Formular %q ohne data-settings-form oder Ausnahme: %s", i, targets[k], tag)
			}
		}
		if i == 0 {
			for _, w := range want {
				if !marked[w] {
					t.Errorf("Ansicht %d: Formular %q nicht als Einstellformular markiert (%v)", i, w, marked)
				}
			}
		}
		if i == 1 && !marked["Wartungsfenster"] {
			t.Errorf("Ansicht %d: Wartungsfenster nicht markiert", i)
		}
	}
	// Einzelserver: Fenster des Update-Agenten
	d := frameTestData(true)
	d.Page, d.Tab, d.Groups, d.Policy = "server-config", "dr", groups, &users.PasswordPolicy{}
	win := ha.DefaultWindow()
	d.DR.NewFrame = true
	d.DR.HA.NewFrame = true
	d.DR.Single = maintSingle{Available: true, Window: win, Faulty: []string{"x"}}
	out := renderFrameForTest(t, "server_config", d)
	if !strings.Contains(out, `data-settings-form="Wartungsfenster"`) {
		t.Errorf("Einzelserver: Wartungsfenster nicht als Einstellformular markiert")
	}
	// klassischer Rahmen: kein neues Attribut
	d.NewFrame, d.DR.NewFrame, d.DR.HA.NewFrame = false, false, false
	if strings.Contains(renderFrameForTest(t, "server_config", d), "data-settings-form") {
		t.Errorf("klassischer Rahmen: data-settings-form darf dort nicht erscheinen")
	}
}
