package web

// Bereich Daten im neuen Rahmen (0.90.0 Paket 5b): Import und Export mit dem Baum
// Verbindungsart → Verbindung, Abgleich mit dem Baum Zielart → Profil. Mitte bleibt die Liste
// bzw. die Seite der Verbindung oder des Profils, die Funktionen stehen im Menüband. Sicht wie die
// Listen: Verbindungen mit dem Leserecht der Richtung, Profile mit sync.view am Profil.

import (
	"net/http"
	"net/url"
	"sort"
	"strings"

	"pdh/internal/modules/extsync"
)

// buildConnTree: je Verbindungsart (Reihenfolge der Auswahl im Formular) die Verbindungen nach
// Namen; Arten, die es nicht mehr gibt, stehen hinten unter ihrem Schlüssel.
func buildConnTree(direction string, conns []ConnectionView, sel, lang string) treeView {
	byKind := map[string][]ConnectionView{}
	for _, c := range conns {
		byKind[c.Kind] = append(byKind[c.Kind], c)
	}
	var groups []areaGroup
	add := func(kind, label string) {
		list := byKind[kind]
		delete(byKind, kind)
		if len(list) == 0 {
			return
		}
		sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
		g := areaGroup{ID: "k:" + kind, Name: label, Icon: connKindIcon(direction)}
		for _, c := range list {
			l := treeLeaf{ID: c.ID, Title: c.Name, URL: "/" + direction + "/connections/" + url.PathEscape(c.ID), Active: c.ID == sel}
			switch {
			case c.Builtin:
				l.StatusLabel, l.StatusTone = tr(lang, "eingebaut"), "muted"
			case !c.Enabled:
				l.StatusLabel, l.StatusTone = tr(lang, "aus"), "muted"
			}
			g.Leaves = append(g.Leaves, l)
		}
		groups = append(groups, g)
	}
	for _, o := range connectionKindOptions(direction) {
		add(o.Value, tr(lang, o.Label))
	}
	rest := make([]string, 0, len(byKind))
	for k := range byKind {
		rest = append(rest, k)
	}
	sort.Strings(rest)
	for _, k := range rest {
		add(k, connectionKindLabel(direction, k))
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelLeaf: sel})
}

func connKindIcon(direction string) string {
	if direction == "export" {
		return "ti-database-export"
	}
	return "ti-database-import"
}

// attachConnFrame: Baum und Menüband von Import bzw. Export (nur neuer Rahmen). sel = Verbindung
// der Detailseite ("" = Liste).
func (h *Handler) attachConnFrame(r *http.Request, b *BaseData, direction string, conns []ConnectionView, canWrite bool, sel string) {
	if b == nil || !b.NewFrame {
		return
	}
	f := &areaFrame{Key: direction, Acts: h.connPageActs(r, b, direction, canWrite, sel != "")}
	if areaTreeWanted(r, b) {
		if conns == nil && sel != "" {
			var err error
			if conns, err = h.importExportConnections(r.Context(), direction); err != nil {
				componentLog("import").Error().Err(err).Msg("verbindungsbaum laden")
			}
		}
		v := buildConnTree(direction, conns, sel, b.Lang)
		label, root := tr(b.Lang, "Import-Verbindungen"), tr(b.Lang, "Alle Import-Verbindungen")
		if direction == "export" {
			label, root = tr(b.Lang, "Export-Verbindungen"), tr(b.Lang, "Alle Export-Verbindungen")
		}
		view := "tree"
		if sel != "" {
			view = "detail"
		} else if len(conns) <= 1 {
			view = "list"
		}
		areaTreeHead(&v, direction, "/"+direction, label, root, connKindIcon(direction), "/"+direction, view)
		v.BackURL = "/" + direction + "?baum=1"
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// connPageActs: Neue Verbindung (Schreibrecht der Richtung), Zuordnungen, Vorlagen bzw. ESPPDH.
func (h *Handler) connPageActs(r *http.Request, b *BaseData, direction string, canWrite, detail bool) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	tpl := tplTabelle
	if detail {
		tpl = tplDetail
	}
	acts := pageActs{Std: defaultStd(b, tpl)}
	perm := "import.write"
	if direction == "export" {
		perm = "export.write"
	}
	neu := stdItem{Label: l("Neue Verbindung"), Arg: "show:conn-form"}
	if detail {
		neu = stdItem{Label: l("Neue Verbindung"), Href: "/" + direction + "#conn-form"}
	}
	if !canWrite {
		neu = stdItem{Label: l("Neue Verbindung"), Why: stdNoRight(b, perm)}
	}
	acts.Std.Item[stdNew] = neu
	if detail {
		acts.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		acts.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	items := []ribbonItem{{Key: "io-mappings", Label: l("Zuordnungen"), Icon: "ti-arrows-right-left", Href: "/" + direction + "/mappings"}}
	if direction == "export" {
		items = append(items, ribbonItem{Key: "io-templates", Label: l("Vorlagen"), Icon: "ti-template", Href: "/export/templates"})
	} else if b.CanESPPDH {
		items = append(items, ribbonItem{Key: "io-esppdh", Label: "ESPPDH", Icon: "ti-cpu", Href: "/import/esppdh",
			Tip: l("Eigene Mess- und Zählgeräte")})
	}
	label := l("Import")
	if direction == "export" {
		label = l("Export")
	}
	acts.Band = []ribbonGroup{{Label: label, Items: items}}
	return acts
}

// ── Abgleich ──────────────────────────────────────────────

// buildSyncTree: je Zielart (Ticket, Störung …) die Profile nach Namen.
func buildSyncTree(rows []SyncListRow, sel, lang string) treeView {
	byTarget := map[string][]SyncListRow{}
	var order []string
	for _, p := range rows {
		if _, ok := byTarget[p.Target]; !ok {
			order = append(order, p.Target)
		}
		byTarget[p.Target] = append(byTarget[p.Target], p)
	}
	sort.Strings(order)
	var groups []areaGroup
	for i, t := range order {
		list := byTarget[t]
		sort.SliceStable(list, func(a, b int) bool { return strings.ToLower(list[a].Name) < strings.ToLower(list[b].Name) })
		name := t
		if name == "" {
			name = tr(lang, "Ohne Ziel")
		}
		g := areaGroup{ID: "t:" + itoa(i), Name: name, Icon: "ti-target-arrow"}
		for _, p := range list {
			l := treeLeaf{ID: p.ID, Title: p.Name, URL: "/sync/" + url.PathEscape(p.ID), Note: p.Connection, Active: p.ID == sel,
				StatusLabel: p.StateLabel}
			switch p.State {
			case extsync.StateArmed:
				l.StatusTone = "ok"
			case extsync.StateHalted:
				l.StatusTone = "warn"
			default:
				l.StatusTone = "muted"
			}
			if p.LastBad {
				l.StatusTone = "err"
			}
			g.Leaves = append(g.Leaves, l)
		}
		groups = append(groups, g)
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelLeaf: sel})
}

// syncTreeRows: die Profile, die die Person sehen darf, samt Ausgang des letzten Laufs (rot im
// Baum wie in der Liste, SyncPage) – für den Baum der Profilseite.
func (h *Handler) syncTreeRows(r *http.Request) []SyncListRow {
	store := h.syncStore()
	profiles, err := store.ListProfiles(r.Context())
	if err != nil {
		componentLog("sync").Error().Err(err).Msg("profilbaum laden")
		return nil
	}
	conns := h.syncConnOptions(r.Context())
	var out []SyncListRow
	for _, p := range profiles {
		if !h.syncCan(r, permSyncView, p.ID) {
			continue
		}
		row := SyncListRow{ID: p.ID, Name: p.Name, Target: syncProfileTargetLabel(&p), State: p.State,
			Connection: syncOptionLabel(conns, p.ConnectionID)}
		row.StateLabel, row.StateClass = syncStateLabel(p.State)
		if runs, err := store.ListRuns(r.Context(), p.ID, 1); err == nil && len(runs) > 0 {
			_, row.LastBad = syncRunSummary(runs[0])
		}
		out = append(out, row)
	}
	return out
}

// syncProfileBand: die Betriebsknöpfe des gewählten Profils im Menüband (scharf schalten, anhalten,
// jetzt abgleichen, Takt, löschen). Dieselben Wege wie der Reiter „Betrieb“ (sync_ops.go); die
// Prüfung der Rechte und der Sperrgründe macht weiterhin der jeweilige Weg selbst. Ohne Recht
// bleibt der Knopf ausgegraut mit Grund.
func (h *Handler) syncProfileBand(r *http.Request, b *BaseData, id string) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	base := "/sync/" + url.PathEscape(id)
	canRun := h.syncCan(r, permSyncRun, id)
	canEdit := h.syncCan(r, permSyncEdit, id)
	canDel := h.syncCan(r, permSyncAdmin, id)
	state := ""
	if p, err := h.syncStore().GetProfile(r.Context(), id); err == nil && p != nil {
		state = p.State
	}
	editing := canEdit && r.URL.Query().Get("edit") == "1"
	gate := func(it ribbonItem, ok bool, perm string) ribbonItem {
		if !ok {
			it.Post, it.Href, it.Confirm = "", "", ""
			it.Why = stdNoRight(b, perm)
		}
		return it
	}
	var items []ribbonItem
	if state == extsync.StateArmed {
		items = append(items,
			gate(ribbonItem{Key: "sync-run", Label: l("Jetzt abgleichen"), Icon: "ti-refresh", Post: base + "/run-web", Primary: true,
				Tip: l("Einen hereinkommenden Lauf sofort starten")}, canRun, permSyncRun),
			gate(ribbonItem{Key: "sync-pause", Label: l("Unscharf schalten"), Icon: "ti-hand-stop", Post: base + "/pause-web",
				Tip: l("Das Profil anhalten – es läuft erst nach dem Fortsetzen weiter")}, canRun, permSyncRun))
	} else {
		label := l("Scharf schalten")
		if state == extsync.StateHalted {
			label = l("Fortsetzen (scharf schalten)")
		}
		items = append(items, gate(ribbonItem{Key: "sync-arm", Label: label, Icon: "ti-bolt", Post: base + "/arm-web", Primary: true,
			Tip: l("Vor dem ersten Scharfschalten zeigt das PDH, was der erste Lauf anlegen würde")}, canRun, permSyncRun))
	}
	// ändernde Tasten: ohne den Stift grau (gate leert Ziel und Rückfrage)
	change := func(it ribbonItem, ok bool, perm string) ribbonItem {
		it = gate(it, ok, perm)
		if ok && !editing {
			it.Post, it.Href, it.Confirm = "", "", ""
			it.Why = l("Erst „Bearbeiten“ (Stift) wählen.")
		}
		return it
	}
	items = append(items,
		change(ribbonItem{Key: "sync-interval", Label: l("Takt ändern"), Icon: "ti-clock", Href: base + "?tab=ops&edit=1#sy-interval",
			Tip: l("Wie oft der Abgleich hereinholt (Minuten)")}, canEdit, permSyncEdit),
		gate(ribbonItem{Key: "sync-ops", Label: l("Betrieb"), Icon: "ti-activity", Href: base + "?tab=ops",
			Tip: l("Zustand, Warteliste und Läufe des Profils")}, true, ""),
		change(ribbonItem{Key: "sync-delete", Label: l("Profil löschen"), Icon: "ti-trash", Post: base + "/delete-web",
			Confirm: l("Profil löschen? Zuordnungen, Verknüpfungen, Warteliste und Läufe werden entfernt. Tickets und Störmeldungen im PDH und alle Daten im Fremdsystem bleiben."),
			Tip:     l("Das Profil mit seinen Zuordnungen und Läufen entfernen")}, canDel, permSyncAdmin))
	return ribbonGroup{Label: l("Profil"), Items: items}
}

// attachSyncFrame: Baum und Menüband des Abgleichs (nur neuer Rahmen). rows nil und sel gesetzt:
// die Profile werden geladen.
func (h *Handler) attachSyncFrame(r *http.Request, b *BaseData, rows []SyncListRow, canEdit bool, sel string) {
	if b == nil || !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	tpl := tplTabelle
	if sel != "" {
		tpl = tplDetail
	}
	acts := pageActs{Std: defaultStd(b, tpl)}
	neu := stdItem{Label: l("Neues Profil"), Href: "/sync?neu=1#sy-new-name"}
	if !canEdit {
		neu = stdItem{Label: l("Neues Profil"), Why: stdNoRight(b, permSyncEdit)}
	}
	acts.Std.Item[stdNew] = neu
	mayEdit := sel != "" && h.syncCan(r, permSyncEdit, sel)
	editing := mayEdit && r.URL.Query().Get("edit") == "1"
	overview := ""
	if sel != "" {
		overview = "/sync/" + url.PathEscape(sel)
		if tab := r.URL.Query().Get("tab"); syncTabs[tab] {
			overview += "?tab=" + tab
		}
		if editing {
			acts.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")} // stdSaveActive: frei, sobald geändert
			acts.Std.Item[stdCancel] = stdItem{Href: overview}
		} else {
			why := l("Erst „Bearbeiten“ (Stift) wählen.")
			acts.Std.Item[stdSave] = stdItem{Why: why}
			acts.Std.Item[stdCancel] = stdItem{Why: why}
		}
	} else if canEdit && r.URL.Query().Get("neu") == "1" {
		acts.Std.Item[stdCancel] = stdItem{Href: "/sync"}
	}
	acts.Band = []ribbonGroup{{Label: l("Abgleich"), Items: []ribbonItem{
		{Key: "sync-imports", Label: l("Importe verwalten"), Icon: "ti-eraser", Href: "/sync/imports",
			Tip: l("Importierte Vorgänge nach einem Fehlimport zurücknehmen")}}}}
	if sel != "" {
		acts.Band = append([]ribbonGroup{h.syncProfileBand(r, b, sel)}, acts.Band...)
		if mayEdit && !editing { // ohne Recht kein Stift
			href := overview + "?edit=1"
			if strings.Contains(overview, "?") {
				href = overview + "&edit=1"
			}
			g := &acts.Band[0]
			g.Items = append([]ribbonItem{{Key: "sync-edit", Label: l("Bearbeiten"), Icon: "ti-edit", Href: href}}, g.Items...)
		}
	}
	f := &areaFrame{Key: "sync", Acts: acts}
	if areaTreeWanted(r, b) {
		if rows == nil && sel != "" {
			rows = h.syncTreeRows(r)
		}
		v := buildSyncTree(rows, sel, b.Lang)
		view := "tree"
		if sel != "" {
			view = "detail"
		} else if len(rows) <= 1 {
			view = "list"
		}
		areaTreeHead(&v, "sync", "/sync", l("Abgleich-Profile"), l("Alle Profile"), "ti-arrows-exchange", "/sync", view)
		v.BackURL = "/sync?baum=1"
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}
