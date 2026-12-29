package web

import (
	"strings"
)

// Baum und Detail Paket 3a – Verwaltung, Aufgabe 9: Menüband der Einstellseiten. Gruppe
// „Abschnitt“ mit „Speichern“ und „Verwerfen“ (pdh-settings.js), Gruppe „Seite“ mit den
// seitenweiten Aktionen (Server neu starten, Protokoll ansehen, Quellcode, Verwaltungswerkzeuge)
// und die Einstellseiten in Strg+K. Nur im neuen Rahmen (BaseData.Settings).

const (
	settingsWhyNoForm  = "Dieser Abschnitt hat nur Aktionen – nichts zu speichern."
	settingsWhyOwnSave = "Diese Seite speichert noch über ihre eigenen Knöpfe."
	settingsWhyNoBoot  = "Der Neustart ist auf diesem Server nicht eingerichtet."
	// Rückfrage vor „Server neu starten“ – wie im klassischen Kopf der Server-Einstellungen
	settingsRestartAsk = "PDH jetzt neu starten? Alle Benutzer sind für einige Sekunden getrennt; laufende Eingaben gehen nicht verloren, wenn sie gespeichert sind."
)

// settingsLeafHasForm: hat das Blatt mindestens ein Einstellformular (F1: ein Formular, das
// Werte speichert, mit „Speichern“ im Band)? Core-Abschnitte außer „Standards für alle“ und
// „Betriebssystem“ (nur Aktionen), die Reiter der Server-Einstellungen, deren Formulare die Seite mit data-settings-form markiert
// (TestSettingsFormRendered prüft das an den gerenderten Reitern).
// Eigene Seiten (nav:, page:) speichern noch über ihre Knöpfe (F8).
func settingsLeafHasForm(leaf string) bool {
	switch {
	case leaf == "nav:security": // Seite Security: ein Formular, Speichern im Band
		return true
	case strings.HasPrefix(leaf, "core:"):
		k := strings.TrimPrefix(leaf, "core:")
		// „vorgaben“ und „betriebssystem“ haben nur Aktionen (der Haken im Betriebssystem-Abschnitt
		// speichert sofort beim Anklicken)
		return coreSectionKnown(k) && k != "vorgaben" && k != "betriebssystem"
	case strings.HasPrefix(leaf, "srv:"):
		tab := strings.TrimPrefix(leaf, "srv:")
		for _, g := range envGroups {
			if g.Key == tab {
				return true
			}
		}
		switch tab {
		// unifi, omada und snmp speichern per htmx über das Band (die Seite bleibt stehen); „esppdh“ hat nur Aktionen
		case "passwords", "branding", "dr", "vpn", "unifi", "omada", "snmp", "cache", "vault":
			return true
		}
	}
	return false
}

// settingsBandGroups: Gruppen „Abschnitt“ und „Seite“ des Menübands der Einstellseiten; ohne
// Einstellbaum (b.Settings == nil) keine. Die Gruppen stehen vor den Gruppen der Seite selbst.
func settingsBandGroups(b *BaseData) []ribbonGroup {
	f := b.Settings
	if f == nil {
		return nil
	}
	l := func(s string) string { return tr(b.Lang, s) }
	save := ribbonItem{Key: "settings-save", Label: l("Speichern"), Icon: "ti-device-floppy", Action: "settings-save", Primary: true,
		Tip: l("Änderungen in diesem Abschnitt speichern")}
	reset := ribbonItem{Key: "settings-reset", Label: l("Verwerfen"), Icon: "ti-restore", Action: "settings-reset",
		Tip: l("Eingaben in diesem Abschnitt zurücknehmen")}
	if !f.Form {
		why := l(settingsWhyNoForm)
		if f.Sel.Leaf != "" && !strings.HasPrefix(f.Sel.Leaf, "core:") && !strings.HasPrefix(f.Sel.Leaf, "srv:") {
			why = l(settingsWhyOwnSave)
		}
		save.Why, reset.Why = why, why
	}
	var groups []ribbonGroup
	if !f.Cockpit { // das Cockpit speichert über sein Raster (Gruppe „Cockpit“, page_actions.go)
		groups = append(groups, ribbonGroup{Label: l("Abschnitt"), Items: []ribbonItem{save, reset}})
	}

	var page []ribbonItem
	switch b.Page {
	case "server-config":
		restart := ribbonItem{Key: "settings-restart", Label: l("Server neu starten"), Icon: "ti-refresh",
			Post: "/admin/server-config/restart", Confirm: l(settingsRestartAsk)}
		if !f.CanRestart {
			restart = ribbonItem{Key: "settings-restart", Label: restart.Label, Icon: restart.Icon, Why: l(settingsWhyNoBoot)}
		}
		page = append(page, restart)
		if f.CanLogs {
			page = append(page, ribbonItem{Key: "settings-logs", Label: l("Protokoll ansehen"), Icon: "ti-file-analytics", Href: "/admin/server-config/logs"})
		}
	case "core-settings":
		if f.CanCode {
			page = append(page, ribbonItem{Key: "settings-code", Label: l("Quellcode"), Icon: "ti-code", Href: "/code/", Blank: true,
				Tip: l("VS Code im Browser mit dem PDH-Quellcode – öffnet in einem neuen Tab")})
			for _, t := range f.AdminTools {
				page = append(page, ribbonItem{Key: "settings-tool-" + strings.Trim(t.Prefix, "/"), Label: t.Label, Icon: t.Icon, Href: t.Prefix + "/", Blank: true,
					Tip: l("Öffnet in einem neuen Tab – nur Administratoren")})
			}
		}
	}
	if len(page) > 0 {
		groups = append(groups, ribbonGroup{Label: l("Seite"), Items: page})
	}
	return groups
}

// paletteSettings: Einstellseiten für Strg+K – die Blätter des Einstellbaums, die die Person sehen
// darf und deren Beschriftung q enthält (ab 2 Zeichen), höchstens max.
func paletteSettings(c settingsCan, lang, q string, max int) []paletteItem {
	q = strings.ToLower(strings.TrimSpace(q))
	if len([]rune(q)) < 2 || max <= 0 {
		return nil
	}
	var out []paletteItem
	for _, g := range c.groups() {
		for _, lf := range g.Leaves {
			if len(out) >= max {
				return out
			}
			label := tr(lang, lf.Label)
			if lf.Href == "" || !lf.Show(c) || !strings.Contains(strings.ToLower(label), q) {
				continue
			}
			out = append(out, paletteItem{Kind: "page", Label: label, Href: lf.Href, Hint: tr(lang, "Einstellungen") + " · " + tr(lang, g.Label)})
		}
	}
	return out
}
