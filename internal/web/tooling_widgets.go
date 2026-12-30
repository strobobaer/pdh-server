package web

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Widgets der Startseite und der Dashboards sowie Strg+K. Dieselbe Sicht wie die Seiten (toolingAll).

// toolingWidgetAll: r = nil ohne Anmeldung oder Recht.
func (h *Handler) toolingWidgetAll(ctx context.Context, uid string) (r *http.Request, all []toolingItem, places toolingPlaces, err error) {
	r, err = h.areaRequest(ctx, uid, permToolingView)
	if r == nil || err != nil || !h.hasPerm(r, permToolingView) {
		return nil, nil, places, err
	}
	all, places, err = h.toolingAll(r)
	return r, all, places, err
}

func loadStatTooling(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, all, places, err := h.toolingWidgetAll(ctx, uid)
	if r == nil || err != nil {
		return statData{}, err
	}
	due, err := h.toolingDuePlaces(ctx, places, all)
	if err != nil {
		return statData{}, err
	}
	n := map[string]int{}
	for _, t := range all {
		if (t.Status == tooling.Stock && t.Parent != "") || (t.Status == tooling.Waiting && !t.ToSharpen()) {
			continue // Messer in einem Kopf liegen nicht im Lager; was nicht geschärft wird, wartet nicht darauf
		}
		n[t.Status]++
	}
	lang := ctxLang(ctx)
	sub := []string{countText(lang, n[tooling.InUse], "im Einsatz", "im Einsatz"), countText(lang, n[tooling.Stock], "scharf im Lager", "scharf im Lager")}
	if p := n[tooling.Proposed]; p > 0 {
		sub = append(sub, countText(lang, p, "Vorschlag zum Ausmustern", "Vorschläge zum Ausmustern"))
	}
	if len(due) > 0 {
		sub = append([]string{countText(lang, len(due), "Wechsel fällig oder bald fällig", "Wechsel fällig oder bald fällig")}, sub...)
	}
	late := slices.ContainsFunc(due, func(p toolingPlaceRow) bool { return p.Due.Level == tooling.LevelDue })
	return statData{Value: countText(lang, n[tooling.Waiting], "wartet", "warten"), Sub: strings.Join(sub, " · "), Color: "var(--accent)",
		URL: toolingURL + "?liste=1", Alert: late, Warn: n[tooling.Proposed] > 0 || len(due) > 0}, nil
}

// loadStatToolingParts: Zahl der Kleinteile je Zustand; Mengen verschiedener Einheiten werden nicht addiert.
func loadStatToolingParts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permToolingView)
	if r == nil || err != nil {
		return statData{}, err
	}
	seen, err := h.toolingPartsSeen(r)
	if err != nil {
		return statData{}, err
	}
	list, err := h.toolingPartRows(ctx, seen, "")
	if err != nil {
		return statData{}, err
	}
	lang := ctxLang(ctx)
	var blunt, away, use, none, short int
	for _, p := range list {
		if p.ReadyShort() {
			short++
		}
		for n, v := range map[*int]float64{&blunt: p.Blunt, &away: p.Away, &use: p.InUse} {
			if v > 0 {
				*n++
			}
		}
		if p.Sharp <= 0 && p.Active {
			none++
		}
	}
	sub := []string{countText(lang, away, "Teil außer Haus", "Teile außer Haus"), countText(lang, use, "Teil im Einsatz", "Teile im Einsatz")}
	if none > 0 {
		sub = append([]string{countText(lang, none, "Teil ohne scharfen Bestand", "Teile ohne scharfen Bestand")}, sub...)
	}
	to := toolingPartsURL
	if short > 0 {
		sub = append([]string{countText(lang, short, "Teil zu wenig einsatzbereit", "Teile zu wenig einsatzbereit")}, sub...)
		to += "?zustand=knapp"
	}
	return statData{Value: countText(lang, blunt, "Teil stumpf", "Teile stumpf"), Sub: strings.Join(sub, " · "), Color: "var(--accent)", URL: to, Warn: none > 0 || short > 0}, nil
}

// toolingDuePlaces: Einsatzstellen, an denen ein Wechsel fällig oder bald fällig ist oder der Stand fehlt.
func (h *Handler) toolingDuePlaces(ctx context.Context, places toolingPlaces, all []toolingItem) ([]toolingPlaceRow, error) {
	list, err := h.toolingPlaceRows(ctx, places, toolingVisibleIDs(all), `u.id IS NOT NULL`)
	var out []toolingPlaceRow
	for _, p := range list {
		if p.Due.Open() {
			out = append(out, p)
		}
	}
	toolingByDue(out)
	return out, err
}

func loadListToolingDue(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, all, places, err := h.toolingWidgetAll(ctx, uid)
	if r == nil || err != nil {
		return nil, err
	}
	list, err := h.toolingDuePlaces(ctx, places, all)
	lang := ctxLang(ctx)
	var out []listItem
	for _, p := range list[:min(len(list), widgetRows)] {
		badge, rest, _ := strings.Cut(p.Due.Summary(lang), " · ")
		out = append(out, listItem{Icon: "ti-alarm", Title: joinSub(p.Infra, p.Name), Sub: joinSub(joinSub(p.Item, p.ItemName), p.Due.Text(), rest), URL: p.URL(),
			Badge: badge, BadgeClass: p.Due.Class()})
	}
	return out, err
}

func loadListToolingWaiting(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	_, all, _, err := h.toolingWidgetAll(ctx, uid)
	lang := ctxLang(ctx)
	var out []listItem
	for _, t := range all {
		if (t.ToSharpen() || t.Status == tooling.Proposed) && len(out) < widgetRows {
			out = append(out, listItem{Icon: "ti-blade", Title: t.Number + " · " + t.Name, Sub: joinSub(t.Kind, t.StoragePath), URL: t.URL(),
				Badge: tr(lang, t.StateLabel()), BadgeClass: t.StateClass()})
		}
	}
	return out, err
}

// loadListToolingHeads: Köpfe mit ihren Messern. Oben steht, was Arbeit macht: stumpfe Messer, fällige Messer, leere Köpfe.
func loadListToolingHeads(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, all, places, err := h.toolingWidgetAll(ctx, uid)
	if r == nil || err != nil {
		return nil, err
	}
	rows, err := h.toolingPlaceRows(ctx, places, toolingVisibleIDs(all), `u.id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	due := map[string]toolingDue{} // Fälligkeit der Messer je Kopf
	for _, p := range rows {
		if p.Inside != nil && !p.Inside.Foreign() {
			due[p.ItemID] = p.Inside.Due
		}
	}
	lang := ctxLang(ctx)
	type row struct {
		it   listItem
		rank int
	}
	var list []row
	for _, t := range all {
		if !t.IsHead() || t.Status == tooling.Retired {
			continue
		}
		x := row{listItem{Icon: "ti-slice", Title: joinSub(t.Number, t.Name), URL: t.URL(), Badge: tr(lang, "scharf"), BadgeClass: "b-green"}, 3}
		d := due[t.ID]
		switch {
		case t.Inside == nil:
			x.it.Badge, x.it.BadgeClass, x.rank = tr(lang, "ohne Messer"), "b-gray", 2
		case t.Inside.Blunt:
			x.it.Badge, x.it.BadgeClass, x.rank = tr(lang, "Messer stumpf"), "b-amber", 0
		case d.Open():
			x.it.Badge, _, _ = strings.Cut(d.Summary(lang), " · ")
			x.it.BadgeClass, x.rank = d.Class(), 1
		}
		if t.Inside != nil {
			x.it.Sub = joinSub(t.Inside.Label(), t.Where())
		} else {
			x.it.Sub = t.Where()
		}
		list = append(list, x)
	}
	slices.SortStableFunc(list, func(a, b row) int { return a.rank - b.rank })
	var out []listItem
	for _, x := range list[:min(len(list), widgetRows)] {
		out = append(out, x.it)
	}
	return out, nil
}

const toolingOrderOpenSQL = `EXISTS (SELECT 1 FROM tooling_order_items oi WHERE oi.order_id = o.id AND oi.result = 'open')`

// loadListToolingOrders: laufende Schärfaufträge und Sendungen; Überfälliges und fehlende Ergebnisse zuerst.
func loadListToolingOrders(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permToolingView)
	if r == nil || err != nil || !h.hasPerm(r, permToolingView) {
		return nil, err
	}
	sight, err := h.toolingSight(r)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	list, err := h.toolingOrders(r, sight, toolingPlaces{lang: lang}, 0, toolingOrderOpenSQL)
	if err != nil {
		return nil, err
	}
	rank := func(o toolingOrderRow) int {
		switch {
		case o.Overdue():
			return 0
		case o.Missing():
			return 1
		}
		return 2
	}
	slices.SortStableFunc(list, func(a, b toolingOrderRow) int { return rank(a) - rank(b) })
	list = list[:min(len(list), widgetRows)]
	if err := h.toolingOrderTasks(r, list); err != nil { // leert die Frist, wo die Person die Aufgabe nicht sehen darf
		return nil, err
	}
	var out []listItem
	for _, o := range list {
		it := listItem{Icon: "ti-blade", Title: joinSub(o.Number, o.Kinds()), Sub: joinSub(tr(lang, "Schärfen intern"), o.TaskDue), URL: o.URL(), Badge: tr(lang, "in Arbeit"), BadgeClass: "b-blue"}
		if o.External {
			it.Icon, it.Sub, it.Badge = "ti-truck-delivery", joinSub(o.Partner, o.Expected()), tr(lang, "außer Haus")
		}
		if o.Overdue() {
			it.Badge, it.BadgeClass = tr(lang, "überfällig"), "b-red"
		} else if o.Missing() {
			it.Badge, it.BadgeClass = tr(lang, "Ergebnis fehlt"), "b-amber"
		}
		out = append(out, it)
	}
	return out, nil
}

// loadListToolingCosts: Sendungen der letzten zwölf Monate, zu denen Schärfkosten fehlen; die ältesten zuerst. Nur Werkzeuge, deren
// Kosten die Person eintragen darf (toolingCostSQL).
func loadListToolingCosts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permToolingView)
	if r == nil || err != nil || !h.hasPerm(r, permToolingView) {
		return nil, err
	}
	cond, args, err := h.toolingCostSQL(r, nil)
	if err != nil || cond == "" {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT o.id::text, o.number, COALESCE(bp.name, ''), COUNT(*)::int, MAX(e.happened_at)
		FROM tooling_orders o JOIN tooling_order_items x ON x.order_id = o.id JOIN tooling_items i ON i.id = x.item_id
		JOIN tooling_events e ON e.id = x.end_event_id LEFT JOIN business_partners bp ON bp.id = o.partner_id
		WHERE o.external AND x.result IN ('sharpened', 'blunt', 'retired') AND e.undone_at IS NULL AND e.cost IS NULL
			AND e.happened_at >= NOW() - INTERVAL '12 months' AND `+cond+`
		GROUP BY o.id, bp.name ORDER BY MAX(e.happened_at), o.number LIMIT `+strconv.Itoa(widgetRows), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lang := ctxLang(ctx)
	var out []listItem
	for rows.Next() {
		var id, number, partner string
		var n int
		var back time.Time
		if err := rows.Scan(&id, &number, &partner, &n, &back); err != nil {
			return nil, err
		}
		out = append(out, listItem{Icon: "ti-receipt", Title: joinSub(number, partner), Sub: joinSub(tr(lang, "zurück"), toolingAt(&back)), URL: toolingOrdersURL + "/" + id + "?kosten=1",
			Badge: countText(lang, n, "Betrag fehlt", "Beträge fehlen"), BadgeClass: "b-amber"})
	}
	return out, rows.Err()
}

// toolingChanges: die letzten Ein- und Ausbauten an sichtbaren Anlagen.
func (h *Handler) toolingChanges(ctx context.Context, uid, cond string, args ...any) ([]listItem, error) {
	r, all, places, err := h.toolingWidgetAll(ctx, uid)
	if r == nil || err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(places.infraPath))
	for id := range places.infraPath {
		ids = append(ids, id)
	}
	uses, err := h.toolingUsesBy(ctx, places, `COALESCE(u.ended_at, u.started_at) DESC, u.id DESC`, `u.infrastructure_id = ANY($1::uuid[]) AND u.parent_use_id IS NULL AND `+cond, widgetRows, append([]any{ids}, args...)...)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	h.toolingUsesShown(r, uses, toolingVisibleIDs(all), lang)
	var out []listItem
	for _, u := range uses {
		it := listItem{Icon: "ti-replace", Title: joinSub(u.Item, u.ItemName), Sub: joinSub(joinSub(u.Infra, u.Place), joinSub(u.Start, u.By)), URL: toolingPlacesURL + "/" + u.PlaceID,
			Badge: tr(lang, "im Einsatz"), BadgeClass: "b-blue"}
		if !u.Open {
			it.Sub = joinSub(joinSub(u.Infra, u.Place), joinSub(u.End, u.EndBy))
			if it.Badge, it.BadgeClass = tr(lang, "planmäßig"), "b-gray"; u.Unplanned {
				it.Badge, it.BadgeClass = u.Reason, "b-red"
			}
		}
		out = append(out, it)
	}
	return out, nil
}

func loadListToolingChanges(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	return h.toolingChanges(ctx, uid, `TRUE`)
}

func loadListToolingUnplanned(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	return h.toolingChanges(ctx, uid, `u.unplanned AND u.ended_at >= $2`, time.Now().AddDate(0, 0, -30))
}

// paletteTooling: Strg+K findet Werkzeuge über Nummer, eingravierte Nummer, Bezeichnung und Typ.
func (h *Handler) paletteTooling(r *http.Request, q, lang string) []paletteItem {
	if q = strings.TrimSpace(q); h.db == nil || h.rbac == nil || len([]rune(q)) < 2 || !h.hasPerm(r, permToolingView) {
		return nil
	}
	sight, err := h.toolingSight(r)
	if err != nil || sight.None() {
		return nil
	}
	out := append(h.paletteToolingParts(r, q, lang), h.paletteToolingOrders(r, q, lang, sight)...) // vor der Werkzeugabfrage: Offen hielte sie die Verbindung, die diese Suche braucht
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text, i.number, i.engraved_no, i.name FROM tooling_items i
		WHERE (i.name ILIKE $2 OR i.number ILIKE $2 OR i.engraved_no ILIKE $2 OR i.model_text ILIKE $2 OR i.serial_no ILIKE $2) AND `+toolingVisibleSQL("i", 1)+`
		ORDER BY (lower(i.number) = lower($3) OR lower(i.engraved_no) = lower($3)) DESC, i.status = 'retired', lower(i.name), i.number LIMIT 10`, sight.Arg(), likePattern(q), q)
	if err != nil {
		componentLog("werkzeuge").Warn().Err(err).Msg("strg+k werkzeuge")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, number, engraved, name string
		if rows.Scan(&id, &number, &engraved, &name) == nil {
			out = append(out, paletteItem{Kind: "record", Label: name, Href: toolingURL + "/" + id, Hint: joinSub(tr(lang, "Werkzeug")+" "+number, engraved)})
		}
	}
	return out
}

// paletteToolingParts: Kleinteile über Nummer und Bezeichnung.
func (h *Handler) paletteToolingParts(r *http.Request, q, lang string) (out []paletteItem) {
	seen, err := h.toolingPartsSeen(r)
	var list []toolingPartRow
	if err == nil {
		list, err = h.toolingPartRows(r.Context(), seen, `s.name ILIKE $2 OR s.part_number ILIKE $2`, likePattern(q))
	}
	if err != nil {
		componentLog("werkzeuge").Warn().Err(err).Msg("strg+k kleinteile")
	}
	for _, p := range list[:min(len(list), 5)] {
		out = append(out, paletteItem{Kind: "record", Label: p.Name, Href: p.URL(), Hint: tr(lang, "Kleinteil") + " " + p.Number})
	}
	return out
}

// paletteToolingOrders: Schärfaufträge und Sendungen über Nummer oder Sendungsnummer.
func (h *Handler) paletteToolingOrders(r *http.Request, q, lang string, sight stockScope) []paletteItem {
	rows, err := h.db.Query(r.Context(), `SELECT o.id::text, o.number, o.external, COALESCE(bp.name, '') FROM tooling_orders o LEFT JOIN business_partners bp ON bp.id = o.partner_id
		WHERE (o.number ILIKE $2 OR o.tracking_no ILIKE $2) AND EXISTS (SELECT 1 FROM tooling_order_items x JOIN tooling_items i ON i.id = x.item_id WHERE x.order_id = o.id AND `+toolingVisibleSQL("i", 1)+`)
		ORDER BY lower(o.number) = lower($3) DESC, o.created_at DESC LIMIT 5`, sight.Arg(), likePattern(q), q)
	if err != nil {
		componentLog("werkzeuge").Warn().Err(err).Msg("strg+k schärfaufträge")
		return nil
	}
	defer rows.Close()
	var out []paletteItem
	for rows.Next() {
		var id, number, partner string
		var external bool
		if rows.Scan(&id, &number, &external, &partner) == nil {
			kind := "Schärfauftrag"
			if external {
				kind = "Sendung"
			}
			out = append(out, paletteItem{Kind: "record", Label: number, Href: toolingOrdersURL + "/" + id, Hint: joinSub(tr(lang, kind), partner)})
		}
	}
	return out
}
