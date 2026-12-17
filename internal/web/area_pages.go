package web

// Seiten aus Paket 5b ohne eigenen Baum (Planung, Wissen, Daten, Anlagen): im neuen Rahmen steht
// die Überschrift nur in der Kopfzeile, Reiter und Seitenknöpfe wandern ins Menüband. Fehlt ein
// Recht, steht die Taste grau mit Grund.

import "net/url"

// attachAreaBand: Standardtasten der Vorlage und die Gruppen der Seite (nur neuer Rahmen).
func attachAreaBand(b *BaseData, key string, tpl pageTemplate, groups ...ribbonGroup) {
	if b == nil || !b.NewFrame {
		return
	}
	attachAreaFrame(b, &areaFrame{Key: key, Acts: pageActs{Std: defaultStd(b, tpl), Band: groups}})
}

// plannerTabs: die Reiter des Planers (planner.gohtml) – im neuen Rahmen als Gruppe im Menüband.
func plannerBand(b *BaseData, d *PlannerData) []ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	tab := func(key, label, icon string, ok bool, why string) ribbonItem {
		it := ribbonItem{Key: "rtab-" + key, Label: l(label), Icon: icon, Primary: d.Tab == key}
		if ok {
			it.Href = "/planner?tab=" + url.QueryEscape(key)
		} else {
			it.Why = why
		}
		return it
	}
	plan := l("Dafür fehlt das Recht, Schichten zu planen.")
	tabs := []ribbonItem{
		tab("shifts", "Schichtplan", "ti-calendar-week", true, ""),
		tab("absences", "Urlaub & Abwesenheit", "ti-beach", true, ""),
		tab("maintenance", "Wartungsplanung", recordIcon("maintenance_task"), d.CanMaintView, l("Dafür fehlt das Recht, Wartungen zu sehen.")),
		tab("models", "Schichtmodelle & Vorlagen", "ti-template", d.CanPlan, plan),
		tab("settings", "Einstellungen", "ti-settings", d.CanPlan, plan),
	}
	groups := []ribbonGroup{{Label: l("Reiter"), Items: tabs}}
	if d.Tab == "shifts" { // PDF des Schichtplans (shift_pdf.go): öffnet das Fenster der Seite
		pdf := ribbonItem{Key: "planner-pdf", Label: l("PDF"), Icon: "ti-file-type-pdf", Action: "planner-pdf", Tip: l("Schichtplan als PDF")}
		groups = append(groups, ribbonGroup{Label: l("Schichtplan"), Items: []ribbonItem{pdf}})
	}
	return groups
}

// statisticsBand: „Kacheln verwalten“ (Rollen verwalten, wie die Seite).
func statisticsBand(b *BaseData, canManage bool) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	it := ribbonItem{Key: "stat-manage", Label: l("Kacheln verwalten"), Icon: "ti-settings", Href: "/core/settings/grafana"}
	if !canManage {
		it = areaGate(b.Lang, ribbonItem{Key: "stat-manage", Label: l("Kacheln verwalten"), Icon: "ti-settings"},
			workAct{Why: stdNoRight(b, permManageRoles)})
	}
	return ribbonGroup{Label: l("Statistik"), Items: []ribbonItem{it}}
}

// vpnBand: „Einrichtung“ führt zu den Server-Einstellungen (nur Administration).
func vpnBand(b *BaseData, canAdmin bool) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	it := ribbonItem{Key: "vpn-setup", Label: l("Einrichtung"), Icon: "ti-settings", Href: "/admin/server-config?tab=vpn"}
	if !canAdmin {
		it = areaGate(b.Lang, ribbonItem{Key: "vpn-setup", Label: l("Einrichtung"), Icon: "ti-settings"},
			workAct{Why: l("Das VPN richtet die Administration ein.")})
	}
	return ribbonGroup{Label: l("VPN"), Items: []ribbonItem{it}}
}
