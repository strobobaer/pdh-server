package maintenance

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
)

// Messwerte je Plan (0.82.236): Hat eine Anlage mehr als einen Plan, wählt jeder Plan (ab dem zweiten), welche
// Messwerte er abfragt. Ein Messwert gehört immer zu genau einem Plan (Tabelle infra_measure_plans, sonst der
// älteste aktive Plan). Die Regel selbst steht in readings.PlanOwners.

// MeasureChoice: ein Messwert im Feld „Stamm-Checkpunkte aufnehmen“.
type MeasureChoice struct {
	FieldID string `json:"field_id"`
	Name    string `json:"name"`
	Unit    string `json:"unit"`
	Cycle   string `json:"cycle"`
	Mine    bool   `json:"mine"`            // dieser Plan fragt ihn ab
	Other   string `json:"other,omitempty"` // sonst: Name des Plans, der ihn abfragt („ruht“ wird vom Aufrufer ergänzt)
	Paused  bool   `json:"paused,omitempty"`
}

// MeasureChoices: Angebot im Plan-Editor.
type MeasureChoices struct {
	Show     bool            `json:"show"`     // die Anlage hat mehr als einen Plan
	Editable bool            `json:"editable"` // nicht der älteste aktive Plan (der behält, was nicht umgehängt wurde)
	Items    []MeasureChoice `json:"items"`
}

// PlanMeasureChoices: Messwerte der Anlage des Plans mit der Zuständigkeit. Rundgänge (Stationen) haben kein Feld.
func (r *Repository) PlanMeasureChoices(ctx context.Context, planID string) (*MeasureChoices, error) {
	out := &MeasureChoices{Items: []MeasureChoice{}}
	var infra string
	var round bool
	err := r.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text,''), is_round FROM maintenance_plans WHERE id = $1::uuid`, planID).Scan(&infra, &round)
	if errors.Is(err, pgx.ErrNoRows) || round || infra == "" {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	owners, err := readings.LoadPlanOwners(ctx, r.db, infra)
	if err != nil {
		return nil, err
	}
	if owners.PlanCount() < 2 {
		return out, nil
	}
	out.Show = true
	out.Editable = owners.OldestActive() != planID
	cfgs, err := readings.Configs(ctx, r.db, infra, false)
	if err != nil {
		return nil, err
	}
	for _, c := range cfgs {
		if !c.Active || c.CycleType == readings.CycleEvent {
			continue
		}
		o := owners.Of(c.FieldID)
		ch := MeasureChoice{FieldID: c.FieldID, Name: c.Name, Unit: c.Unit, Cycle: c.CycleLabel(), Paused: o.Paused}
		switch {
		case owners.Mapped(c.FieldID) == planID, o.PlanID == planID:
			ch.Mine = true
		default:
			ch.Other = o.PlanName
		}
		out.Items = append(out.Items, ch)
	}
	return out, nil
}

// setPlanMeasuresTx: die angehakten Messwerte gehören diesem Plan (aus anderen Plänen herausgenommen), abgehakte,
// die ihm zugeordnet waren, fallen auf die Vorgabe (ältester aktiver Plan) zurück. Unter lockPlan des Plans.
func setPlanMeasuresTx(ctx context.Context, tx pgx.Tx, planID, infraID string, fields []string) error {
	var round bool
	var planInfra string
	if err := tx.QueryRow(ctx, `SELECT is_round, COALESCE(infrastructure_id::text,'') FROM maintenance_plans WHERE id = $1::uuid`, planID).Scan(&round, &planInfra); err != nil {
		return err
	}
	if round || planInfra == "" {
		return nil
	}
	cfgs, err := readings.Configs(ctx, tx, planInfra, false)
	if err != nil {
		return err
	}
	valid := map[string]bool{}
	for _, c := range cfgs {
		valid[c.FieldID] = true
	}
	want := map[string]bool{}
	for _, f := range fields {
		if !valid[f] {
			return inputErr("Der Messwert gehört nicht zu dieser Anlage.")
		}
		want[f] = true
	}
	for f := range want {
		if _, err := tx.Exec(ctx, `INSERT INTO infra_measure_plans (infrastructure_id, field_id, plan_id) VALUES ($1::uuid, $2::uuid, $3::uuid)
			ON CONFLICT (infrastructure_id, field_id) DO UPDATE SET plan_id = EXCLUDED.plan_id`, planInfra, f, planID); err != nil {
			return err
		}
	}
	keep := make([]string, 0, len(want))
	for f := range want {
		keep = append(keep, f)
	}
	_, err = tx.Exec(ctx, `DELETE FROM infra_measure_plans WHERE infrastructure_id = $1::uuid AND plan_id = $2::uuid AND NOT (field_id = ANY($3::uuid[]))`,
		planInfra, planID, keep)
	return err
}
