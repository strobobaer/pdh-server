package web

// Seiten aus Paket 5b ohne eigenen Baum (Planung, Wissen, Daten, Anlagen): im neuen Rahmen steht
// die Überschrift nur in der Kopfzeile, Reiter und Seitenknöpfe wandern ins Menüband. Fehlt ein
// Recht, steht die Taste grau mit Grund.

import "net/url"

// areaStd: was eine Seite ohne Baum an Standardtasten meldet. None = keine Standardgruppe (die
// Seite legt nichts an und speichert nichts, z. B. der Kalender); New = die Taste „Neu“ der Seite
// (Formular öffnen bzw. Ziel, ohne Recht grau mit dem echten Grund); Forms = die Seite hat
// Formulare mit eigenem Knopf „Speichern“ – „Speichern“ im Band sagt das statt „nichts zu speichern“.
type areaStd struct {
	None  bool
	New   *stdItem
	Forms bool
}

// attachAreaBand: Standardtasten der Vorlage und die Gruppen der Seite (nur neuer Rahmen).
func attachAreaBand(b *BaseData, key string, tpl pageTemplate, o areaStd, groups ...ribbonGroup) {
	if b == nil || !b.NewFrame {
		return
	}
	var std *stdEdit
	if !o.None {
		std = defaultStd(b, tpl)
	}
	if std != nil {
		if o.New != nil {
			std.Item[stdNew] = *o.New
		}
		if o.Forms {
			std.Item[stdSave] = stdItem{Why: tr(b.Lang, "Jedes Formular dieser Seite speichert mit seinem eigenen Knopf.")}
		}
	}
	attachAreaFrame(b, &areaFrame{Key: key, Acts: pageActs{Std: std, Band: groups}})
}

// areaNew: Taste „Neu“ – mit Recht öffnet sie das Formular der Seite (arg „show:<id>“ bzw.
// Verweis), ohne Recht steht sie grau mit dem Grund why.
func areaNew(b *BaseData, ok bool, label, arg, href, why string) *stdItem {
	if !ok {
		return &stdItem{Label: tr(b.Lang, label), Why: why}
	}
	return &stdItem{Label: tr(b.Lang, label), Tip: tr(b.Lang, label), Arg: arg, Href: href}
}

// esppdhNew: „Neues Gerät“ (esppdh.gohtml, #esp-new) – nur mit esppdh.edit und eingeschaltetem ESPPDH.
func esppdhNew(b *BaseData, canEdit, enabled bool) *stdItem {
	why := stdNoRight(b, permESPEdit)
	if canEdit && !enabled {
		why = tr(b.Lang, "ESPPDH ist ausgeschaltet.")
	}
	return areaNew(b, canEdit && enabled, "Neues Gerät", "show:esp-new", "", why)
}

// dataNetNew: „Neuer Client“ (datanet.gohtml, #dn-new-name) – datanet.edit.
func dataNetNew(b *BaseData, canEdit bool) *stdItem {
	return areaNew(b, canEdit, "Neuer Client", "show:dn-new-name", "", stdNoRight(b, permDataNetEdit))
}

// vpnNew: „Neues Gerät“ (widgets/vpn.gohtml „vpn-mine“, #vp-new-name) – wer die Seite sieht, darf
// eigene Geräte anlegen.
func vpnNew(b *BaseData) *stdItem {
	return areaNew(b, true, "Neues Gerät", "show:vp-new-name", "", "")
}

// m365New: je Reiter „Neue Vorlage“ (#m3-new) bzw. „Neue Signatur“; in den Einstellungen nichts.
func m365New(b *BaseData, canManage bool, tab string) *stdItem {
	why := stdNoRight(b, "m365.templates.manage")
	switch {
	case tab == "settings":
		return nil
	case tab == "signatures":
		return areaNew(b, canManage, "Neue Signatur", "", "/m365?tab=signatures&sig=new", why)
	}
	return areaNew(b, canManage, "Neue Vorlage", "show:m3-new", "", why)
}

// trainingsNew: im Katalog „Neue Schulung“ (#trn-topic-new), sonst „Neuer Nachweis“ (#trn-new);
// ohne Katalog führt „Neu“ in den Katalog. Recht trainings.manage.
func trainingsNew(b *BaseData, canManage bool, tab string, topics int) *stdItem {
	why := stdNoRight(b, trainingsPerm)
	switch {
	case tab == "topics":
		return areaNew(b, canManage, "Neue Schulung", "show:trn-topic-new", "", why)
	case topics == 0:
		return areaNew(b, canManage, "Neue Schulung", "", "/trainings?tab=topics", why)
	}
	return areaNew(b, canManage, "Neuer Nachweis", "show:trn-new", "", why)
}

// plannerNew: „Abwesenheit erfassen“ bzw. „Urlaub beantragen“ (#pl-abs-new) und „Neues
// Schichtmodell“ (#pl-model-new); in den übrigen Reitern wird nichts angelegt.
func plannerNew(b *BaseData, d *PlannerData) *stdItem {
	switch d.Tab {
	case "absences":
		label := "Urlaub beantragen"
		if d.CanApprove {
			label = "Abwesenheit erfassen"
		}
		return areaNew(b, d.CanRequest || d.CanApprove, label, "show:pl-abs-new", "", stdNoRight(b, "absences.request"))
	case "models":
		return areaNew(b, d.CanPlan, "Neues Schichtmodell", "show:pl-model-new", "", tr(b.Lang, "Dafür fehlt das Recht, Schichten zu planen."))
	}
	return nil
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
