package web

import (
	"fmt"
	"net/url"
	"strings"
)

// Menüband der fünf Vorgangsseiten im neuen Rahmen (Störungen, Tickets, Aufgaben,
// Wartung, Rüstzeiten; Entwurf docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md
// Abschnitt 4 und 7). pageActions ruft workPageActs, sobald BaseData.Work gesetzt ist
// (nur im neuen Rahmen, attachWorkTree in work_frame.go). Gruppen in dieser Reihenfolge:
// Neu | Bearbeiten | Vorgang | Ansichten | Liste (nur auf der Liste).
//
// Jede Taste ist immer da (Entwurf 7 „jede Taste vorhanden“): was die Person nicht
// darf oder was ohne gewählten Vorgang nicht geht, steht ausgegraut mit Grund im
// Tooltip (ribbonItem.Why). Die Rechte rechnet work_frame.go (b.Work.News, b.Work.Rec) –
// hier wird nur daraus das Band gebaut, ohne Datenbank.

// workNewDef: eine Taste der Gruppe „Neu“. b.Work.News[i] (von attachWorkTree) gehört
// zu workNewDefs[art][i]; fehlt der Eintrag, gilt Perm über b.navCan (leer = jeder
// Angemeldete, wie im Neu-anlegen-Assistenten).
type workNewDef struct{ Key, Label, Icon, Action, Arg, Href, Perm string }

var workNewDefs = map[string][]workNewDef{
	"fault":  {{"new-fault", "Störung melden", "ti-alert-triangle", "create", "fault", "", ""}},
	"ticket": {{"new-ticket", "Ticket anlegen", "ti-ticket", "create", "ticket", "", ""}},
	"task":   {{"new-task", "Aufgabe anlegen", "ti-list-check", "create", "task", "", "tasks.edit"}},
	"maintenance": {
		{"new-maint-task", "Einzelauftrag", "ti-plus", "create", "maintenance", "", "maintenance.edit"},
		{"new-maint-plan", "Neuer Plan", "ti-calendar-plus", "", "", "/maintenance/plans/new", "maintenance.edit"},
		{"new-maint-round", "Neuer Rundgang", "ti-route", "", "", "/maintenance/plans/new?round=1", "maintenance.edit"},
	},
	"setup": {{"new-setup", "Rüstzeit anlegen", "ti-plus", "", "", "/setup/new", "setup.edit"}},
}

// workSelID: Kennung des gewählten Vorgangs (Detailseite), sonst leer. Aus dem Baum,
// ohne Baum (eingebettet) aus dem Bezug „art:id“ der Rechte.
func workSelID(w *workFrame) string {
	if w == nil {
		return ""
	}
	if w.Tree != nil && w.Tree.Selected != "" {
		return w.Tree.Selected
	}
	if w.Rec != nil {
		if i := strings.LastIndexByte(w.Rec.Ref, ':'); i >= 0 {
			return w.Rec.Ref[i+1:]
		}
	}
	return ""
}

// workBookRef: Bezugsart der Materialbuchung (bookingRefKinds) – Wartung bucht auf den Auftrag.
func workBookRef(k workKind) string {
	if k.Key == "maintenance" {
		return k.Module // maintenance_task
	}
	return k.Key
}

func workPageActs(b *BaseData) pageActs {
	w := b.Work
	k := w.Kind
	if k.Key == "" {
		return pageActs{}
	}
	id := workSelID(w)
	rec := w.Rec
	if id == "" {
		rec = nil // ohne Kennung ist kein Vorgang gewählt
	}
	// Grund ohne gewählten Vorgang: mit Baum „links“, sonst (Dashboard, Board, Regeln) die Liste.
	noSel := tr(b.Lang, "Erst links einen Vorgang wählen.")
	if w.Tree == nil {
		noSel = tr(b.Lang, "Erst in der Liste einen Vorgang wählen.")
	}
	// gate: Taste nach workAct – erlaubt bleibt sie, sonst grau mit dem Grund.
	gate := func(it ribbonItem, a workAct) ribbonItem {
		if !a.OK {
			it.Why = a.Why
			if it.Why == "" {
				it.Why = tr(b.Lang, "Dafür fehlt das Recht.")
			}
		}
		return it
	}
	var a pageActs

	// ── Neu ──
	var news []ribbonItem
	for i, d := range workNewDefs[k.Key] {
		it := ribbonItem{Key: d.Key, Label: tr(b.Lang, d.Label), Icon: d.Icon, Action: d.Action, Arg: d.Arg, Href: d.Href}
		if i < len(w.News) {
			it = gate(it, w.News[i])
		} else if d.Perm != "" && (b.navCan == nil || !b.navCan(d.Perm)) {
			it.Why = fmt.Sprintf(tr(b.Lang, "Dafür fehlt das Recht ‚%s‘."), d.Perm)
		}
		news = append(news, it)
	}
	if len(news) > 0 {
		news[0].Primary = true
		a.Band = append(a.Band, ribbonGroup{Label: tr(b.Lang, "Neu"), Items: news})
	}

	// ── Bearbeiten ──
	edit := workEditItems(b, k, id, rec, gate)
	if rec == nil {
		for i := range edit {
			edit[i].Why = noSel
		}
	}
	a.Band = append(a.Band, ribbonGroup{Label: tr(b.Lang, "Bearbeiten"), Items: edit})
	if rec != nil && len(edit) > 0 && edit[0].Primary { // Fertigstellen bzw. Beenden auch im Band Start
		a.Start = []ribbonItem{edit[0]}
	}

	// ── Vorgang: die Reiter der Detailseite ──
	tabs := w.Tabs
	if len(tabs) == 0 {
		tabs = workDetailTabs[k.Key]
	}
	var tabItems []ribbonItem
	for _, t := range tabs {
		it := ribbonItem{Key: "rtab-" + t.Key, Label: tr(b.Lang, t.Label), Icon: t.Icon, Action: "rec-tab", Arg: t.Key}
		switch {
		case rec == nil:
			it.Why = noSel
		case k.Key == setupRef && t.Key == "edit": // Reiter „Bearbeiten“ der Rüstzeit nur mit setup.edit (.CanEdit)
			it = gate(it, rec.Edit)
		}
		tabItems = append(tabItems, it)
	}
	if len(tabItems) > 0 {
		a.Band = append(a.Band, ribbonGroup{Label: tr(b.Lang, "Vorgang"), Items: tabItems})
	}

	// ── Ansichten: Liste, Dashboard, Board, Zusatzreiter, Regeln & Einstellungen ──
	onTab := func(tab string) bool { return id == "" && w.ExtraActive == "" && w.Tab == tab }
	views := []ribbonItem{
		{Key: "view-items", Label: tr(b.Lang, "Liste"), Icon: "ti-list-details", Href: k.Base + "?tab=items", On: id != "" || onTab("items")},
		{Key: "view-dashboard", Label: tr(b.Lang, "Dashboard"), Icon: "ti-layout-dashboard", Href: k.Base + "?tab=dashboard", On: onTab("dashboard")},
		{Key: "view-board", Label: tr(b.Lang, "Board"), Icon: "ti-layout-kanban", Href: k.Base + "?tab=board", On: onTab("board")},
	}
	for _, e := range w.Extra {
		views = append(views, ribbonItem{Key: "view-" + e.Key, Label: tr(b.Lang, e.Label), Icon: e.Icon, Href: e.Href, On: id == "" && w.ExtraActive == e.Key})
	}
	views = append(views, ribbonItem{Key: "view-rules", Label: tr(b.Lang, "Regeln & Einstellungen"), Icon: "ti-book-2", Href: k.Base + "?tab=rules", On: onTab("rules")})
	a.Band = append(a.Band, ribbonGroup{Label: tr(b.Lang, "Ansichten"), Items: views})

	// ── Liste (nur auf der Liste): Exportieren, Drucken, Spalten ──
	if id == "" && w.Tab == "items" && w.ExtraActive == "" {
		g := listBandGroup(b, listURL(k.Base, b.reqQuery, map[string]string{"tab": "items", "export": "csv"}))
		if w.Chip == "archive" {
			for i := range g.Items {
				if g.Items[i].Href != "" { // Exportieren
					g.Items[i].Href, g.Items[i].Tip = "", ""
					g.Items[i].Why = tr(b.Lang, "Im Archiv gibt es noch keinen Export.")
				}
			}
		}
		a.Band = append(a.Band, g)
	}

	// ── Ansicht › Baum: Vollständig | Nur Anlagen (je Benutzer, nur mit Baum) ──
	if w.Tree != nil {
		mode := w.Tree.Mode
		if mode != workTreeModePlant {
			mode = workTreeModeFull
		}
		full := ribbonItem{Key: "tree-full", Label: tr(b.Lang, "Vollständig"), Icon: "ti-binary-tree", Action: "tree-mode", Arg: workTreeModeFull, On: mode == workTreeModeFull}
		plant := ribbonItem{Key: "tree-plant", Label: tr(b.Lang, "Nur Anlagen"), Icon: "ti-building-factory-2", Action: "tree-mode", Arg: workTreeModePlant, On: mode == workTreeModePlant}
		if b.IsSystemUser { // Terminal: immer die Vorgabe, nicht speicherbar
			why := tr(b.Lang, "Am Terminal gilt die Vorgabe.")
			full.Why, plant.Why = why, why
		}
		a.View = []ribbonItem{{Key: "m-tree", Label: tr(b.Lang, "Baum"), Icon: "ti-binary-tree", Tip: tr(b.Lang, "Baum: Vollständig oder nur Anlagen"), Menu: []ribbonItem{full, plant}}}
	}
	return a
}

// workEditItems: Tasten der Gruppe „Bearbeiten“ je Art – mit gewähltem Vorgang nach
// den Rechten in rec, ohne Vorgang (rec == nil) dieselben Tasten (der Aufrufer graut sie).
//
//	Störung, Ticket, Aufgabe: Fertigstellen, Bearbeiten, Zuweisen, Status, Zeit starten, Material buchen, Drucken
//	Wartung:  Durchführen, Bearbeiten, Zuweisen, Material buchen, Drucken (Protokoll), Löschen
//	Rüstzeit: Beenden, Bearbeiten, Drucken, Löschen
func workEditItems(b *BaseData, k workKind, id string, rec *workRecActs, gate func(ribbonItem, workAct) ribbonItem) []ribbonItem {
	if rec == nil {
		rec = &workRecActs{}
		gate = func(it ribbonItem, _ workAct) ribbonItem { return it }
		id = ""
	}
	var out []ribbonItem
	// Fertigstellen (Assistent) bzw. Beenden (Rüstzeit, POST)
	label, icon := rec.DoneLabel, rec.DoneIcon
	if label == "" {
		label = k.DoLabel
	}
	if icon == "" {
		icon = k.DoIcon
	}
	if k.DoPath != "" {
		it := ribbonItem{Key: "rec-finish", Label: tr(b.Lang, label), Icon: icon, Primary: true}
		if id != "" {
			it.Post = k.DoURL(id)
		}
		out = append(out, gate(it, rec.Finish))
	} else if !k.NoCompletion {
		it := ribbonItem{Key: "rec-complete", Label: tr(b.Lang, label), Icon: icon, Action: "complete", Primary: true}
		if ck, ok := completionKinds[k.Key]; ok && id != "" {
			it.Arg = ck.Type + ":" + id
		}
		out = append(out, gate(it, rec.Complete))
	}
	out = append(out, gate(ribbonItem{Key: "rec-edit", Label: tr(b.Lang, "Bearbeiten"), Icon: "ti-edit", Action: "rec-edit"}, rec.Edit))
	if k.Key != setupRef {
		out = append(out, gate(ribbonItem{Key: "rec-assign", Label: tr(b.Lang, "Zuweisen"), Icon: "ti-user-plus", Action: "rec-focus", Arg: "assign"}, rec.Assign))
	}
	switch k.Key {
	case "ticket":
		out = append(out, gate(ribbonItem{Key: "rec-status", Label: tr(b.Lang, "Status"), Icon: "ti-status-change", Action: "rec-focus", Arg: "status"}, rec.Status))
	case "fault", "task": // Status-Auswahl gibt es nur am Ticket
		st := ribbonItem{Key: "rec-status", Label: tr(b.Lang, "Status"), Icon: "ti-status-change", Action: "rec-focus", Arg: "status"}
		st.Why = rec.Status.Why
		if rec.Status.OK || st.Why == "" {
			st.Why = tr(b.Lang, "Den Status ändert hier der Fertigstellen-Assistent oder das Board.")
		}
		out = append(out, st)
	}
	switch k.Key {
	case "fault", "ticket", "task": // Zeit am Vorgang (Wartung: im Assistenten, Rüstzeit: keine)
		it := ribbonItem{Key: "rec-time", Label: tr(b.Lang, "Zeit starten"), Icon: "ti-player-play", Action: "rec-time"}
		if id != "" {
			it.Arg = k.Key + ":" + id
		}
		it = gate(it, rec.Time)
		if it.Why == "" && b.TimeRunning != nil {
			it.Why = tr(b.Lang, "Es läuft schon eine Zeit – erst stoppen.")
		}
		out = append(out, it)
	}
	if k.Key != setupRef { // Rüstzeiten haben keinen Buchungsbezug
		it := ribbonItem{Key: "rec-material", Label: tr(b.Lang, "Material buchen"), Icon: "ti-package"}
		if id != "" {
			it.Href = "/inventory/book?ref=" + url.QueryEscape(workBookRef(k)+":"+id)
		} else {
			it.Href = "/inventory/book"
		}
		out = append(out, gate(it, rec.Material))
	}
	// Drucken: darf jeder, der die Seite sieht – grau nur mit Grund. Wartung: das Protokoll (Arg = Adresse).
	pr := ribbonItem{Key: "rec-print", Label: tr(b.Lang, "Drucken"), Icon: "ti-printer", Action: "list-print"}
	if p := rec.Print.Arg; p != "" && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
		pr.Action, pr.Href, pr.Blank, pr.Icon, pr.Tip = "", p, true, "ti-file-type-pdf", tr(b.Lang, "Protokoll")
	}
	if !rec.Print.OK && rec.Print.Why != "" {
		pr.Why = rec.Print.Why
	}
	out = append(out, pr)
	switch k.Key { // endgültig löschen gibt es im Web nur für Wartung und Rüstzeit (Bereichsadministrator)
	case "maintenance", setupRef:
		it := ribbonItem{Key: "rec-delete", Label: tr(b.Lang, "Löschen"), Icon: "ti-trash", Action: "rec-post"}
		if id != "" {
			if k.Key == setupRef {
				it.Arg = "/setup/" + id + "/delete-web"
			} else {
				it.Arg = "/maintenance/tasks/" + id + "/delete-web"
			}
		}
		out = append(out, gate(it, rec.Delete))
	}
	return out
}
