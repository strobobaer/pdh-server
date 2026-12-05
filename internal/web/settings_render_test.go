package web

import (
	"regexp"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Ausnahmen: Formulare in den Einstellseiten, die nichts Dauerhaftes aus Eingaben speichern
// (Aktion ohne Eingaben, Prüfen, Suchen). Schlüssel: Teil der Adresse (action oder hx-post).
// Jedes andere Formular muss data-settings-form (Speichern im Band) oder – in einem Bereich mit
// data-settings-watch – die Überwachung tragen, sonst gehen Eingaben still verloren (W1/N1).
var settingsFormExceptions = map[string]string{
	"/core/settings/defaults":                "Standards für alle: Aktion („Auf Vorgabe setzen“), keine Eingaben",
	"/core/settings/check-update":            "Update prüfen: Aktion",
	"/core/settings/install-update":          "Update einspielen: Aktion",
	"/core/settings/nextcloud/check":         "Nextcloud-Update prüfen: Aktion",
	"/core/settings/nextcloud/update":        "Nextcloud-Update einspielen: Aktion",
	"/core/settings/os-update/":              "Betriebssystem: Prüfen, Einspielen und der Haken (speichert sofort beim Anklicken)",
	"/admin/branding/ha-import":              "Erscheinungsbild: Import legt beim Absenden Vorlagen an",
	"/admin/branding/gallery/":               "Erscheinungsbild: Galerie – ein Klick wendet die Vorlage an",
	"/upload":                                "Erscheinungsbild: Logo hochladen (Datei, eigener Knopf)",
	"/admin/server-config/ha/setup":          "Ausfallschutz: Einrichtung des Verbunds, eigener Knopf",
	"/peers":                                 "VPN: legt Zugänge an bzw. sperrt/löscht sie, eigener Knopf",
	"/bulk":                                  "VPN: legt Zugänge für mehrere Personen an, eigener Knopf",
	"/admin/server-config/nextcloud/":        "Nextcloud: Konto einrichten/abgleichen bzw. Mailversand, eigener Knopf",
	"/admin/server-config/nextcloud-theming": "Nextcloud: Erscheinungsbild übertragen, eigener Knopf",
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

func exceptionFor(target string) (string, bool) {
	if target == "" {
		return "Suche oder Filter ohne Speicherwirkung", true
	}
	for k, why := range settingsFormExceptions {
		if strings.Contains(target, k) {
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
				if _, ok := exceptionFor(targets[i]); !ok && !seen[targets[i]] {
					seen[targets[i]] = true
					t.Errorf("%s (%s): Formular %q ohne data-settings-form, Überwachung oder Ausnahme", leaf, where, targets[i])
				}
			}
		}
		if got, want := marked > 0, settingsLeafHasForm(leaf); got != want {
			t.Errorf("%s (%s): Formulare mit data-settings-form: %v, settingsLeafHasForm: %v", leaf, where, got, want)
		}
	}
	for _, tab := range tabs {
		d := frameTestData(true)
		d.Page = "server-config"
		d.Tab = tab
		d.Groups = groups
		d.Policy = &users.PasswordPolicy{}
		d.Unifi.Can, d.Omada.Can, d.SNMP.Can = true, true, true
		d.VPN.Admin, d.VPN.NewFrame, d.DR.NewFrame = true, true, true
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
