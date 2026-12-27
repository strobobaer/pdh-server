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

// loadSitePlans: alle Pläne samt Flächen, ohne die Bilder – in einer Anweisung, damit Stand und Flächen
// zusammenpassen. Ungefiltert – die Sicht prüft der Aufrufer.
func (h *Handler) loadSitePlans(ctx context.Context) ([]*sitePlan, error) {
	rows, err := h.db.Query(ctx, `SELECT p.id::text, COALESCE(p.infrastructure_id::text, ''), p.width, p.height, p.rev,
			COALESCE(a.target_id::text, ''), a.points
		FROM infra_plans p LEFT JOIN infra_plan_areas a ON a.plan_id = p.id
		ORDER BY p.infrastructure_id NULLS FIRST, p.id, a.position, a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*sitePlan
	var p *sitePlan
	for rows.Next() {
		var x sitePlan
		var a sitePlanArea
		var raw []byte
		if err := rows.Scan(&x.ID, &x.Node, &x.Width, &x.Height, &x.Rev, &a.Target, &raw); err != nil {
			return nil, err
		}
		if p == nil || p.ID != x.ID {
			c := x
			p = &c
			out = append(out, p)
		}
		if a.Target == "" {
			continue
		}
		if err := json.Unmarshal(raw, &a.Points); err != nil {
			return nil, err
		}
		p.Areas = append(p.Areas, a)
	}
	return out, rows.Err()
}
