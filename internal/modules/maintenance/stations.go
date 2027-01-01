package maintenance

import "context"

// StationRound: ein offener Auftrag, der an einer der gefragten Anlagen eine Station hat.
type StationRound struct {
	InfraID  string   // Anlage (Bereich) des Auftrags, "" = ohne
	Stations []string // Anlagen aller Stationen in der Reihenfolge des Rundgangs
}

// activeTask: offene Aufträge (Kürzel t), die nicht archiviert sind.
const activeTask = `t.archived_at IS NULL AND t.status IN ('open', 'in_progress', 'pending')`

// StationRounds: offene Aufträge mit einer Station an einer der Anlagen. Sind die Punkte noch nicht angelegt (Ansehen
// legt nichts an), zählen die fälligen Stationen des Plans. Nur lesend.
func (r *Repository) StationRounds(ctx context.Context, infraIDs []string) (map[string]StationRound, error) {
	if len(infraIDs) == 0 {
		return nil, nil
	}
	home, err := r.textPairs(ctx, `SELECT t.id::text, COALESCE(t.infrastructure_id::text, '') FROM maintenance_tasks t WHERE `+activeTask+` AND (
		EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = t.id AND s.station_infra_id = ANY($1::uuid[]))
		OR (NOT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = t.id)
			AND EXISTS (SELECT 1 FROM maintenance_plan_checklists c WHERE c.plan_id = t.plan_id AND c.infrastructure_id = ANY($1::uuid[]))))`, infraIDs)
	if err != nil || len(home) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(home))
	for id := range home {
		ids = append(ids, id)
	}
	stations, err := r.stationOrder(ctx, ids)
	if err != nil {
		return nil, err
	}
	at := make(map[string]bool, len(infraIDs))
	for _, id := range infraIDs {
		at[id] = true
	}
	out := map[string]StationRound{}
	for id, infra := range home {
		list, built := stations[id]
		if !built {
			if list, err = r.plannedStations(ctx, id); err != nil {
				return nil, err
			}
		}
		for _, s := range list {
			if at[s] { // im Plan, aber diesmal nicht fällig: nicht dabei
				out[id] = StationRound{InfraID: infra, Stations: list}
				break
			}
		}
	}
	return out, nil
}

// plannedStations: Stationen eines Auftrags, wie sie beim ersten Speichern angelegt würden.
func (r *Repository) plannedStations(ctx context.Context, taskID string) ([]string, error) {
	steps, err := r.StepsView(ctx, taskID)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range steps {
		if s.StationInfraID != "" && !seen[s.StationInfraID] {
			seen[s.StationInfraID] = true
			out = append(out, s.StationInfraID)
		}
	}
	return out, nil
}

// WithChecklist: welche der Aufträge haben eine Checkliste (angelegte oder nach dem Plan fällige Punkte)?
func (r *Repository) WithChecklist(ctx context.Context, taskIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	kind, err := r.textPairs(ctx, `SELECT t.id::text, CASE WHEN EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = t.id) THEN 'steps' ELSE 'plan' END
		FROM maintenance_tasks t WHERE t.id = ANY($1::uuid[]) AND (EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = t.id)
			OR EXISTS (SELECT 1 FROM maintenance_plan_checklists c WHERE c.plan_id = t.plan_id))`, taskIDs)
	if err != nil {
		return nil, err
	}
	for id, k := range kind {
		if k == "plan" {
			steps, err := r.StepsView(ctx, id)
			if err != nil {
				return nil, err
			}
			if len(steps) == 0 {
				continue
			}
		}
		out[id] = true
	}
	return out, nil
}

// textPairs: zweispaltige Abfrage (Kennung, Wert) mit einer Liste von Kennungen als einzigem Wert.
func (r *Repository) textPairs(ctx context.Context, q string, ids []string) (map[string]string, error) {
	rows, err := r.db.Query(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
