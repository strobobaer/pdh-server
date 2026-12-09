package web

import (
	"net/http"
	"strings"
)

// paletteGauges: Messmittel, deren Nummer, Bezeichnung oder Seriennummer q enthält – nur mit
// gauges.view in einer Abteilung des Messmittels (gaugeVisibleSQL, wie die Liste). Scheitert die
// Abfrage, gibt es keine Treffer (fail-closed).
func (h *Handler) paletteGauges(r *http.Request, q, lang string) []paletteItem {
	q = strings.TrimSpace(q)
	if h.db == nil || h.rbac == nil || len([]rune(q)) < 2 || !h.hasPerm(r, permGaugesView) {
		return nil
	}
	sight, err := h.gaugeSight(r)
	if err != nil || sight.None() {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT g.id::text, g.number, g.name, g.serial_no
		FROM gauges g
		WHERE g.hidden_at IS NULL AND g.active AND (g.name ILIKE $1 OR g.number ILIKE $1 OR g.serial_no ILIKE $1)
		  AND `+gaugeVisibleSQL("g", 2)+`
		ORDER BY (lower(g.number) = lower($3)) DESC, lower(g.name), g.number
		LIMIT `+"10", likePattern(q), sight.Arg(), q)
	if err != nil {
		componentLog("system").Warn().Err(err).Msg("strg+k messmittel")
		return nil
	}
	defer rows.Close()
	var out []paletteItem
	for rows.Next() {
		var id, number, name, serial string
		if rows.Scan(&id, &number, &name, &serial) != nil {
			continue
		}
		hint := tr(lang, "Messmittel") + " " + number
		if serial != "" {
			hint += " · " + serial
		}
		out = append(out, paletteItem{Kind: "record", Label: name, Href: "/gauges/" + id, Hint: hint})
	}
	return out
}
