package maintenance

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// TaskLockPrefix: Vorsatz der Sperre je Wartungsauftrag (neben timecheck.LockPrefix "zeit:").
const TaskLockPrefix = "wartung:"

// LockTask sperrt den Auftrag bis zum Ende der Transaktion – auf beiden Servern (Datenbank, nicht Prozess).
// Reihenfolge überall: erst diese Sperre, dann (falls nötig) die Person, dann Zeilen.
func LockTask(ctx context.Context, tx pgx.Tx, taskID string) error {
	// ::uuid::text: dieselbe Kennung in anderer Schreibweise ergibt dieselbe Sperre
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text || $2::uuid::text, 0))`, TaskLockPrefix, taskID)
	return err
}

// rowsQuerier: Pool oder Transaktion (mehrzeilige Abfragen).
type rowsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// untouchedStep: Bedingung „Punkt s ist unberührt“ (kein Wert, kein Haken, kein Foto) für DELETE-Anweisungen.
const untouchedStep = `AND NOT s.done AND s.value = ''
		  AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type = '` + RefChecklistResultImage + `' AND a.ref_id = s.id)`

// stepsTouchedTx: am Auftrag wurde schon etwas erfasst (Wert, Haken oder Foto) – gelesen in der Transaktion.
func stepsTouchedTx(ctx context.Context, tx pgx.Tx, taskID string) (bool, error) {
	var touched bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id=$1::uuid
			AND (s.done OR s.value <> '' OR EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type=$2 AND a.ref_id=s.id)))`,
		taskID, RefChecklistResultImage).Scan(&touched)
	return touched, err
}

// EnsureStepsTx gleicht die Punkte eines offenen Plan-Auftrags mit dem Plan ab (unter LockTask):
// fehlende dazu, entfallene unberührte weg, vorhandene behalten Kennung und Werte. Ist schon etwas
// erfasst (Wert, Haken, Foto), bleibt die Liste wie sie ist. Zusatz-Checklisten (plan_checklist_id NULL)
// bleiben unberührt. Ohne Plan oder abgeschlossen: nichts.
//
// Der Aufrufer hält LockTask in tx. Der Abgleich ändert weder version noch updated_by – er ist kein
// Speichern eines Werts.
func (r *Repository) EnsureStepsTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	var planID *string
	var due time.Time
	var status string
	// FOR KEY SHARE: ein gleichzeitiges Löschen des Auftrags wartet, bis der Abgleich fertig ist
	// (sonst könnte es die eben geänderten Punkte sperren, während der Abgleich auf den Auftrag wartet)
	if err := tx.QueryRow(ctx, `SELECT plan_id::text, due_date, status::text FROM maintenance_tasks WHERE id=$1::uuid FOR KEY SHARE`, taskID).
		Scan(&planID, &due, &status); err != nil {
		return err
	}
	if planID == nil || status == string(TaskDone) || status == string(TaskSkipped) {
		return nil
	}
	touched, err := stepsTouchedTx(ctx, tx, taskID)
	if err != nil || touched {
		return err
	}
	lists, err := dueChecklists(ctx, tx, *planID, due)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(lists))
	for _, c := range lists {
		ids = append(ids, c.ID)
	}
	// entfallen: Checkliste nicht mehr fällig/nicht mehr am Plan, oder Punkt aus der Vorlage entfernt.
	// Nur unberührte: Speichert jemand gerade (ohne diese Sperre) Wert oder Haken, prüft PostgreSQL
	// die Bedingung an der neuen Fassung der Zeile erneut – der Wert bleibt.
	if _, err := tx.Exec(ctx, `DELETE FROM maintenance_task_steps s
		WHERE s.task_id = $1::uuid AND s.plan_checklist_id IS NOT NULL `+untouchedStep+`
		  AND NOT EXISTS (SELECT 1 FROM maintenance_plan_checklists pc
				JOIN maintenance_checklist_template_items i ON i.template_id = pc.template_id AND i.active
				WHERE pc.id = s.plan_checklist_id AND pc.id = ANY($2::uuid[]) AND i.id = s.template_item_id)`,
		taskID, ids); err != nil {
		return err
	}
	for k, c := range lists {
		// jede Checkliste in ihrem eigenen Tausenderblock (Reihenfolge wie am Plan);
		// Rundgang: jede Station merkt sich ihre Anlage (Name als Momentaufnahme).
		// Vorhandene Punkte behalten Kennung und Werte, nur Beschriftung und Reihenfolge folgen dem Plan.
		if _, err := tx.Exec(ctx, `INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id,
				checklist_name, station_infra_id, station_name, sort_order, label, description, item_type, required, unit,
				target_value, min_value, max_value)
			SELECT $1::uuid, $2::uuid, t.id, i.id, t.name, $5::uuid, $6, $3 + ROW_NUMBER() OVER (ORDER BY i.sort_order, i.label),
				i.label, i.description, CASE WHEN i.item_type IN ('checkbox','number','text') THEN i.item_type ELSE 'checkbox' END,
				i.required, i.unit, i.target_value, i.min_value, i.max_value
			FROM maintenance_checklist_template_items i JOIN maintenance_checklist_templates t ON t.id = i.template_id
			WHERE i.template_id = $4::uuid AND i.active
			ON CONFLICT (task_id, plan_checklist_id, template_item_id)
				WHERE plan_checklist_id IS NOT NULL AND template_item_id IS NOT NULL
			DO UPDATE SET sort_order = EXCLUDED.sort_order, label = EXCLUDED.label, description = EXCLUDED.description,
				item_type = EXCLUDED.item_type, required = EXCLUDED.required, unit = EXCLUDED.unit,
				target_value = EXCLUDED.target_value, min_value = EXCLUDED.min_value, max_value = EXCLUDED.max_value,
				checklist_name = EXCLUDED.checklist_name, station_infra_id = EXCLUDED.station_infra_id,
				station_name = EXCLUDED.station_name
			WHERE NOT maintenance_task_steps.done AND maintenance_task_steps.value = ''
			  AND (maintenance_task_steps.sort_order, maintenance_task_steps.label, maintenance_task_steps.description,
				   maintenance_task_steps.item_type, maintenance_task_steps.required, maintenance_task_steps.unit,
				   maintenance_task_steps.target_value, maintenance_task_steps.min_value, maintenance_task_steps.max_value,
				   maintenance_task_steps.checklist_name, maintenance_task_steps.station_infra_id, maintenance_task_steps.station_name)
				IS DISTINCT FROM
				  (EXCLUDED.sort_order, EXCLUDED.label, EXCLUDED.description, EXCLUDED.item_type, EXCLUDED.required, EXCLUDED.unit,
				   EXCLUDED.target_value, EXCLUDED.min_value, EXCLUDED.max_value,
				   EXCLUDED.checklist_name, EXCLUDED.station_infra_id, EXCLUDED.station_name)`,
			taskID, c.ID, (k+1)*1000, c.TemplateID, nullID(&c.InfrastructureID), c.InfraName); err != nil {
			return err
		}
	}
	// Zusatz-Checklisten stehen hinter den Plan-Checklisten: Kommt am Plan eine Checkliste dazu,
	// rücken sie blockweise nach hinten (Reihenfolge untereinander bleibt).
	_, err = tx.Exec(ctx, `WITH z AS (SELECT (MIN(sort_order) / 1000) * 1000 AS b FROM maintenance_task_steps
			WHERE task_id = $1::uuid AND plan_checklist_id IS NULL)
		UPDATE maintenance_task_steps s SET sort_order = s.sort_order + ($2 - z.b)
		FROM z WHERE s.task_id = $1::uuid AND s.plan_checklist_id IS NULL AND z.b < $2`,
		taskID, (len(lists)+1)*1000)
	return err
}

// EnsureSteps: eigene Transaktion mit LockTask + EnsureStepsTx.
func (r *Repository) EnsureSteps(ctx context.Context, taskID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := LockTask(ctx, tx, taskID); err != nil {
		return err
	}
	if err := r.EnsureStepsTx(ctx, tx, taskID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
