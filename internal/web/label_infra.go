package web

// Feld „Anlage (Zugehörigkeit)“: die im Teilestamm eingetragene Anlage mit ganzem Pfad.

import (
	"context"
	"net/http"
	"strings"
)

// labelInfraPaths: Teil-ID -> Pfad der zugehörigen Anlage. Anlagen im Bau, die die Person nicht
// sehen darf, und ausgeblendete Anlagen bleiben weg.
func (h *Handler) labelInfraPaths(ctx context.Context, r *http.Request, partIDs []string) map[string]string {
	out := map[string]string{}
	if len(partIDs) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT sp.id::text, i.id::text, `+assetPathExpr("i.id")+`
		FROM spare_parts sp JOIN infrastructure i ON i.id = sp.infrastructure_id AND i.hidden_at IS NULL
		WHERE sp.id = ANY($1::uuid[])`, partIDs)
	if err != nil {
		componentLog("etiketten").Warn().Err(err).Msg("anlagen der teile")
		return out
	}
	defer rows.Close()
	sight := h.constructionSight(r)
	for rows.Next() {
		var part, infra, path string
		if rows.Scan(&part, &infra, &path) != nil {
			continue
		}
		if sight.Active() && sight.Locked(strings.ToLower(infra)) {
			continue
		}
		out[part] = path
	}
	return out
}

// fillLabelInfra trägt die Anlage in die Ersatzteil-Etiketten ein.
func (h *Handler) fillLabelInfra(r *http.Request, items []labelItem) {
	var ids []string
	for _, it := range items {
		if !it.Asset && it.PartID != "" {
			ids = append(ids, it.PartID)
		}
	}
	paths := h.labelInfraPaths(r.Context(), r, ids)
	for i := range items {
		if !items[i].Asset {
			items[i].Infra = paths[items[i].PartID]
		}
	}
}
