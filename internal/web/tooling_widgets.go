package web

import (
	"context"
	"net/http"
	"slices"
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
		if (t.Status == tooling.Waiting || t.Status == tooling.Proposed) && len(out) < widgetRows {
			out = append(out, listItem{Icon: "ti-blade", Title: t.Number + " · " + t.Name, Sub: joinSub(t.Kind, t.StoragePath), URL: t.URL(),
				Badge: tr(lang, t.StateLabel()), BadgeClass: t.StateClass()})
		}
	}
	return out, err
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
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text, i.number, i.engraved_no, i.name FROM tooling_items i
		WHERE (i.name ILIKE $2 OR i.number ILIKE $2 OR i.engraved_no ILIKE $2 OR i.model_text ILIKE $2 OR i.serial_no ILIKE $2) AND `+toolingVisibleSQL("i", 1)+`
		ORDER BY (lower(i.number) = lower($3) OR lower(i.engraved_no) = lower($3)) DESC, i.status = 'retired', lower(i.name), i.number LIMIT 10`, sight.Arg(), likePattern(q), q)
	if err != nil {
		componentLog("werkzeuge").Warn().Err(err).Msg("strg+k werkzeuge")
		return nil
	}
	defer rows.Close()
	var out []paletteItem
	for rows.Next() {
		var id, number, engraved, name string
		if rows.Scan(&id, &number, &engraved, &name) == nil {
			out = append(out, paletteItem{Kind: "record", Label: name, Href: toolingURL + "/" + id, Hint: joinSub(tr(lang, "Werkzeug")+" "+number, engraved)})
		}
	}
	return out
}
