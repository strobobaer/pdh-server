package web

import (
	"strconv"
	"strings"
)

// Menüband des neuen Rahmens (0.90.0, Entwurf 11.3): Start | Bänder des Bereichs |
// Ansicht | Einstellungen | Hilfe. Start steht in jedem Bereich und wächst mit der
// offenen Seite (pageActions); die Unterseiten des Bereichs sind Bänder (Links), das
// Band der offenen Seite trägt deren Funktionen. Aktionen sind Namen, die pdh-frame.js
// kennt – kein JavaScript-Text aus Go.

type ribbonItem struct {
	Key, Label, Icon string
	Href             string // Link statt Aktion
	Post             string // Formular mit POST an diese Adresse (z. B. /override-logout)
	Action, Arg      string // Name in pdh-frame.js und sein Wert (data-ribbon-action/-arg)
	Menu             []ribbonItem
	When             string // "" immer, "idle" nur ohne offene Bearbeitung, "editing" nur währenddessen
	Count            int    // Zahl am Knopf
	Primary          bool
	Disabled         bool   // echt gesperrt (disabled), z. B. Rückgängig, das pdh-edit.js umschaltet
	Why              string // ausgegraut mit Grund (0.82.98): Tooltip = Grund, fokussierbar, ohne Ziel
	On               bool   // gewählt (aria-current bzw. aria-pressed, Klasse on)
	Tip              string // Tooltip, sonst Label
	Blank            bool   // Link in neuem Fenster
	Download         bool   // Link lädt eine Datei: kein neues Fenster, die Seite bleibt stehen
	Since            string // laufende Zeit: Beginn (RFC3339 UTC) für die Dauer am Knopf
	Confirm          string // Rückfrage vor einer Aktion mit rec-post (data-ribbon-confirm), sonst die Standardfrage
	Std              stdKey // Standardtaste (ribbon_std.go): data-std, pdh-std.js schaltet sie nach Stand
	Clip             string // Art, die die Ablage haben muss, damit „Einfügen“ geht (data-std-clip)
	Idle             string // Grund, solange pdh-std.js die Taste nicht freigibt (data-why-idle)
	NoRight          string // Grund, wenn die Person am markierten Eintrag bzw. am Ziel kein Recht hat (data-why-right)
}

type ribbonGroup struct {
	Label           string
	Items           []ribbonItem
	Slot            string // Einhängeplatz im Band: ein Skript der Seite hängt seine fertige Leiste hinein (Designer, data-design-slot)
	Std             bool   // Standardgruppe „Bearbeiten“ (ribbon_std.go): bis 1180 px als Leiste im Formular
	StdKind, StdSel string // Art und markierte Kennung der Seite (data-std-kind, data-std-sel)
	StdName         string // Anzeigename der Markierung (data-std-name)
	StdInto         string // wohin „Einfügen“ an der Auswahl des Servers bzw. ganz oben darf: „cut copy“, „-“ = nirgends, "" = Attribut fehlt (data-std-into)
	StdCan          string // Rechte an der Auswahl des Servers (data-std-can)
}

type ribbonTab struct {
	Key, Label string
	Href       string // Band einer anderen Unterseite: Link
	Band       bool   // Unterseite des Bereichs
	Page       bool   // Band der offenen Seite
	Selected   bool   // beim Laden gewählt
	External   bool
	Groups     []ribbonGroup
}

// Panel: Reiter mit eigenem Inhalt (nicht nur Link).
func (t ribbonTab) Panel() bool { return !t.Band || t.Page }

// ribbonActions: alle Aktionen, die pdh-frame.js ausführt (Test prüft beide Seiten).
var ribbonActions = []string{"create", "toggle-right", "toggle-narrow", "fullscreen", "fav", "areas-order",
	"dashboard-edit", "areas-firm", "tree-edit", "style", "mode", "palette", "density", "search", "share-chat", "override-login",
	"undo", "rec-attach", "rec-reopen", "rec-open-again", "save-edit", "cancel-edit", "time-start", "time-stop", "time-manual", "dash-standard", "leit-standard", "addw", "dash-reset", "noop", "scan", "service-reload", "service-open",
	"hist-back", "hist-fwd", "design-cmd", "planner-pdf", "person-save", "list-cols", "list-print", "book-submit", "book-cancel", "book-add", "book-scan", "book-remove",
	// Inventur (stock_stocktake.go, pdh-stocktake.js)
	"st-save", "st-book", "st-cancel", "st-scan",
	// Vorgangsseiten mit Baum (0.82.98, work_ribbon.go): Reiter, Feld, Bearbeiten, Assistent,
	// Löschen, Zeit am Vorgang, Baum-Ansicht je Benutzer
	"rec-tab", "rec-focus", "rec-edit", "rec-wait", "rec-pause", "complete", "rec-post", "prj-status", "rec-end", "rec-time", "tree-mode", "feed-rows", "pins-default", "pins-clear",
	// Lagerseiten (Baum und Detail Paket 2, stock_ribbon.go): Element zeigen, Lagerort verschieben
	"show", "tree-move",
	// Einstellseiten (settings_ribbon.go, pdh-settings.js)
	"settings-save", "settings-reset",
	// Cockpit der Core-Einstellungen (cockpit.go): Raster bearbeiten, Firmenvorgabe
	"grid-edit", "cockpit-standard", "area-standard",
	// Rastermodus (raster_layout.go, pdh-raster.js): Seite mit Baum anordnen
	"raster-edit", "raster-toggle", "raster-reset", "raster-save", "raster-cancel", "raster-firm", "raster-firm-reset",
	// Standardtasten (ribbon_std.go, pdh-std.js)
	"std-new", "std-save", "std-copy", "std-paste", "std-bulk", "std-cancel", "std-cut", "std-mark",
	// Messstellen (plant_tree.go): Knopf der ausgewählten Zeile drücken
	"meter-row",
	// Protokolle (protocol_pages.go, pdh-protocol.js): Aktion auf die Auswahl der Liste
	"proto-bulk",
	// Stammdaten hinzufügen (page_actions.go masterDataGroup, pdh-masterdata.js)
	"md-add",
	// Chat-Archiv (page_actions.go, pdh-chat-archive.js)
	"chat-arch"}

// navKeyForPage: Menüeintrag der Seite (für „Als Favorit anheften“).
func navKeyForPage(page string) string {
	if page == "" {
		return ""
	}
	for _, d := range navDefs {
		if d.Page == page {
			return d.Key
		}
	}
	return ""
}

// logTab: Wer das Server-Protokoll sehen darf, kommt über „Protokolle“ im Band dorthin – als Verweis,
// auch auf der Seite /protocols (deren Band trägt „Protokollierung“, die dorthin führt).
func logTab(b *BaseData, tabs []ribbonTab) {
	for i, t := range tabs {
		if t.Key == "protocols" || (t.Key == "seite" && b.Page == "protocols") {
			tabs[i] = ribbonTab{Key: "protocols", Label: tr(b.Lang, "Protokolle"), Href: "/admin/server-config/logs", Band: true}
		}
	}
}

// askNamed setzt den Namen des Eintrags hinter die Frage: „Projekt endgültig löschen? „Halle 3“. Die Aufgaben bleiben.“
func askNamed(question, name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return question
	}
	ask, rest, ok := strings.Cut(question, "?")
	if !ok {
		return question + " „" + name + "“"
	}
	if rest = strings.TrimSpace(rest); rest != "" {
		return ask + "? „" + name + "“. " + rest
	}
	return ask + "? „" + name + "“"
}

func ribbonFor(b *BaseData) []ribbonTab {
	l := func(s string) string { return tr(b.Lang, s) }
	act := func(key, label, icon, action, arg string) ribbonItem {
		return ribbonItem{Key: key, Label: l(label), Icon: icon, Action: action, Arg: arg}
	}
	can := func(p string) bool { return b.navCan != nil && b.navCan(p) }
	pa := pageActions(b)
	// Band der offenen Seite: Standardgruppe „Bearbeiten“ zuerst (ribbon_std.go), dann die Gruppen der Seite
	pageBand := withStd(b, pa.Std, pa.Band)
	b.StdBar = stdBar(b, pa.Std) // dieselben Tasten als Leiste im Formular (form_bar.gohtml)

	// ── Start ──
	start := ribbonTab{Key: "start", Label: l("Start")}
	undo := act("undo", "Rückgängig", "ti-arrow-back-up", "undo", "")
	undo.Disabled, undo.Tip = true, l("Letzten Bearbeitungsschritt zurücknehmen – bis zum Speichern (Strg+Z)")
	if b.Back != "" { // von „…“ im Lesebereich hierher gekommen (Entwurf 2026-12-09)
		start.Groups = append(start.Groups, ribbonGroup{Label: l("Zurück"), Items: []ribbonItem{
			{Key: "back", Label: l("Zurück"), Icon: "ti-arrow-left", Href: b.Back, Primary: true, Tip: l("Zurück zur vorigen Ansicht")}}})
	}
	start.Groups = append(start.Groups, ribbonGroup{Label: l("Rückgängig"), Items: []ribbonItem{undo}})
	newItem := act("new", "Neu", "ti-plus", "create", "")
	newItem.Primary = true
	for _, a := range paletteActions {
		if a.Perm == "" || can(a.Perm) {
			newItem.Menu = append(newItem.Menu, act("new-"+a.Type, a.Label, "ti-plus", "create", a.Type))
		}
	}
	news := []ribbonItem{newItem}
	if it, ok := startAssign(b); ok { // „Neu“ und „Zuweisen“ stehen nur hier (Entwurf F3/F4)
		news = append(news, it)
	}
	start.Groups = append(start.Groups, ribbonGroup{Label: l("Neu"), Items: news})
	if !b.IsSystemUser && !b.IsBoardVisit { // Kamera an Handy und Tablet (frame.css blendet am PC aus); Ziel und Rechte: scan.go
		scan := act("scan", "Scannen", "ti-scan", "scan", "")
		scan.Tip = l("QR-Code einer Anlage scannen – zeigt ihre offenen Vorgänge")
		start.Groups = append(start.Groups, ribbonGroup{Label: l("Scannen"), Items: []ribbonItem{scan}})
	}
	if g, ok := quickGroup(b); ok { // Schnellstart dieses Bereichs (quickstart.go)
		start.Groups = append(start.Groups, g)
	}
	if len(pa.Start) > 0 {
		label := b.Title
		if label == "" {
			label = l("Diese Seite")
		}
		start.Groups = append(start.Groups, ribbonGroup{Label: label, Items: pa.Start})
	}
	if g, ok := timeGroup(b); ok {
		start.Groups = append(start.Groups, g)
	}
	cop := act("copilot", "Copilot", "ti-brain", "toggle-right", "copilot")
	search := act("search", "Suchen", "ti-search", "search", "")
	search.Tip = l("Suchen (Strg+K)")
	// Geöffnete Vorgänge (Entwurf 11.8 Nr. 1): die Liste füllt pdh-frame.js aus dem Browser.
	opened := act("opened", "Geöffnet", "ti-stack-2", "", "")
	opened.Tip = l("Zuletzt geöffnete Vorgänge")
	opened.Menu = []ribbonItem{{Key: "opened-none", Label: l("Noch nichts geöffnet"), Icon: "ti-info-circle", Action: "noop", Disabled: true}}
	finden := []ribbonItem{search, cop}
	if !b.IsSystemUser {
		finden = append(finden, opened)
	}
	start.Groups = append(start.Groups, ribbonGroup{Label: l("Finden"), Items: finden})
	if b.CanChat && b.Page != "chat" {
		start.Groups = append(start.Groups, ribbonGroup{Label: l("Mitteilungen"), Items: []ribbonItem{
			act("chat", "Chat", "ti-messages", "toggle-right", "chat"),
			act("share", "Im Chat teilen", "ti-share", "share-chat", ""),
		}})
	}
	switch {
	case b.IsBoardVisit:
		start.Groups = append(start.Groups, ribbonGroup{Label: l("Terminal"), Items: []ribbonItem{
			{Key: "board-back", Label: l("Zurück zum Leitstand"), Icon: "ti-corner-up-left", Href: "/logout", Primary: true}}})
	case b.IsOverrideSession:
		start.Groups = append(start.Groups, ribbonGroup{Label: l("Terminal"), Items: []ribbonItem{
			{Key: "override-back", Label: l("Zurück zum Systemnutzer"), Icon: "ti-corner-up-left", Post: "/override-logout", Primary: true}}})
	case b.IsSystemUser:
		start.Groups = append(start.Groups, ribbonGroup{Label: l("Terminal"), Items: []ribbonItem{
			act("override-login", "Anmelden zur Erledigung", "ti-user-plus", "override-login", "")}})
	}
	tabs := []ribbonTab{start}

	// ── Bänder des Bereichs ──
	pageTab := false
	if b.Rail.Current == "verwaltung" { // drei Reiter statt einer je Verwaltungsseite (verwaltung_tabs.go)
		pb := pa // Verwaltung: Band samt Standardgruppe
		pb.Band = pageBand
		vt, carried := verwaltungTabs(b, pb)
		tabs, pageTab = append(tabs, vt...), carried
	} else {
		// Übersicht des Bereichs vorn (area_overview.go) – wie overviewUserOK nur für angemeldete
		// Personen, nicht am Terminal des Systembenutzers und nicht in der Kurzsitzung vom Leitstand
		if areaOverviewKnown(b.Rail.Current) && b.UserName != "" && !b.IsSystemUser && !b.IsBoardVisit {
			t := ribbonTab{Key: "uebersicht", Label: l("Übersicht"), Href: "/uebersicht/" + b.Rail.Current, Band: true, Page: b.Page == "uebersicht"}
			if t.Page {
				t.Groups, t.Selected, pageTab = pageBand, true, true
			}
			tabs = append(tabs, t)
		}
		for _, it := range b.Rail.Tabs {
			t := ribbonTab{Key: it.Key, Label: it.Label, Href: it.Href, Band: true, External: it.External, Page: it.Page != "" && it.Page == b.Page}
			if t.Page {
				t.Groups = pageBand
				t.Selected = true
				pageTab = true
			}
			tabs = append(tabs, t)
		}
	}
	if b.Rail.Current == "dienste" || (b.Page == "service" && !b.navOff["services"]) { // je Dienst ein Band (Verweis), dazu die Update-Seiten
		for _, s := range b.ServiceList {
			t := ribbonTab{Key: "svc-" + s.ID, Label: s.Name, Band: true, Href: "/dienste/" + s.ID}
			if !s.Embed {
				t.Href, t.External = s.URL, true
			}
			if b.Page == "service" && strings.EqualFold(b.reqPath, "/dienste/"+s.ID) {
				t.Selected, pageTab = true, true
			}
			tabs = append(tabs, t)
		}
		var upd []ribbonItem
		for _, k := range []string{"core", "serverconfig", "backup"} {
			if d, ok := navDefByKey(k); ok && b.navShown(d) {
				it := navItemFor(b, d)
				upd = append(upd, ribbonItem{Key: "upd-" + k, Label: it.Label, Icon: it.Icon, Href: it.Href})
			}
		}
		// Terminal zum Linux-Host (host_terminal.go): ohne Recht ausgegraut mit Grund, nie am Gerät
		var host []ribbonItem
		if !b.IsSystemUser && !b.IsBoardVisit && b.UserName != "" {
			term := ribbonItem{Key: "hostterm-open", Label: l("Terminal öffnen"), Icon: "ti-terminal-2", Href: "/services/terminal"}
			if !b.CanHostTerminal {
				term.Href, term.Why = "", l("Nur mit dem Recht „Terminal zum Linux-Host öffnen“ (überall).")
			}
			host = append(host, term)
		}
		if len(upd) > 0 || len(host) > 0 {
			var groups []ribbonGroup
			if len(upd) > 0 {
				groups = append(groups, ribbonGroup{Label: l("Updates"), Items: upd})
			}
			if len(host) > 0 {
				groups = append(groups, ribbonGroup{Label: l("Server"), Items: host})
			}
			tabs = append(tabs, ribbonTab{Key: "updates", Label: l("Updates"), Groups: groups})
		}
	}
	// Vorgangsseite ohne passenden Bereichsreiter (z. B. nur beteiligt, ohne Menüeintrag):
	// eigener Reiter der Seite, sonst fehlte das Band – die Reiterleiste der Detailseite
	// ist im Baum-Modus ausgeblendet (work_ribbon.go).
	if !pageTab && b.Work != nil && len(pageBand) > 0 {
		tabs = append(tabs, ribbonTab{Key: "seite", Label: tr(b.Lang, b.Work.Kind.Plural), Band: true, Page: true, Selected: true, Groups: pageBand})
	} else if !pageTab && b.Stock != nil && len(pageBand) > 0 { // Lagerseite ohne Bereichsreiter
		tabs = append(tabs, ribbonTab{Key: "seite", Label: tr(b.Lang, "Lager"), Band: true, Page: true, Selected: true, Groups: pageBand})
	} else if !pageTab && b.People != nil && len(pageBand) > 0 { // Personenseite ohne Bereichsreiter
		label := "Benutzer"
		if b.People.Kind == "roles" {
			label = "Rollen"
		}
		tabs = append(tabs, ribbonTab{Key: "seite", Label: tr(b.Lang, label), Band: true, Page: true, Selected: true, Groups: pageBand})
	} else if !pageTab && b.Settings != nil && len(pageBand) > 0 { // Einstellseite ohne Bereichsreiter (settings_frame.go)
		tabs = append(tabs, ribbonTab{Key: "seite", Label: tr(b.Lang, "Einstellungen"), Band: true, Page: true, Selected: true, Groups: pageBand})
	} else if !pageTab && (pa.Std != nil || b.Rail.HiddenPage) && len(pageBand) > 0 { // umgestellte Seite ohne Bereichsreiter (auch: Bereich ausgeblendet): das Band darf nie fehlen
		label := b.Title
		if label == "" {
			label = tr(b.Lang, "Diese Seite")
		}
		tabs = append(tabs, ribbonTab{Key: "seite", Label: label, Band: true, Page: true, Selected: true, Groups: pageBand})
	}

	// ── Ansicht ──
	look := act("m-look", "Darstellung", "ti-palette", "", "")
	if b.Look.Allow {
		look.Menu = append(look.Menu,
			act("style-fiori", "Fiori", "ti-layout-grid", "style", "fiori"),
			act("style-fluent", "Fluent", "ti-layout-grid", "style", "fluent"),
			act("palette", "Farbschema", "ti-palette", "palette", ""))
	}
	look.Menu = append(look.Menu,
		act("mode-light", "Hell", "ti-sun", "mode", "light"),
		act("mode-dark", "Dunkel", "ti-moon", "mode", "dark"),
		act("mode-system", "Wie System", "ti-device-desktop", "mode", "system"),
		act("density-compact", "Kompakt", "ti-line-height", "density", "90"),
		act("density-normal", "Normal", "ti-line-height", "density", "100"),
		act("density-touch", "Berührung", "ti-hand-finger", "density", "115"))
	if !b.IsSystemUser { // Zeilen je Spalte im Lesebereich (feed_columns.go); am Gerät gilt die Firmenvorgabe
		for _, n := range feedRowsChoices {
			it := act("feedrows-"+strconv.Itoa(n), l("Zeilen im Lesebereich")+": "+strconv.Itoa(n), "ti-list-details", "feed-rows", strconv.Itoa(n))
			it.On = b.FeedRowsOwn == n // aktuelle Wahl
			look.Menu = append(look.Menu, it)
		}
		firm := act("feedrows-0", "Zeilen im Lesebereich wie die Firma", "ti-list-details", "feed-rows", "0")
		firm.On = b.FeedRowsOwn == 0
		look.Menu = append(look.Menu, firm)
	}
	viewItems := []ribbonItem{look}
	if !b.IsSystemUser { // Terminal: Bereiche gelten für alle, dort nicht anpassbar
		adjust := act("m-adjust", "Anpassen", "ti-adjustments", "", "")
		if k := navKeyForPage(b.Page); k != "" && !b.navOff[k] {
			adjust.Menu = append(adjust.Menu, act("fav", "Als Favorit", "ti-star", "fav", k))
		}
		adjust.Menu = append(adjust.Menu, act("areas-order", "Bereiche ordnen", "ti-arrows-sort", "areas-order", ""),
			act("dashboard-edit", "Startseite anpassen", "ti-layout-dashboard", "dashboard-edit", ""),
			ribbonItem{Key: "quick-adjust", Label: l("Schnellstart anpassen"), Icon: "ti-bolt", Href: "/quickstart?bereich=" + b.Rail.Current})
		if can(permUIDefaults) {
			adjust.Menu = append(adjust.Menu, act("areas-firm", "Reihenfolge als Firmenvorgabe", "ti-building", "areas-firm", ""))
		}
		rv := b.Raster()
		if rv.Edit { // Rastermodus (raster_layout.go): Seite mit Baum anordnen
			arrange := act("raster-edit", "Seite anordnen", "ti-layout-grid-add", "raster-edit", "")
			arrange.Tip = l("Baum, Inhalt und Bausteine dieser Seite auf dem Raster anordnen")
			back := act("raster-reset-own", "Seitenaufbau zurücksetzen", "ti-restore", "raster-reset", "")
			if !rv.HasOwn {
				back.Why = l("Es gilt schon die Vorgabe – du hast diese Seite nicht selbst angeordnet.")
			}
			adjust.Menu = append(adjust.Menu, arrange, back)
		}
		viewItems = append(viewItems, adjust)
	}
	// Gestaltung und Seitenaufbau stehen seit 0.82.126 im Einstellbaum (Verwaltung › Systemeinstellungen),
	// nicht mehr als Gruppe „Oberfläche“ unter Ansicht.
	viewItems = append(viewItems, pa.View...) // Ansichten der Seite (z. B. „Baum“ auf den Vorgangsseiten)
	if !b.IsSystemUser && b.UserName != "" { // Kombinationsansicht der Detailansichten (pdh-pins.js); ohne Reiter der Seite ausgegraut (pdh-frame.js)
		def := act("pins-default", "Kombinationsansicht als Standard", "ti-columns", "pins-default", "")
		def.Tip = l("Die jetzt angehakten Reiter („Dauerhaft anzeigen“) gelten als Standard für alle Detailansichten, die einen Reiter dieses Namens haben. Noch einmal wählen, wenn dasselbe schon gilt: Standard aus.")
		def.On = len(b.PinDefault) > 0
		end := act("pins-clear", "Kombinationsansicht beenden", "ti-columns", "pins-clear", "")
		end.Tip = l("Alle Haken „Dauerhaft anzeigen“ dieser Seite wegnehmen")
		viewItems = append(viewItems, def, end)
	}
	// „Protokollierung“ steht in jedem Bereich rechts neben dessen Bändern (protocol_pages.go)
	if can(permFormsView) {
		tabs = append(tabs, protocolTab(b))
	}
	if b.CanLogs {
		logTab(b, tabs)
	}
	viewGroups := []ribbonGroup{{Label: l("Ansicht"), Items: viewItems}}
	if g, ok := rasterGroup(b); ok {
		viewGroups = append(viewGroups, g)
	}
	if !b.IsSystemUser { // Merkliste der letzten 20 Seiten (pdh-history.js): Pfeile Zurück/Vor, Liste füllt das Skript aus dem Browser
		hb := act("hist-back", "Zurück", "ti-arrow-left", "hist-back", "")
		hb.Tip = l("Zur zuletzt geöffneten Seite zurück (Alt+Umschalt+←)")
		hf := act("hist-fwd", "Vor", "ti-arrow-right", "hist-fwd", "")
		hf.Tip = l("Wieder vor zur Seite, von der du zurückgesprungen bist (Alt+Umschalt+→)")
		hl := act("history", "Zuletzt geöffnet", "ti-history", "", "")
		hl.Tip = l("Die letzten 20 Seiten dieser Sitzung – ein Klick springt dorthin (Alt+Umschalt+↓)")
		hl.Menu = []ribbonItem{{Key: "history-none", Label: l("Noch nichts gemerkt"), Icon: "ti-info-circle", Action: "noop", Disabled: true}}
		viewGroups = append(viewGroups, ribbonGroup{Label: l("Verlauf"), Items: []ribbonItem{hb, hf, hl}})
	}
	tabs = append(tabs, ribbonTab{Key: "ansicht", Label: l("Ansicht"), Groups: append(viewGroups, []ribbonGroup{
		{Label: l("Leisten"), Items: []ribbonItem{
			act("right", "Rechte Leiste", "ti-layout-sidebar-right", "toggle-right", ""),
			act("narrow", "Schmale Leiste", "ti-list", "toggle-narrow", ""),
			act("fullscreen", "Vollbild", "ti-arrows-maximize", "fullscreen", ""),
		}},
	}...)})

	// ── Einstellungen, Hilfe ──
	items := areaSettings(b, b.Rail.Current)
	if treeMovable(b) { // Ziehen im Baum ist aus, bis der Schalter es einschaltet (pdh-frame.js)
		it := act("tree-edit", "Bearbeitungsmodus", "ti-arrows-move", "tree-edit", "")
		it.Tip = l("Bearbeitungsmodus: Einträge im Baum per Ziehen verschieben")
		items = append([]ribbonItem{it}, items...)
	}
	if len(items) > 0 {
		tabs = append(tabs, ribbonTab{Key: "einstellungen", Label: l("Einstellungen"), Groups: []ribbonGroup{{Label: l("Einstellungen"), Items: items}}})
	}
	tabs = append(tabs, ribbonTab{Key: "hilfe", Label: l("Hilfe"), Groups: []ribbonGroup{{Label: l("Hilfe"), Items: []ribbonItem{
		act("help-page", "Hilfe zu dieser Seite", "ti-help", "toggle-right", "help"),
		{Key: "manual", Label: l("Handbuch"), Icon: "ti-book", Href: "/help"},
		{Key: "versions", Label: l("Versionen & Updates"), Icon: "ti-history", Href: "/help#versions"},
		{Key: "imprint", Label: l("Impressum & Lizenzen"), Icon: "ti-certificate", Href: imprintURL},
	}}}})

	sel := false
	for _, t := range tabs {
		sel = sel || t.Selected
	}
	if !sel {
		tabs[0].Selected = true
	}
	return tabs
}

// areaSettings: Einstellungen des Bereichs (Entwurf 11.3) – nur, wofür das Recht da ist.
// Die übrigen Bereiche bekommen ihre Einstellungen mit Teil 6.
func areaSettings(b *BaseData, area string) []ribbonItem {
	var out []ribbonItem
	navLink := func(navKey, icon string) {
		if d, ok := navDefByKey(navKey); ok && b.navShown(d) {
			it := navItemFor(b, d)
			out = append(out, ribbonItem{Key: "set-" + navKey, Label: it.Label, Icon: icon, Href: it.Href})
		}
	}
	switch area {
	case "material", "anlagen":
		navLink("labeldesign", "ti-layout-board-split")
	case "start":
		if b.CoreSection("vorgaben") { // wie die Seite: Recht überall, kein Systembenutzer, keine Kurzsitzung
			out = append(out, ribbonItem{Key: "set-defaults", Label: tr(b.Lang, "Startseite-Vorgaben"), Icon: "ti-layout-dashboard", Href: "/core/settings?abschnitt=vorgaben"})
		}
		navLink("leitstaende", "ti-device-tv")
	case "verwaltung":
		navLink("core", "ti-settings")
		navLink("serverconfig", "ti-adjustments-cog")
		navLink("labeldesign", "ti-layout-board-split")
		navLink("documents", "ti-forms")
		navLink("formfill", "ti-forms")
	}
	return out
}

// OrderKeys: aktuelle Reihenfolge als Liste mit Leerzeichen (data-order an der Leiste,
// für pdh-frame.js: „Als Firmenvorgabe speichern“).
func (v areaView) OrderKeys() string {
	keys := make([]string, 0, len(v.Areas))
	for _, a := range v.Areas {
		keys = append(keys, a.Key)
	}
	return strings.Join(keys, " ")
}
