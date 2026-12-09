package web

import (
	"net/http"
	"strings"
)

// paletteLab: Prüfaufträge, deren Nummer, Bezeichnung, Plan oder Charge q enthält – nur mit lab.view in
// der Abteilung der Anlage (labOrderVisibleSQL, wie die Liste). Scheitert die Abfrage, gibt es keine
// Treffer (fail-closed).
func (h *Handler) paletteLab(r *http.Request, q, lang string) []paletteItem {
	q = strings.TrimSpace(q)
	if h.db == nil || h.rbac == nil || len([]rune(q)) < 2 || !h.hasPerm(r, permLabView) {
		return nil
	}
	sight, err := h.labSight(r)
	if err != nil || sight.None() {
		return nil
	}
	args := []any{likePattern(q), sight.Arg(), q}
	lock, largs := sightLockCond(h.labLockScope(r), "o", len(args))
	if lock == "" {
		lock = "true"
	}
	args = append(args, largs...)
	rows, err := h.db.Query(r.Context(), `SELECT o.id::text, o.number, o.title, o.charge
		FROM lab_orders o
		WHERE (o.number ILIKE $1 OR o.title ILIKE $1 OR o.plan_name ILIKE $1 OR o.charge ILIKE $1)
		  AND `+labOrderVisibleSQL("o", 2)+` AND `+lock+`
		ORDER BY (lower(o.number) = lower($3)) DESC, o.created_at DESC
		LIMIT 10`, args...)
	if err != nil {
		componentLog("system").Warn().Err(err).Msg("strg+k prüfaufträge")
		return nil
	}
	defer rows.Close()
	var out []paletteItem
	for rows.Next() {
		var id, number, title, charge string
		if rows.Scan(&id, &number, &title, &charge) != nil {
			continue
		}
		hint := tr(lang, "Prüfauftrag") + " " + number
		if charge != "" {
			hint += " · " + charge
		}
		out = append(out, paletteItem{Kind: "record", Label: title, Href: "/lab/" + id, Hint: hint})
	}
	return out
}
