package web

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Seiteneigene Aktionen des neuen Rahmens (Entwurf 10.1, 11.10): jede umgestellte Seite
// meldet ihre Aktionen hier einmal. Band = Gruppen im Band der Seite; Start = die
// Hauptaktionen, die zusätzlich im Band Start stehen, solange die Seite offen ist; View =
// Einträge der Seite in der Gruppe Ansicht des Bands Ansicht (z. B. „Baum“, 0.82.98).
type pageActs struct {
	Band  []ribbonGroup
	Start []ribbonItem
	View  []ribbonItem
	Std   *stdEdit // Standardtasten der Seite (ribbon_std.go); nil = die Seite ist noch nicht umgestellt
}

func pageActions(b *BaseData) pageActs {
	pa := pageActionsByPage(b)
	if b.Settings != nil { // Einstellseiten (settings_ribbon.go): Abschnitt und Seite vor den Gruppen der Seite
		pa.Band = append(settingsBandGroups(b), pa.Band...)
	}
	if g, ok := masterDataGroup(b); ok {
		pa.Band = append(pa.Band, g)
	}
	if g, ok := recStateGroup(b); ok { // Taste „Status“ der Stammdaten (record_status_ribbon.go)
		pa.Band = append(pa.Band, g)
	}
	return pa
}

// Seiten mit Auswahlfeldern für Hersteller/Lieferanten bzw. Kostenstellen (directory_picker, cost_center_picker).
var (
	masterPartnerPages = map[string]bool{"infrastructure": true, "inventory": true, "inventory-scan": true, "it": true, "gauges": true, "tooling": true,
		"directory": true, "procurement": true, "purchase": true, "purchases": true}
	masterCostPages = map[string]bool{"infrastructure": true, "tickets": true, "faults": true, "maintenance": true, "kvp": true,
		"users": true, "projects": true, "costcenters": true}
)

// masterDataGroup: Gruppe „Stammdaten“ im Band der Seite (0.90.0, Anwender 24.11.2026: „Alle Auswahlfelder sollen
// über einen Menübandeintrag erweitert/gefüllt werden können.“). Die Tasten öffnen das Fenster aus
// pdh-masterdata.js. Wie überall im Menüband (Baum und Detail, 01.12.2026) stehen sie für alle da und
// sind ohne Recht grau mit Grund; der Server prüft das Recht ohnehin (perm_gate.go).
func masterDataGroup(b *BaseData) (ribbonGroup, bool) {
	if !b.NewFrame || b.IsSystemUser || (!masterPartnerPages[b.Page] && !masterCostPages[b.Page]) {
		return ribbonGroup{}, false
	}
	// Lager: nur Ersatzteil-Liste und -Seite haben Lieferanten-/Herstellerfelder, nicht Lagerorte oder Bewegungen
	if b.Stock != nil && b.Stock.Page != "parts" && b.Stock.Page != "part" {
		return ribbonGroup{}, false
	}
	l := func(s string) string { return tr(b.Lang, s) }
	why := func(ok bool, need string) string {
		if ok {
			return ""
		}
		return fmt.Sprintf(l("Dafür fehlt das Recht ‚%s‘."), l(need))
	}
	var items []ribbonItem
	if masterPartnerPages[b.Page] {
		items = append(items, ribbonItem{Key: "md-add-partner", Label: l("Hersteller/Lieferant hinzufügen"), Icon: "ti-building-factory-2",
			Action: "md-add", Arg: "partner", Tip: l("Neuen Hersteller oder Lieferanten anlegen – gibt es ihn schon, wird der vorhandene genommen"),
			Why: why(needs("directory.edit")(b), "Hersteller & Lieferanten bearbeiten")})
	}
	if masterCostPages[b.Page] {
		items = append(items, ribbonItem{Key: "md-add-cost", Label: l("Kostenstelle hinzufügen"), Icon: "ti-building-bank",
			Action: "md-add", Arg: "kostenstelle", Tip: l("Neue Kostenstelle anlegen – gibt es sie schon, wird die vorhandene genommen"),
			Why: why(needs(permCostCenters, "system.manage_roles")(b), "Kostenstellen, Unterstellen & Tätigkeiten verwalten")})
	}
	// Grund der grauen Taste nach dem, was die Seite zeigt: Kostenstellen-Seiten nennen das Recht
	// der Kostenstellen, Seiten mit Herstellern/Lieferanten den Bereichsadministrator.
	mergeNeed, mergeOK, href := "Hersteller & Lieferanten: Bereichsadministrator", needs(permDirectoryAdmin, permCostCenters, "system.manage_roles")(b), "/admin/stammdaten"
	if !masterPartnerPages[b.Page] {
		mergeNeed, mergeOK, href = "Kostenstellen, Unterstellen & Tätigkeiten verwalten", needs(permCostCenters, "system.manage_roles")(b), "/admin/stammdaten?art=kostenstelle"
	}
	items = append(items, ribbonItem{Key: "md-merge", Label: l("Stammdaten zusammenführen"), Icon: "ti-arrow-merge", Href: href,
		Tip: l("Doppelte Einträge zu einem zusammenführen – alle Verweise gehen mit"), Why: why(mergeOK, mergeNeed)})
	return ribbonGroup{Label: l("Stammdaten"), Items: items}, true
}

// pageActionsByPage: die Aktionen der Seite selbst (ohne Einstellbaum).
func pageActionsByPage(b *BaseData) pageActs {
	if b.AreaFrame != nil { // übrige Bereiche aus Paket 5b (nur neuer Rahmen, area_frame.go)
		return b.AreaFrame.Acts
	}
	if b.Work != nil { // Vorgangsseiten mit Baum (nur neuer Rahmen, work_ribbon.go)
		return workPageActs(b)
	}
	if b.Stock != nil { // Lagerseiten mit Baum (nur neuer Rahmen, stock_ribbon.go)
		return stockPageActs(b)
	}
	if b.Gauge != nil { // Messmittel mit Baum (nur neuer Rahmen, gauges_tree.go)
		return gaugePageActs(b)
	}
	if b.Lab != nil { // Labor mit Baum (nur neuer Rahmen, lab_tree.go)
		return labPageActs(b)
	}
	if b.KVP != nil { // KVP mit Baum (nur neuer Rahmen, kvp_tree.go)
		return kvpPageActs(b)
	}
	if b.Downtime != nil { // Stillstände mit Baum (nur neuer Rahmen, downtime_tree.go)
		return downtimePageActs(b)
	}
	if b.PrjFrame != nil { // Projekte mit Baum (nur neuer Rahmen, projects_tree.go)
		return projectPageActs(b)
	}
	if b.InfraFrame != nil && b.InfraFrame.Page != "overview" { // Infrastruktur mit Baum (nur neuer Rahmen, infra_tree.go)
		return infraFramePageActs(b)
	}
	if b.Plant != nil { // Messstellen und Schnellübersicht mit Anlagenbaum (nur neuer Rahmen, plant_tree.go)
		return plantPageActs(b)
	}
	if b.People != nil && b.People.Kind == "roles" { // Rollenseite mit Baum (roles_tree.go)
		return rolesPageActs(b)
	}
	if b.People != nil && b.People.Kind == "people" { // Personenseiten mit Baum (nur neuer Rahmen, people_ribbon.go)
		return peoplePageActs(b)
	}
	l := func(s string) string { return tr(b.Lang, s) }
	it := func(action, label, icon, when string) ribbonItem {
		return ribbonItem{Key: action, Label: l(label), Icon: icon, Action: action, When: when}
	}
	can := func(p string) bool { return b.navCan != nil && b.navCan(p) }
	switch b.Page {
	case "tailnet": // „tailscale serve“ über den Update-Agenten (tailnet_setup.go)
		if b.TailnetSetup == nil {
			return pageActs{}
		}
		setup := ribbonItem{Key: "tailnet-setup", Label: l("Tailnet-Zugang einrichten"), Icon: "ti-world-share", Post: tailnetSetupPath,
			Confirm: l(tailnetSetupAsk), Why: *b.TailnetSetup, Tip: l("https über Tailscale auf dieses PDH einrichten")}
		return pageActs{Band: []ribbonGroup{{Label: l("Tailnet"), Items: []ribbonItem{setup}}}}
	case "warp": // Zugang für Cloudflare-Geräte (warp_page.go)
		if !can(permWarp) || !can(permCloudflare) {
			return pageActs{}
		}
		check := ribbonItem{Key: "warp-check", Label: l("Jetzt prüfen"), Icon: "ti-refresh", Post: warpPath + "/pruefen", Tip: l("Schutz und Konto-Einstellungen bei Cloudflare nachsehen")}
		terms := ribbonItem{Key: "warp-term-check", Label: l("Terminals prüfen"), Icon: "ti-device-tablet", Post: warpPath + "/terminalpruefen", Tip: l("Zugriffsregel und Dienst-Token der Terminals bei Cloudflare nachsehen")}
		return pageActs{Band: []ribbonGroup{{Label: l("Cloudflare-Geräte"), Items: []ribbonItem{check, terms}}}}
	case "planner": // Planer (planner.go): nur der Reiter Schichtplan hat die PDF-Taste (shift_pdf.go)
		if tab := b.reqQuery.Get("tab"); tab != "" && tab != "shifts" {
			return pageActs{}
		}
		pdf := it("planner-pdf", "PDF", "ti-file-type-pdf", "")
		pdf.Tip = l("Schichtplan als PDF")
		return pageActs{Band: []ribbonGroup{{Label: l("Schichtplan"), Items: []ribbonItem{pdf}}}}
	case "infrastructure": // Vorlage Baum: erstes Band der Seite, nur Standardtasten (infra_ribbon.go)
		return infraPageActs(b)
	case "dashboard": // Vorlage Cockpit (Entwurf 12.1): bearbeiten, speichern, als Standard
		reset := ribbonItem{Key: "dash-reset", Label: l("Auf Vorgabe zurücksetzen"), Icon: "ti-restore", Action: "dash-reset", When: "idle"}
		a := pageActs{
			Band: []ribbonGroup{{Label: l("Startseite"), Items: []ribbonItem{
				it("dashboard-edit", "Bearbeiten", "ti-edit", "idle"),
				it("addw", "Widget hinzufügen", "ti-plus", "editing"),
				reset,
			}}},
			Start: []ribbonItem{it("dashboard-edit", "Bearbeiten", "ti-edit", "idle")},
			Std:   defaultStd(b, tplCockpit), // Speichern/Abbrechen nur in der Standardgruppe, nie in Start (F3)
		}
		var firm []ribbonItem
		if b.CoreSection("vorgaben") { // schreibt über /core/settings/defaults (Recht überall, coreMay)
			firm = append(firm, it("dash-standard", "Als Standard für alle setzen", "ti-users", "idle"))
		}
		if can(permUIDefaults) { // Startseite je Rolle (dashboard_roles.go)
			firm = append(firm, ribbonItem{Key: "dash-role", Label: l("Als Vorgabe für eine Rolle …"), Icon: "ti-users-group",
				Href: "/admin/gestaltung#startseite-rollen", When: "idle", Tip: l("Die jetzige Startseite als Vorgabe einer Rolle übernehmen")})
		}
		if len(firm) > 0 {
			a.Band = append(a.Band, ribbonGroup{Label: l("Firma"), Items: firm})
		}
		return a
	case "uebersicht": // Übersicht eines Bereichs (area_overview.go)
		return overviewPageActs(b)
	case "core-settings": // Cockpit der Core-Einstellungen (cockpit.go): Raster wie die Startseite
		if b.Settings == nil || !b.Settings.Cockpit {
			return pageActs{}
		}
		items := []ribbonItem{
			it("grid-edit", "Bearbeiten", "ti-edit", "idle"),
			it("addw", "Widget hinzufügen", "ti-plus", "editing"),
			{Key: "dash-reset", Label: l("Auf Vorgabe zurücksetzen"), Icon: "ti-restore", Action: "dash-reset", When: "idle"},
		}
		if b.Settings.CockpitFirm { // schreibt über /core/settings/cockpit/default (Oberflächen-Vorgaben überall)
			items = append(items, ribbonItem{Key: "cockpit-standard", Label: l("Als Standard für alle setzen"), Icon: "ti-users", Action: "cockpit-standard", When: "idle",
				Tip: l("Die jetzige Zusammenstellung des Cockpits wird die Vorgabe der Firma")})
		}
		return pageActs{Band: []ribbonGroup{{Label: l("Cockpit"), Items: items}}, Std: defaultStd(b, tplCockpit)}
	case "ui-layout": // Seitenaufbau (ui_layout.go): Vorlage öffnen, ihre Seiten, Ansichten
		base := "/admin/gestaltung/seitenaufbau"
		sel := "" // gewählte Vorlage bleibt erhalten (nur bekannte Schlüssel)
		if v := b.reqQuery.Get("v"); v != "" {
			if _, ok := pageTemplateDef(pageTemplate(v)); ok {
				sel = v
			}
		}
		withSel := base
		if sel != "" {
			withSel += "?v=" + sel
		}
		listOnly := base + "?ansicht=liste"
		if sel != "" {
			listOnly += "&v=" + sel
		}
		return pageActs{Band: []ribbonGroup{
			{Label: l("Seitenaufbau"), Items: []ribbonItem{
				{Key: "ul-open", Label: l("Öffnen"), Icon: "ti-folder-open", Href: withSel + "#vorlage", Tip: l("Gewählte Vorlage anzeigen")},
				{Key: "ul-pages", Label: l("Seiten anzeigen"), Icon: "ti-files", Href: withSel + "#seiten", Tip: l("Seiten mit der gewählten Vorlage")},
			}},
			{Label: l("Ansichten"), Items: []ribbonItem{
				{Key: "ul-split", Label: l("Detail daneben"), Icon: "ti-layout-sidebar-right", Href: withSel},
				{Key: "ul-list", Label: l("Nur Liste"), Icon: "ti-list", Href: listOnly},
			}},
		}}
	case "inventory-book", "inventory-transfer": // Material buchen, Umbuchen (material_book.go, stock_transfer.go): Vorlage Aktion
		group := l("Buchen")
		submit := ribbonItem{Key: "book-submit", Label: l("Buchen"), Icon: "ti-check", Action: "book-submit", Primary: true}
		if b.Page == "inventory-transfer" {
			group, submit.Label = l("Aktion"), l("Umbuchen")
		}
		a := pageActs{
			Band: []ribbonGroup{
				{Label: group, Items: []ribbonItem{submit,
					{Key: "book-cancel", Label: l("Abbrechen"), Icon: "ti-x", Action: "book-cancel", Tip: l("Eingaben verwerfen (mit Nachfrage)")}}},
				{Label: l("Position"), Items: []ribbonItem{
					{Key: "book-add", Label: l("Hinzufügen"), Icon: "ti-plus", Action: "book-add", Tip: l("Teil suchen und hinzufügen")},
					{Key: "book-scan", Label: l("Scannen"), Icon: "ti-scan", Action: "book-scan", Tip: l("Code mit dem Scanner lesen")},
					{Key: "book-remove", Label: l("Entfernen"), Icon: "ti-trash", Action: "book-remove", Tip: l("Markierte oder letzte Position entfernen")}}},
			},
			Start: []ribbonItem{submit},
		}
		if can("inventory.view") {
			a.Band = append(a.Band, ribbonGroup{Label: l("Verlauf"), Items: []ribbonItem{
				{Key: "book-moves", Label: l("Lagerbewegungen"), Icon: "ti-history", Href: "/inventory/movements"}}})
		}
		return a
	case "documents": // Formulare und Dokumente (documents.go): Neu und Einstellungen; ohne Recht grau mit Grund
		neu := ribbonItem{Key: "doc-new", Label: l("Neues Formular"), Icon: "ti-plus", Href: "/documents#neu", Primary: true}
		set := ribbonItem{Key: "doc-settings", Label: l("Einstellungen"), Icon: "ti-settings", Href: "/documents/settings"}
		if !can(permFormsCreate) {
			neu.Href, neu.Why = "", l("Dir fehlt das Recht „Formulare anlegen“.")
		}
		if !can(permFormsAdmin) {
			set.Href, set.Why = "", l("Dir fehlt das Recht „Formulare verwalten“.")
		}
		band := []ribbonGroup{{Label: l("Formulare"), Items: []ribbonItem{neu, set}}}
		if len(b.DocBand) > 0 {
			band = append(band, ribbonGroup{Label: l("Dokument"), Items: b.DocBand})
		}
		return pageActs{Band: band, Start: []ribbonItem{neu}}
	case "mailin": // E-Mail-Eingang (mailin_web.go)
		if !b.MailinAdmin {
			return pageActs{}
		}
		set := ribbonItem{Key: "mailin-settings", Label: l("Postfach einrichten"), Icon: "ti-settings", Href: "/mailin/settings", Primary: true}
		return pageActs{Band: []ribbonGroup{{Label: l("E-Mail-Eingang"), Items: []ribbonItem{set}}}, Start: []ribbonItem{set}}
	case "mailin-settings":
		back := ribbonItem{Key: "mailin-back", Label: l("Prüfliste"), Icon: "ti-mail-opened", Href: "/mailin", Primary: true}
		add := ribbonItem{Key: "mailin-new", Label: l("Neues Postfach"), Icon: "ti-plus", Href: "/mailin/settings?neu=1"}
		return pageActs{Band: []ribbonGroup{{Label: l("E-Mail-Eingang"), Items: []ribbonItem{back, add}}}, Start: []ribbonItem{back}}
	case "legal": // Rechtskataster im klassischen Rahmen (legal.go); neuer Rahmen: attachLegalFrame
		if !b.LegalEditAll {
			return pageActs{}
		}
		add := ribbonItem{Key: "legal-new", Label: l("Neue Vorschrift"), Icon: "ti-plus", Href: "/rechtsquellen?neu=1", Primary: true}
		return pageActs{Band: []ribbonGroup{{Label: l("Rechtskataster"), Items: []ribbonItem{add}}}, Start: []ribbonItem{add}}
	case "inventory-stock-at": // Inventar zum Stichtag (stock_audit.go)
		return pageActs{Band: []ribbonGroup{listBandGroup(b, listURL("/inventory/stock-at", b.reqQuery, map[string]string{"export": "csv"}))}}
	case "inventory-ledger-audit": // Lagerbuch prüfen (stock_audit.go)
		check := ribbonItem{Key: "la-check", Label: tr(b.Lang, "Jetzt prüfen"), Icon: "ti-shield-check", Href: "/inventory/ledger-audit?pruefen=1", Primary: true}
		return pageActs{Band: []ribbonGroup{{Label: tr(b.Lang, "Aktion"), Items: []ribbonItem{check}}}, Start: []ribbonItem{check}}
	case "inventory-stocktake": // Inventur (stock_stocktake.go): Vorlage Aktion
		return stocktakeActs(b)
	case "inventory-movements": // Lagerbewegungen (stock_movements_list.go): Baustein Liste
		base := "/inventory/movements"
		return pageActs{Band: []ribbonGroup{
			listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv", "sel": ""})),
			listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"),
		}}
	case "gauges": // Messmittel (gauges.go): Liste mit Reitern; auf der Detailseite folgen die Tasten dem Reiter
		base := "/gauges"
		var a pageActs
		if can("gauges.edit") {
			a.Band = append(a.Band, ribbonGroup{Label: l("Messmittel"), Items: []ribbonItem{
				{Key: "gauge-new", Label: l("Neues Messmittel"), Icon: "ti-plus", Href: "/gauges/new", Primary: true}}})
		}
		if !strings.HasPrefix(b.reqPath, "/gauges/") {
			a.Band = append(a.Band,
				listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv", "sel": ""})),
				listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"))
		}
		return a
	case "lab": // Prüfaufträge (lab.go): Liste mit Reitern; auf der Detailseite stehen die Aktionen im Auftrag selbst
		base := "/lab"
		var a pageActs
		if can("lab.test") {
			a.Band = append(a.Band, ribbonGroup{Label: l("Labor"), Items: []ribbonItem{
				{Key: "lab-new", Label: l("Neuer Prüfauftrag"), Icon: "ti-plus", Href: "/lab/new", Primary: true}}})
		}
		if !strings.HasPrefix(b.reqPath, "/lab/") {
			a.Band = append(a.Band,
				listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv", "sel": ""})),
				listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"))
		}
		return a
	case "lab-plans": // Prüfpläne (lab_plans.go)
		var a pageActs
		if can("lab.edit") {
			a.Band = append(a.Band, ribbonGroup{Label: l("Labor"), Items: []ribbonItem{
				{Key: "lab-plan-new", Label: l("Neuer Prüfplan"), Icon: "ti-plus", Href: "/lab/plans/new", Primary: true}}})
		}
		return a
	case "time": // Zeitbuchungen (time_list.go): Zeit, dann Baustein Liste
		base := "/time"
		var a pageActs
		if g, ok := timeGroup(b); ok {
			a.Band = append(a.Band, g)
		}
		if b.reqQuery.Get("tab") == "vergessen" { // vergessene Arbeit: Export der vergessenen Arbeit, keine Gruppen
			a.Band = append(a.Band, listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv"})))
			return a
		}
		list := listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv"}))
		if b.reqQuery.Get("tab") == "" { // die anderen Reiter enthalten nichts, was in Summen zählt
			list.Items = append(list.Items, ribbonItem{Key: "list-month", Label: l("Monatsauswertung (CSV)"), Icon: "ti-file-spreadsheet",
				Href: listURL(base, b.reqQuery, map[string]string{"export": "monat"}),
				Tip:  l("Stunden je Mitarbeiter und Kostenstelle, je Monat zusammengefasst")})
		}
		a.Band = append(a.Band, list, listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"))
		return a
	case "service": // Vorlage Dienst (Entwurf 12.1): neu laden, in neuem Fenster öffnen
		return pageActs{Band: []ribbonGroup{{Label: l("Dienst"), Items: []ribbonItem{
			it("service-reload", "Neu laden", "ti-refresh", ""),
			{Key: "service-open", Label: l("In neuem Fenster öffnen"), Icon: "ti-external-link", Action: "service-open"},
		}}}}
	case "chat": // Chat (chat.go): Nachrichten des geöffneten Chats archivieren, Archiv ansehen/leeren (chat_archive.go, pdh-chat-archive.js)
		arch := func(key, label, icon, arg, tip string) ribbonItem {
			return ribbonItem{Key: key, Label: l(label), Icon: icon, Action: "chat-arch", Arg: arg, Tip: l(tip)}
		}
		return pageActs{Band: []ribbonGroup{{Label: l("Nachrichten"), Items: []ribbonItem{
			arch("chat-archive", "Nachrichten archivieren", "ti-archive", "archive", "Alle Nachrichten des geöffneten Chats in dein Archiv verschieben – für die anderen ändert sich nichts"),
			arch("chat-archive-view", "Archiv ansehen", "ti-archive-off", "view", "Archivierte Nachrichten ansehen, wiederherstellen oder endgültig löschen"),
			arch("chat-archive-empty", "Archiv leeren", "ti-trash", "empty", "Alle archivierten Nachrichten des geöffneten Chats endgültig löschen"),
		}}}}
	case "leitstand": // Vorlage Cockpit: das Raster wird im Mittelfeld bearbeitet (leitstand_raster.go)
		return leitstandPageActs(b)
	}
	return pageActs{}
}

// leitstandLoginCorner: ohne Anmeldung zeigt der Leitstand im neuen Rahmen links unten nur
// „Anmelden“ (Entwurf 11.4) – nicht im Vollbild am Wandbildschirm und nicht eingebettet.
func leitstandLoginCorner(loggedIn, newFrame, full, embedded bool) bool {
	return !loggedIn && newFrame && !full && !embedded
}

// timeGroup: Gruppe „Zeit“ im Band Start (Entwurf 11.9) – nicht am Terminal des
// Systembenutzers. Läuft eine Zeit, zeigt die Taste „Zeit stoppen“ (zeiterfassung.go).
func timeGroup(b *BaseData) (ribbonGroup, bool) {
	if b.IsSystemUser {
		return ribbonGroup{}, false
	}
	l := func(s string) string { return tr(b.Lang, s) }
	first := ribbonItem{Key: "time-start", Label: l("Zeit starten"), Icon: "ti-player-play", Action: "time-start"}
	if r := b.TimeRunning; r != nil {
		first = ribbonItem{Key: "time-stop", Label: l("Zeit stoppen"), Icon: "ti-player-stop", Action: "time-stop", Arg: r.ID,
			Since: r.Since.UTC().Format(time.RFC3339), Primary: true}
	}
	manual := ribbonItem{Key: "time-manual", Label: l("Manuell erfassen"), Icon: "ti-history", Action: "time-manual"}
	return ribbonGroup{Label: l("Zeit"), Items: []ribbonItem{first, manual}}, true
}

// timeRunning: laufende Zeitbuchung des Benutzers (Taste „Zeit stoppen“ mit Dauer).
type timeRunning struct {
	ID    string
	Since time.Time
}

// timeRunningFor: laufende Zeit des Benutzers, nil ohne (auch an einem anderen Gerät gestartet).
func (h *Handler) timeRunningFor(ctx context.Context, uid string) *timeRunning {
	if h.time == nil || uid == "" {
		return nil
	}
	e, err := h.time.GetRunning(ctx, uid)
	if err != nil || e == nil {
		return nil
	}
	return &timeRunning{ID: e.ID, Since: e.StartedAt}
}
