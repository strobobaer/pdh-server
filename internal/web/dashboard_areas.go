package web

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/ruesten"
)

// Widgets der Bereiche für die Startseite: Stillstände, Rüstzeiten, Projekte, Labor,
// Prüfpflichten, IT und Bestellungen. Jedes prüft das Recht seiner Fachseite und zeigt nur,
// was die Person dort auch sieht (Abteilung, Anlagen im Bau). Ohne Anmeldung bleiben sie leer.

// widgetRows: höchstens so viele Zeilen je Kachel.
const widgetRows = 8

// widgetPermOK: "" = alle; "a|b" = eines der Rechte genügt.
func widgetPermOK(perm string, has func(string) bool) bool {
	return perm == "" || slices.ContainsFunc(strings.Split(perm, "|"), has)
}

// areaRequest: eine Anfrage der angemeldeten Person für die Sicht-Regeln der Fachseiten
// (Widgets bekommen nur die Kennung). nil = niemand angemeldet oder keines der Rechte.
func (h *Handler) areaRequest(ctx context.Context, uid, perm string) (*http.Request, error) {
	u, ok := ctx.Value("user").(*users.User)
	if h.db == nil || h.rbac == nil || uid == "" || !ok || u == nil || u.ID != uid {
		return nil, nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil || !widgetPermOK(perm, func(p string) bool { return h.hasPerm(r, p) }) {
		return nil, err
	}
	return r, nil
}

// joinSub: die nicht leeren Teile einer Unterzeile.
func joinSub(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// isoDay: „2026-12-15“ als „15.12.2026“; anderes bleibt, wie es ist.
func isoDay(s string) string {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Format("02.01.2006")
	}
	return s
}

// ── Stillstände ──────────────────────────────────────────────

// downtimeSightIDs: Anlagen, deren Stillstände die Person sieht (Recht je Abteilung, Anlagen im Bau, Grenze des
// Administrators). r ist nil, wenn sie gar keine sehen darf. Für die beiden Stillstands-Widgets.
func (h *Handler) downtimeSightIDs(ctx context.Context, uid string) (r *http.Request, ids []string, scope *deptScope, err error) {
	r, err = h.areaRequest(ctx, uid, "")
	if r == nil || err != nil || !h.seesKind(r, "downtime") {
		return nil, nil, nil, err
	}
	u := getUser(r)
	gi, err := h.loadGlobalInfra(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	scope = h.requestScope(r)
	gi.withoutBlocked(scope)
	own := h.downtimeEntryPlants(ctx, scope)
	for id := range gi.infraSet(terminalSlide{}) {
		if own[id] || h.downtimeSees(u.ID, string(u.Role), gi.depts[id]) {
			ids = append(ids, id)
		}
	}
	return r, ids, scope, nil
}

// loadListDowntimes: laufende Stillstände, der längste zuerst (Sicht wie die Seite Stillstände).
func loadListDowntimes(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, ids, scope, err := h.downtimeSightIDs(ctx, uid)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	// „seit morgen“: es bleiben nur die laufenden Einträge
	entries, err := h.downtimeEntries(ctx, ids, scope, time.Now().Add(24*time.Hour), 500)
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e downtimeEntry) bool { return !e.Running() })
	h.downtimeLogos(ctx, uid, entries)
	if len(entries) == 0 {
		return []listItem(nil), nil
	}
	slices.SortStableFunc(entries, func(a, b downtimeEntry) int { return a.Start.Compare(b.Start) })
	places, err := h.downtimePlaces(r)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	paths := places.shownPaths(lang)
	var out []listItem
	for _, e := range entries[:min(len(entries), widgetRows)] {
		title := e.Reason
		if title == "" {
			title = tr(lang, "Stillstand")
		}
		kind := ""
		if e.Planned {
			kind = tr(lang, "Geplant")
		}
		it := listItem{Icon: recordIcon("downtime"), Title: title, Sub: joinSub(paths[e.InfraID], e.StartText(), kind),
			URL: "/downtime?open=" + e.ID, Badge: e.ProdDuration(), BadgeClass: "b-red"}
		if e.Logo != nil {
			it.Origin, it.OriginLogo = e.Logo.Name, e.Logo
		}
		out = append(out, it)
	}
	return out, nil
}

// ── Rüstzeiten ───────────────────────────────────────────────

// loadListSetups: laufende Rüstzeiten (und Ordnung & Sauberkeit), die älteste zuerst. Rot,
// wenn die Höchstdauer überschritten ist.
func loadListSetups(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "")
	if r == nil || err != nil || !h.seesKind(r, setupRef) {
		return []listItem(nil), err
	}
	cond, args := sightSQL(h.requestScope(r), setupRef, "s", 0)
	rows, err := h.db.Query(ctx, `SELECT s.id::text, s.number, COALESCE(i.name, ''), s.started_at,
			COALESCE(NULLIF(s.button_name, ''), sr.name, ''), s.origin, s.max_minutes, s.kind
		FROM setup_times s
		JOIN infrastructure i ON i.id = s.infrastructure_id
		JOIN setup_reasons sr ON sr.id = s.reason_id
		WHERE s.status = 'running' AND s.archived_at IS NULL`+cond+`
		ORDER BY s.started_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type setupRow struct {
		id, plant, name, origin, kind string
		number, max                   int
		started                       time.Time
	}
	var list []setupRow
	for rows.Next() {
		var s setupRow
		if err := rows.Scan(&s.id, &s.number, &s.plant, &s.started, &s.name, &s.origin, &s.max, &s.kind); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	lang := ctxLang(ctx)
	var out []listItem
	for _, s := range list {
		now := time.Now()
		it := listItem{Icon: recordIcon(setupRef), Title: joinSub(ruesten.Number(s.number), tr(lang, s.name)),
			Sub: joinSub(s.plant, s.started.In(workLocation).Format("02.01.2006 15:04")), URL: "/setup/" + s.id,
			Badge: setupDuration(s.started, now), BadgeClass: "b-blue"}
		if s.kind != ruesten.KindClean && s.origin != ruesten.OriginSync && s.max > 0 && now.After(s.started.Add(time.Duration(s.max)*time.Minute)) {
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
		if len(out) == widgetRows {
			break
		}
	}
	return out, nil
}

// ── Projekte ─────────────────────────────────────────────────

// loadListProjects: nicht abgeschlossene Projekte, der nächste Endtermin zuerst.
func loadListProjects(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permProjectsView)
	if r == nil || err != nil || h.projects == nil {
		return []listItem(nil), err
	}
	set, err := h.projectsShown(r, "")
	if err != nil {
		return nil, err
	}
	open := slices.DeleteFunc(set.shown, func(p ProjectView) bool { return p.Status == "completed" })
	hideLockedInfra(h.constructionSight(r), open)
	slices.SortStableFunc(open, func(a, b ProjectView) int {
		if (a.EndDateISO == "") != (b.EndDateISO == "") { // ohne Termin ans Ende
			if a.EndDateISO == "" {
				return 1
			}
			return -1
		}
		return strings.Compare(a.EndDateISO, b.EndDateISO)
	})
	lang := ctxLang(ctx)
	today := time.Now().In(workLocation).Format("2006-01-02")
	var out []listItem
	for _, p := range open[:min(len(open), widgetRows)] {
		it := listItem{Icon: recordIcon("project"), Nr: vorgNr("project", p.Number), Title: p.Name, Sub: joinSub(tr(lang, p.StatusLabel), p.InfraName), URL: "/projects/" + p.ID}
		if p.EndDateISO != "" {
			it.Badge, it.BadgeClass = p.EndDate, "b-gray"
			if p.EndDateISO < today {
				it.BadgeClass = "b-red"
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// ── Anlagen im Bau ───────────────────────────────────────────

// loadListConstruction: die obersten Anlagen im Projektmodus, die die Person sehen darf – gesperrte
// (auch bei nicht ladbarem Stand) fehlen ganz.
func loadListConstruction(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "infrastructure.view|infrastructure.edit")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	cs := h.constructionSight(r)
	if cs.Broken {
		return []listItem(nil), nil
	}
	rows, err := h.db.Query(ctx, `SELECT i.id::text, i.name, COALESCE(p.name, '') FROM infrastructure i
		LEFT JOIN projects p ON p.id = i.construction_project_id
		WHERE i.construction_project_id IS NOT NULL AND i.hidden_at IS NULL ORDER BY lower(i.name), i.id`)
	if err != nil {
		return nil, err
	}
	var all [][3]string
	for rows.Next() {
		var a [3]string
		if err := rows.Scan(&a[0], &a[1], &a[2]); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, a)
	}
	rows.Close() // erst lesen, dann die Rechte prüfen
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []listItem
	for _, a := range all {
		if len(out) == widgetRows {
			break
		}
		if cs.Locked(a[0]) || !(h.hasPermRec(r, "infrastructure.view", "infrastructure", a[0]) || h.hasPermRec(r, "infrastructure.edit", "infrastructure", a[0])) {
			continue
		}
		out = append(out, listItem{Icon: "ti-barrier-block", Title: a[1], Sub: a[2], URL: "/infrastructure/" + a[0]})
	}
	return out, nil
}

// loadListHandover: die Anlagen im Bau der Sicht (wie „Anlagen im Bau“) mit den offenen Punkten der
// Prüfliste; wer übergeben darf, kommt direkt zur Übergabe, sonst zu den Nachweisen.
func loadListHandover(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error) {
	v, err := loadListConstruction(h, ctx, uid, inst, can)
	items, _ := v.([]listItem)
	if err != nil || len(items) == 0 {
		return items, err
	}
	r, err := h.areaRequest(ctx, uid, "infrastructure.view|infrastructure.edit")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	lang := h.requestLang(r)
	for i := range items {
		id := strings.TrimPrefix(items[i].URL, "/infrastructure/")
		list, err := h.handoverChecks(r, h.db, lang, id)
		if err != nil {
			return nil, err
		}
		open := tr(lang, "bereit zur Übergabe")
		if list.Open > 0 {
			open = tr(lang, "%d offene Punkte", list.Open)
		}
		if list.Partial { // nicht alles sichtbar: nichts Vollständiges behaupten
			if list.Open == 0 {
				open = tr(lang, "soweit für dich sichtbar")
			} else {
				open += " · " + tr(lang, "soweit für dich sichtbar")
			}
		}
		if items[i].Sub != "" {
			open += " · " + items[i].Sub
		}
		items[i].Sub, items[i].Icon = open, "ti-transfer-in"
		if h.constructionMayIn(r, id) {
			items[i].URL += "?tab=master#handover"
		} else {
			items[i].URL += "?tab=checks"
		}
	}
	return items, nil
}

// ── Labor ────────────────────────────────────────────────────

// loadListLab: offene Prüfaufträge, der nächste Termin zuerst.
func loadListLab(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permLabView)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	sight, err := h.labSight(r)
	if err != nil {
		return nil, err
	}
	where, args := labFilter{tab: "offen", sight: sight, lock: h.labLockScope(r)}.where(true)
	rows, err := h.db.Query(ctx, labSelect+where+` ORDER BY o.due_on NULLS LAST, o.number LIMIT `+strconv.Itoa(widgetRows), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var orders []labOrderRec
	for rows.Next() {
		o, err := scanLabOrder(rows)
		if err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(orders) == 0 {
		return []listItem(nil), nil
	}
	lang := ctxLang(ctx)
	paths := h.labPlacesFor(ctx, sight, h.infraTreeFor(r)).shownPaths(lang)
	var out []listItem
	for _, o := range orders {
		it := listItem{Icon: "ti-flask", Title: joinSub(o.Number, o.Title), Sub: joinSub(tr(lang, o.StatusLabel), paths[o.InfraID]), URL: "/lab/" + o.ID}
		if o.DueOn != nil {
			it.Badge, it.BadgeClass = o.DueText(), "b-gray"
			if o.Overdue() {
				it.BadgeClass = "b-red"
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// loadListLabFlow: was im Ablauf wartet – Warnhinweise, Anträge, angeforderte Proben; das Älteste zuerst.
func loadListLabFlow(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permLabView)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	rows, err := h.labRowsAt(r, lang, " AND (o.status IN ('applied', 'requested') OR "+labWarnSQL("o")+")", widgetRows, nil,
		labWarnSQL("o")+" DESC, o.status, o.created_at, o.number")
	if err != nil {
		return nil, err
	}
	var out []listItem
	for _, o := range rows {
		it := listItem{Icon: "ti-flask", Title: joinSub(o.Number, o.Title), Sub: o.InfraPath, URL: "/lab/" + o.ID, Badge: tr(lang, o.StatusLabel), BadgeClass: o.StatusClass}
		if o.Warn {
			it.Badge, it.BadgeClass = tr(lang, o.ResultLabel), "b-red"
		} else if o.Status == "applied" {
			it.BadgeClass = "b-amber"
		}
		out = append(out, it)
	}
	return out, nil
}

// ── Prüfpflichten ────────────────────────────────────────────

// loadListObligations: überfällige und bald fällige Prüfpflichten (Sicht wie der Überblick der Anlagen).
func loadListObligations(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "infrastructure.view|infrastructure.edit|infrastructure.obligations")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	cond, args, ok := h.obligationSight(r, "o", 0)
	if !ok {
		return []listItem(nil), nil
	}
	// eigene Abfrage statt dueObligationsFor: ein Ladefehler darf nicht wie „nichts fällig“ aussehen
	rows, err := h.db.Query(ctx, `SELECT o.infrastructure_id::text, COALESCE(i.name, ''), o.kind, o.title, o.next_due, o.next_due < CURRENT_DATE
		FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE `+obligationDueCond+` AND `+cond+`
		ORDER BY o.next_due, o.title LIMIT `+strconv.Itoa(widgetRows), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lang := ctxLang(ctx)
	var out []listItem
	for rows.Next() {
		var infra, plant, kind, title string
		var due time.Time
		var overdue bool
		if err := rows.Scan(&infra, &plant, &kind, &title, &due, &overdue); err != nil {
			return nil, err
		}
		it := listItem{Icon: "ti-clipboard-check", Title: title, Sub: joinSub(tr(lang, obligationKinds[kind]), plant),
			URL: "/infrastructure/" + infra + "?tab=checks", Badge: due.Format("02.01.2006"), BadgeClass: "b-amber"}
		if overdue {
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ── IT ───────────────────────────────────────────────────────

// loadListIT: Geräte, die offline sind, danach die in Wartung (Sicht wie die IT-Seite).
func loadListIT(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "it.view|it.edit")
	if r == nil || err != nil || h.it == nil {
		return []listItem(nil), err
	}
	all, err := h.it.List(ctx, "", "")
	if err != nil {
		return nil, err
	}
	visible := h.itVisibleIDs(r) // nil = alle
	label := h.constructionLabeler(r)
	lang := ctxLang(ctx)
	var offline, service []listItem
	for _, a := range all {
		if a.Status == "retired" || visible != nil && !visible[a.ID] {
			continue
		}
		down := a.NetSource != "" && !a.NetDetached && a.NetState == "offline"
		if !down && a.Status != "maintenance" {
			continue
		}
		it := listItem{Icon: "ti-server", Title: a.Name, Sub: itInfraLabel(label, a), URL: "/it/" + a.ID}
		if down {
			it.Badge, it.BadgeClass = tr(lang, "offline"), "b-red"
			offline = append(offline, it)
		} else {
			it.Badge, it.BadgeClass = tr(lang, "Wartung"), "b-amber"
			service = append(service, it)
		}
	}
	out := append(offline, service...)
	return out[:min(len(out), widgetRows)], nil
}

// ── Bestellungen ─────────────────────────────────────────────

// loadListPurchases: offene Bestellvorgänge, überfällige zuerst, dann nach Liefertermin.
func loadListPurchases(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permPurchaseView)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	open, due, err := h.openPurchasesFor(r)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	var out []listItem
	for _, p := range open[:min(len(open), widgetRows)] {
		title := p.Title
		if title == "" {
			title = p.SupplierName
		}
		date := ""
		if d := due(p); d != "9999" {
			date = isoDay(d)
		}
		it := listItem{Icon: "ti-truck-delivery", Title: joinSub(p.Number, title), Sub: joinSub(p.SupplierName, date),
			URL: "/purchases/" + p.ID, Badge: tr(lang, p.StatusLabel), BadgeClass: p.StatusClass}
		if p.Late {
			it.Badge, it.BadgeClass = tr(lang, "überfällig"), "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}

// openPurchasesFor: offene Bestellvorgänge, die die Person in ihrer Abteilung sieht, überfällige
// zuerst, dann nach Termin; due liefert den Termin ("9999" = ohne).
func (h *Handler) openPurchasesFor(r *http.Request) ([]*purchaseView, func(*purchaseView) string, error) {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, purchaseSelect+` WHERE o.status NOT IN ('closed', 'cancelled') ORDER BY o.created_at DESC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var open []*purchaseView
	for rows.Next() {
		p, err := scanPurchase(rows)
		if err != nil {
			return nil, nil, err
		}
		open = append(open, p)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()
	open = slices.DeleteFunc(open, func(p *purchaseView) bool { return !h.hasPermIn(r, permPurchaseView, deptList(p.DepartmentID)) })
	// bestätigter, sonst gewünschter Termin; ohne Termin ans Ende
	due := func(p *purchaseView) string {
		if p.ConfirmedDelivery != "" {
			return p.ConfirmedDelivery
		}
		if p.WantedDate != "" {
			return p.WantedDate
		}
		return "9999"
	}
	slices.SortStableFunc(open, func(a, b *purchaseView) int {
		if a.Late != b.Late {
			if a.Late {
				return -1
			}
			return 1
		}
		return strings.Compare(due(a), due(b))
	})
	return open, due, nil
}

// loadListPlannedStops: laufende und kommende geplante Stillstände aus Wartungen und Aufgaben, laufende zuerst,
// sonst nach Beginn. Anlagen wie bei „Laufende Stillstände“, dazu die Sicht auf den Vorgang.
func loadListPlannedStops(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, ids, _, err := h.downtimeSightIDs(ctx, uid)
	if r == nil || err != nil || len(ids) == 0 {
		return []listItem(nil), err
	}
	rows, err := h.db.Query(ctx, `SELECT s.kind, s.id::text, s.title, i.id::text, i.name, s.stop_from, s.stop_to, d.id IS NOT NULL
		  FROM `+plannedStopRows+` s JOIN infrastructure i ON i.id = s.infrastructure_id
		  LEFT JOIN downtimes d ON d.planned_kind = s.kind AND d.planned_id = s.id AND d.ended_at IS NULL AND d.archived_at IS NULL
		 WHERE s.stop_from IS NOT NULL AND i.id = ANY($1::uuid[])
		   AND (d.id IS NOT NULL OR (NOT s.closed AND NOT s.archived AND s.stop_to >= now()))
		 ORDER BY d.id IS NULL, s.stop_from, s.title LIMIT 200`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []plannedStopEntry
	running := map[string]bool{}
	for rows.Next() {
		var e plannedStopEntry
		var stands bool
		if err := rows.Scan(&e.Kind, &e.ID, &e.Title, &e.InfraID, &e.InfraName, &e.From, &e.To, &stands); err != nil {
			return nil, err
		}
		list, running[e.ID] = append(list, e), stands
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	list = h.plannedStopsVisible(r, list)
	lang := ctxLang(ctx)
	var out []listItem
	for _, e := range list[:min(len(list), widgetRows)] {
		it := listItem{Icon: recordIcon("downtime"), Title: e.Title, Sub: joinSub(e.InfraName, e.Range(), tr(lang, e.Label())), URL: e.URL()}
		switch {
		case running[e.ID]:
			it.Badge, it.BadgeClass = tr(lang, "Steht"), "b-red"
		case !e.From.After(time.Now()):
			it.Badge, it.BadgeClass = tr(lang, "Zeitraum läuft"), "b-amber"
		}
		out = append(out, it)
	}
	return out, nil
}
