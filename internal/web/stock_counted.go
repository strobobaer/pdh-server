package web

// „Zuletzt gezählt“ (Inventur-Nachweis, Z6/FE-32): beim Teil aus spare_part_stock
// (beim Buchen der Inventur gesetzt, beim Storno neu berechnet), beim Lagerort aus den
// Orten der gebuchten Inventuren – so zählen auch leere Plätze ohne Teil.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// lastCountedText: „03.12.2026 (INV-2026-0007)“; ohne Zählung „noch nie gezählt“.
func lastCountedText(lang string, at time.Time, number string) string {
	if at.IsZero() {
		return tr(lang, "noch nie gezählt")
	}
	s := at.Local().Format("02.01.2006")
	if number != "" {
		s += " (" + number + ")"
	}
	return s
}

// partsLastCounted: je Teil die jüngste Zählung an einem sichtbaren Lagerort. Jedes
// angefragte Teil steht im Ergebnis; ein Fehler liefert "" (nicht „nie gezählt“).
func (h *Handler) partsLastCounted(ctx context.Context, lang string, sc stockScope, ids []string) map[string]string {
	out := map[string]string{}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT ON (st.part_id) st.part_id::text, st.last_counted_at, COALESCE(s.number, '')
		FROM spare_part_stock st LEFT JOIN inventory_sessions s ON s.id = st.last_counted_session_id
		WHERE st.part_id = ANY($1::uuid[]) AND st.last_counted_at IS NOT NULL
		  AND `+stockNodeColVisibleSQL("st.storage_node_id", 2)+`
		ORDER BY st.part_id, st.last_counted_at DESC`, ids, sc.Arg())
	if err != nil {
		componentLog("lager").Warn().Err(err).Msg("zuletzt gezählt je teil")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, number string
		var at time.Time
		if rows.Scan(&id, &at, &number) == nil {
			out[id] = lastCountedText(lang, at, number)
		}
	}
	if err := rows.Err(); err != nil {
		componentLog("lager").Warn().Err(err).Msg("zuletzt gezählt je teil")
		return map[string]string{}
	}
	for _, id := range ids {
		if out[id] == "" {
			out[id] = lastCountedText(lang, time.Time{}, "")
		}
	}
	return out
}

// nodeLastCounted: jüngste gebuchte Inventur, zu deren Bereich der Lagerort gehörte
// ("" bei einem Fehler).
func (h *Handler) nodeLastCounted(ctx context.Context, lang, nodeID string) string {
	if h.db == nil {
		return ""
	}
	var at time.Time
	var number string
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(s.booked_at, s.created_at), COALESCE(s.number, '')
		FROM inventory_session_nodes n JOIN inventory_sessions s ON s.id = n.session_id
		WHERE n.node_id = $1::uuid AND s.status::text = 'booked'
		ORDER BY 1 DESC LIMIT 1`, nodeID).Scan(&at, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		return lastCountedText(lang, time.Time{}, "")
	}
	if err != nil {
		componentLog("lager").Warn().Err(err).Msg("zuletzt gezählt je lagerort")
		return ""
	}
	return lastCountedText(lang, at, number)
}
