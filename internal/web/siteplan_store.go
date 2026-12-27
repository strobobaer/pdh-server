package web

// Lageplan-Auswahl (0.82.459, Entwurf 2026-12-27-lageplan-design.md): Ablage der Pläne und Flächen (Migration 532).
// Ein Plan ist ein Bild je Anlage ("" = Geländeplan), eine Fläche ein Vieleck in Anteilen des Bildes auf eine Anlage.

import (
	"context"
	"encoding/json"
)

type sitePlan struct {
	ID, Node string // Node "" = Geländeplan
	Width    int
	Height   int
	Rev      int
	Areas    []sitePlanArea
}

type sitePlanArea struct {
	Target string       `json:"target"`
	Points [][2]float64 `json:"points"`
}

const sitePlanCols = `p.id::text, COALESCE(p.infrastructure_id::text, ''), p.width, p.height, p.rev`

// loadSitePlans: alle Pläne samt Flächen, ohne die Bilder. Ungefiltert – die Sicht prüft der Aufrufer.
func (h *Handler) loadSitePlans(ctx context.Context) ([]*sitePlan, error) {
	rows, err := h.db.Query(ctx, `SELECT `+sitePlanCols+` FROM infra_plans p ORDER BY p.infrastructure_id NULLS FIRST`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*sitePlan
	byID := map[string]*sitePlan{}
	for rows.Next() {
		p := &sitePlan{}
		if err := rows.Scan(&p.ID, &p.Node, &p.Width, &p.Height, &p.Rev); err != nil {
			return nil, err
		}
		out = append(out, p)
		byID[p.ID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	areas, err := h.db.Query(ctx, `SELECT plan_id::text, target_id::text, points FROM infra_plan_areas ORDER BY plan_id, position, id`)
	if err != nil {
		return nil, err
	}
	defer areas.Close()
	for areas.Next() {
		var plan string
		var a sitePlanArea
		var raw []byte
		if err := areas.Scan(&plan, &a.Target, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &a.Points); err != nil {
			return nil, err
		}
		if p := byID[plan]; p != nil {
			p.Areas = append(p.Areas, a)
		}
	}
	return out, areas.Err()
}
