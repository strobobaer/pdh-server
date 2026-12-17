package readings

import "context"

// Welcher Wartungsplan einer Anlage einen Messwert abfragt (0.82.235):
//   - Ist der Messwert einem Plan zugeordnet (infra_measure_plans), gilt dieser. Ruht er, ist der Messwert
//     „pausiert“ – er wird nirgends sonst abgefragt, bis der Plan wieder läuft.
//   - Sonst fragt der älteste aktive Plan der Anlage. Gibt es nur ruhende Pläne: pausiert.
//   - Gibt es gar keinen Plan, ist der Messwert zurückgestellt.

// PlanOwner: wer einen Messwert abfragt.
type PlanOwner struct {
	PlanID   string // der abfragende (aktive) Plan; leer bei Pausiert/Zurückgestellt
	PlanName string
	Paused   bool // die Anlage hat Pläne, aber der zuständige ruht
	None     bool // die Anlage hat keinen Plan
}

// PlanOwners: Zuständigkeit je Messwert einer Anlage.
type PlanOwners struct {
	plans  []ownerPlan
	mapped map[string]string
}

type ownerPlan struct {
	id, name string
	active   bool
}

// LoadPlanOwners liest Pläne (eigene Anlage, bei Rundgängen als Station) und Zuordnungen der Anlage.
func LoadPlanOwners(ctx context.Context, q Querier, infraID string) (*PlanOwners, error) {
	o := &PlanOwners{mapped: map[string]string{}}
	rows, err := q.Query(ctx, `SELECT p.id::text, p.name, p.active FROM maintenance_plans p WHERE
			(NOT p.is_round AND p.infrastructure_id = $1::uuid)
			OR (p.is_round AND EXISTS (SELECT 1 FROM maintenance_plan_checklists pc WHERE pc.plan_id = p.id AND pc.infrastructure_id = $1::uuid))
		ORDER BY p.created_at, p.id`, infraID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p ownerPlan
		if err := rows.Scan(&p.id, &p.name, &p.active); err != nil {
			rows.Close()
			return nil, err
		}
		o.plans = append(o.plans, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	mr, err := q.Query(ctx, `SELECT field_id::text, plan_id::text FROM infra_measure_plans WHERE infrastructure_id = $1::uuid`, infraID)
	if err != nil {
		return nil, err
	}
	defer mr.Close()
	for mr.Next() {
		var f, p string
		if err := mr.Scan(&f, &p); err != nil {
			return nil, err
		}
		o.mapped[f] = p
	}
	return o, mr.Err()
}

// Of: Zuständigkeit für ein Feld.
func (o *PlanOwners) Of(fieldID string) PlanOwner {
	if len(o.plans) == 0 {
		return PlanOwner{None: true}
	}
	if m := o.mapped[fieldID]; m != "" {
		for _, p := range o.plans {
			if p.id == m {
				if p.active {
					return PlanOwner{PlanID: p.id, PlanName: p.name}
				}
				return PlanOwner{Paused: true, PlanName: p.name}
			}
		}
	}
	for _, p := range o.plans {
		if p.active {
			return PlanOwner{PlanID: p.id, PlanName: p.name}
		}
	}
	return PlanOwner{Paused: true, PlanName: o.plans[0].name}
}

// PlanCount: Pläne der Anlage (aktive und ruhende).
func (o *PlanOwners) PlanCount() int { return len(o.plans) }

// HasPlan: gehört der Plan zu dieser Anlage (eigene Anlage oder Station eines Rundgangs)?
func (o *PlanOwners) HasPlan(planID string) bool {
	for _, p := range o.plans {
		if p.id == planID {
			return true
		}
	}
	return false
}

// OldestActive: Kennung des ältesten aktiven Plans ("" ohne aktiven Plan).
func (o *PlanOwners) OldestActive() string {
	for _, p := range o.plans {
		if p.active {
			return p.id
		}
	}
	return ""
}

// Mapped: der Plan, dem der Messwert ausdrücklich zugeordnet ist ("" = Vorgabe).
func (o *PlanOwners) Mapped(fieldID string) string {
	m := o.mapped[fieldID]
	for _, p := range o.plans {
		if p.id == m {
			return m
		}
	}
	return ""
}
