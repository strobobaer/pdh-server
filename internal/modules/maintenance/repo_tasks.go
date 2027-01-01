package maintenance

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"

	"pdh/internal/core/urgency"
	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

const taskSelect = `
	SELECT mt.id::text, mt.number, mt.plan_id::text, mt.title, COALESCE(mt.description,''), mt.type, mt.infrastructure_id::text,
	       mt.priority, mt.status, mt.assigned_to::text, mt.responsible_to::text, mt.assigned_group_id::text,
	       mt.due_date, mt.started_at, mt.completed_at, mt.duration_min, COALESCE(mt.notes,''),
	       mt.created_by::text, mt.created_at, mt.cost_center_id::text,
	       mt.planned_for, mt.upcoming_from, mt.due_manual, mt.staff_manual,
	       COALESCE(i.name,''), COALESCE(u.first_name||' '||u.last_name,''), COALESCE(ru.first_name||' '||ru.last_name,''),
	       COALESCE(g.name,''), COALESCE(mp.name,''), COALESCE(cc.number,''), COALESCE(cc.name,''),
	       (SELECT GREATEST(count(*) - 1, 0) FROM record_assignees ra WHERE ra.ref_type = 'maintenance_task' AND ra.ref_id = mt.id)
	FROM maintenance_tasks mt
	LEFT JOIN infrastructure i ON i.id = mt.infrastructure_id
	LEFT JOIN users u ON u.id = mt.assigned_to
	LEFT JOIN users ru ON ru.id = mt.responsible_to
	LEFT JOIN user_groups g ON g.id = mt.assigned_group_id
	LEFT JOIN maintenance_plans mp ON mp.id = mt.plan_id
	LEFT JOIN cost_centers cc ON cc.id = mt.cost_center_id`

func scanTask(row interface{ Scan(...interface{}) error }) (*MaintenanceTask, error) {
	t := &MaintenanceTask{}
	err := row.Scan(&t.ID, &t.Number, &t.PlanID, &t.Title, &t.Description, &t.Type, &t.InfrastructureID,
		&t.Priority, &t.Status, &t.AssignedTo, &t.ResponsibleTo, &t.AssignedGroupID,
		&t.DueDate, &t.StartedAt, &t.CompletedAt, &t.DurationMin, &t.Notes,
		&t.CreatedBy, &t.CreatedAt, &t.CostCenterID,
		&t.PlannedFor, &t.UpcomingFrom, &t.DueManual, &t.StaffManual,
		&t.InfraName, &t.AssigneeName, &t.ResponsibleName, &t.GroupName, &t.PlanName,
		&t.CostCenterNumber, &t.CostCenterName, &t.AssigneeMore)
	return t, err
}

// TaskFilter: Auswahl fuer ListTasks (leere Felder = alle).
type TaskFilter struct {
	Status   TaskStatus // einzelner Status
	Open     bool       // offen + in Arbeit + wartet
	Closed   bool       // erledigt + uebersprungen
	InfraID  string
	PlanID   string
	DueUntil *time.Time // Faelligkeit bis einschliesslich (Tag)
	Limit    int
}

func (r *Repository) queryTasks(ctx context.Context, f TaskFilter, order string) ([]*MaintenanceTask, error) {
	var where []string
	args := []interface{}{}
	add := func(cond string, v interface{}) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+itoa(len(args))))
	}
	if f.Status != "" {
		add("mt.status::text = ?", string(f.Status))
	}
	if f.Open {
		where = append(where, "mt.status IN ('open','in_progress','pending')")
	}
	if f.Closed {
		where = append(where, "mt.status IN ('done','skipped')")
	}
	if f.InfraID != "" {
		add("mt.infrastructure_id::text = ?", f.InfraID)
	}
	if f.PlanID != "" {
		add("mt.plan_id::text = ?", f.PlanID)
	}
	if f.DueUntil != nil {
		add("pdh_local_day(mt.due_date) <= ?::date", dayStart(*f.DueUntil))
	}
	q := taskSelect
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY " + order
	if f.Limit > 0 {
		q += " LIMIT " + itoa(f.Limit)
	}
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MaintenanceTask
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// taskUrgencyOrder: Dringlichkeit (internal/core/urgency) – hoch/kritisch zuerst, dann Faelligkeit.
var taskUrgencyOrder = urgency.OrderBy("mt.priority", "mt.due_date", "mt.created_at", "mt.id")

// ListTasks: Auftraege nach Status/Anlage (Dringlichkeit: hoch zuerst, dann Faelligkeit).
func (r *Repository) ListTasks(ctx context.Context, status TaskStatus, infraID string) ([]*MaintenanceTask, error) {
	return r.queryTasks(ctx, TaskFilter{Status: status, InfraID: infraID}, taskUrgencyOrder)
}

// FindTasks: Auftraege nach Filter, sortiert nach Dringlichkeit (erledigte: neueste zuerst).
func (r *Repository) FindTasks(ctx context.Context, f TaskFilter) ([]*MaintenanceTask, error) {
	order := taskUrgencyOrder
	if f.Closed {
		order = "COALESCE(mt.completed_at, mt.due_date) DESC"
	}
	return r.queryTasks(ctx, f, order)
}

func (r *Repository) GetTaskByID(ctx context.Context, id string) (*MaintenanceTask, error) {
	t, err := scanTask(r.db.QueryRow(ctx, taskSelect+` WHERE mt.id = $1::uuid`, id))
	if err != nil {
		return t, err
	}
	m, err := assignees.Load(ctx, r.db, assignees.Maintenance, []string{t.ID})
	t.Assignees = m[t.ID]
	return t, err
}

// GetDueToday: offene Auftraege, die bis uebermorgen faellig sind.
func (r *Repository) GetDueToday(ctx context.Context) ([]*MaintenanceTask, error) {
	until := time.Now().AddDate(0, 0, 2)
	return r.queryTasks(ctx, TaskFilter{Open: true, DueUntil: &until}, taskUrgencyOrder)
}

// CreateTask: Auftrag anlegen (Verantwortliche/Gruppe vom Plan, falls vorhanden).
func (r *Repository) CreateTask(ctx context.Context, t *MaintenanceTask) error {
	if err := r.createTaskRow(ctx, t); err != nil {
		return err
	}
	if t.PlanID == nil || *t.PlanID == "" {
		return nil
	}
	// Auftrag zu einem Plan von Hand: „anstehend ab“ aus dem Vorlauf; ein geplanter Termin am selben Tag wird damit erledigt
	var lead *int
	_ = r.db.QueryRow(ctx, `SELECT lead_workdays FROM maintenance_plans WHERE id = $1::uuid`, *t.PlanID).Scan(&lead)
	due := dayStart(t.DueDate)
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockPlan(ctx, tx, *t.PlanID); err != nil {
		return err
	}
	var visitID string
	var calc time.Time
	if tx.QueryRow(ctx, `SELECT id::text, calc_day FROM maintenance_visits WHERE plan_id = $1::uuid AND state = 'planned' AND day = $2::date
		ORDER BY calc_day LIMIT 1`, *t.PlanID, due.Format("2006-01-02")).Scan(&visitID, &calc) == nil {
		if _, err := tx.Exec(ctx, `UPDATE maintenance_visits SET state = 'ordered', task_id = $2::uuid, updated_at = NOW() WHERE id = $1::uuid`, visitID, t.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET planned_for = $2::date WHERE id = $1::uuid`, t.ID, civil(calc).Format("2006-01-02")); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET upcoming_from = $2::date WHERE id = $1::uuid`, t.ID, r.OrderDay(ctx, due, lead).Format("2006-01-02")); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) createTaskRow(ctx context.Context, t *MaintenanceTask) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
		INSERT INTO maintenance_tasks
		  (plan_id, title, description, type, infrastructure_id, priority, status, assigned_to, due_date, created_by, cost_center_id,
		   responsible_to, assigned_group_id)
		VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6, 'open', $7::uuid, $8, $9::uuid, $10::uuid,
		        (SELECT mp.responsible_to FROM maintenance_plans mp WHERE mp.id = $1::uuid),
		        (SELECT mp.assigned_group_id FROM maintenance_plans mp WHERE mp.id = $1::uuid))
		RETURNING id::text, number, status, created_at`,
			t.PlanID, t.Title, t.Description, t.Type, t.InfrastructureID, t.Priority, nullID(t.AssignedTo), t.DueDate, t.CreatedBy,
			nullID(t.CostCenterID)).Scan(&t.ID, &t.Number, &t.Status, &t.CreatedAt); err != nil {
			return err
		}
		if len(t.assigneeIDs) > 1 {
			if _, err := assignees.Set(ctx, tx, assignees.Maintenance, t.ID, t.assigneeIDs, validUserID(t.CreatedBy)); err != nil {
				return assigneeErr(err)
			}
		}
		return duedate.Remember(ctx, tx, duedate.Maintenance, t.ID, t.due, validUserID(t.CreatedBy))
	})
}

// UpdateTask: Titel, Beschreibung, Anlage, Prioritaet, Termin, Bemerkung, Kostenstelle.
// Ein Wartungsauftrag hat immer eine Anlage (wie beim Anlegen): eine leere
// Anlage laesst die bisherige stehen. Die Kostenstelle aendert sich nur, wenn
// CostCenterID gesetzt ist (nil = Feld nicht gesendet, behalten; "" = leeren).
// Termin und Merker der Handeingabe (SetDue) in einer Transaktion.
func (r *Repository) UpdateTask(ctx context.Context, id string, in *UpdateTaskInput) error {
	var due *time.Time
	if d, err := time.ParseInLocation("2006-01-02", in.DueDate, time.Local); err == nil && !in.due.Same() {
		due = &d
	}
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var changed bool
		err := tx.QueryRow(ctx, `WITH old AS (SELECT pdh_local_day(due_date) AS d FROM maintenance_tasks WHERE id=$1::uuid)
		UPDATE maintenance_tasks SET title=$2, description=$3,
			infrastructure_id=COALESCE(NULLIF($4,'')::uuid, infrastructure_id), priority=$5, due_date=COALESCE($6, due_date),
			notes=$7, cost_center_id=CASE WHEN $8::boolean THEN $9::uuid ELSE cost_center_id END, updated_at=NOW()
		WHERE id=$1::uuid RETURNING pdh_local_day(due_date) IS DISTINCT FROM (SELECT d FROM old)`,
			id, in.Title, in.Description, strings.TrimSpace(in.InfrastructureID), in.Priority, due, in.Notes,
			in.CostCenterID != nil, nullID(in.CostCenterID)).Scan(&changed)
		if err != nil {
			return ignoreNoRows(err)
		}
		if changed {
			if err := r.AfterDueChangeTx(ctx, tx, id); err != nil {
				return err
			}
		}
		return duedate.Remember(ctx, tx, duedate.Maintenance, id, in.due, in.dueBy)
	})
}

// UpdateDueDate setzt ausschliesslich den Termin (z. B. per Ziehen im Zeitstrahl).
func (r *Repository) UpdateDueDate(ctx context.Context, id string, due time.Time) error {
	return r.updateDueDate(ctx, id, due, duedate.HandResult{}, "")
}

func (r *Repository) updateDueDate(ctx context.Context, id string, due time.Time, check duedate.HandResult, userID string) error {
	if check.Same() {
		return nil
	}
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET due_date=$2, updated_at=NOW() WHERE id=$1::uuid`, id, due); err != nil {
			return err
		}
		if err := r.AfterDueChangeTx(ctx, tx, id); err != nil {
			return err
		}
		return duedate.Remember(ctx, tx, duedate.Maintenance, id, check, userID)
	})
}

// AfterDueChange: Die Fälligkeit wurde von Hand geändert – merken (eine
// Planänderung überschreibt sie dann nicht mehr) und „anstehend ab“ aus dem
// Vorlauf des Plans neu setzen (ohne Plan: ab Fälligkeit).
func (r *Repository) AfterDueChange(ctx context.Context, taskID string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error { return r.AfterDueChangeTx(ctx, tx, taskID) })
}

// AfterDueChangeTx: wie AfterDueChange in der Transaktion, die das Datum schreibt.
func (r *Repository) AfterDueChangeTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	var due time.Time
	var hasPlan bool
	var lead *int
	err := tx.QueryRow(ctx, `SELECT mt.due_date, mt.plan_id IS NOT NULL, mp.lead_workdays
		FROM maintenance_tasks mt LEFT JOIN maintenance_plans mp ON mp.id = mt.plan_id WHERE mt.id = $1::uuid`, taskID).Scan(&due, &hasPlan, &lead)
	if err != nil {
		return ignoreNoRows(err)
	}
	var upFrom *time.Time
	if hasPlan {
		d, err := orderDayQ(ctx, tx, due.Local(), lead)
		if err != nil {
			return err
		}
		upFrom = &d
	}
	_, err = tx.Exec(ctx, `UPDATE maintenance_tasks SET due_manual = true, upcoming_from = $2::date WHERE id = $1::uuid`, taskID, upFrom)
	return err
}

// ignoreNoRows: kein Datensatz ist hier kein Fehler (wie Exec ohne Treffer).
func ignoreNoRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}

// SetStatus: Statuswechsel innerhalb der offenen Zustaende (Starten, Warten).
func (r *Repository) SetStatus(ctx context.Context, id string, status TaskStatus) error {
	q := `UPDATE maintenance_tasks SET status=$2, updated_at=NOW()`
	if status == TaskInProgress {
		q += `, started_at=COALESCE(started_at, NOW())`
	}
	tag, err := r.db.Exec(ctx, q+` WHERE id=$1::uuid AND status IN ('open','in_progress','pending')`, id, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return inputErr("Der Auftrag ist nicht mehr offen")
	}
	return nil
}

// Assign: Auftrag einer Person zuweisen (Leitstand „Annehmen“) und starten. Sie wird die
// Hauptperson; wer schon zuständig war, rückt nach hinten und bleibt (assignees.Promote).
func (r *Repository) Assign(ctx context.Context, id, userID, actorID string) (assignees.Change, error) {
	var ch assignees.Change
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET status='in_progress',
				started_at=COALESCE(started_at, NOW()), updated_at=NOW()
			WHERE id=$1::uuid AND status IN ('open','in_progress','pending')`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return inputErr("Der Auftrag wurde zwischenzeitlich geändert")
		}
		ch, err = assignees.Promote(ctx, tx, assignees.Maintenance, id, userID, validUserID(actorID))
		return assigneeErr(err)
	})
	return ch, err
}

// execer: Pool oder Transaktion.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// markDoneTx / markSkipped: Abschluss-Zeile (Pruefungen im Service).
func markDoneTx(ctx context.Context, db execer, id, notes string, durationMin int, noParts bool) error {
	tag, err := db.Exec(ctx, `UPDATE maintenance_tasks SET status='done', completed_at=NOW(), notes=$2,
			duration_min=NULLIF($3, 0), no_parts_needed=$4, updated_at=NOW()
		WHERE id=$1::uuid AND status IN ('open','in_progress','pending')`, id, notes, durationMin, noParts)
	if err != nil {
		return database.Refused(err)
	}
	if tag.RowsAffected() == 0 {
		return inputErr("Der Auftrag ist bereits abgeschlossen")
	}
	return nil
}

func (r *Repository) markSkipped(ctx context.Context, id string) error {
	tag, err := r.db.Exec(ctx, `UPDATE maintenance_tasks SET status='skipped', updated_at=NOW()
		WHERE id=$1::uuid AND status IN ('open','in_progress','pending')`, id)
	if err != nil {
		return database.Refused(err)
	}
	if tag.RowsAffected() == 0 {
		return inputErr("Der Auftrag wurde zwischenzeitlich geändert")
	}
	return nil
}

// DeleteTask löscht einen Auftrag, solange weder Zeit gebucht noch Arbeit am Terminal offen ist (ErrTimeBooked,
// ErrWorkOpen). War er aus einem geplanten Termin entstanden, ist dieser wieder geplant – sonst ginge der Termin
// verloren.
func (r *Repository) DeleteTask(ctx context.Context, id string) error {
	return r.deleteTask(ctx, id, false)
}

// DropNewTask entfernt einen eben angelegten Auftrag wieder (gescheiterte Verbindung zum Projekt). Zeigt doch ein
// Projekt auf ihn, bleibt er; für Zeit und Arbeit gilt dasselbe wie bei DeleteTask.
func (r *Repository) DropNewTask(ctx context.Context, id string) error {
	return r.deleteTask(ctx, id, true)
}

func (r *Repository) deleteTask(ctx context.Context, id string, keepLinked bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockTaskForDelete(ctx, tx, id); err != nil {
		return err
	}
	if keepLinked {
		var linked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE overhaul_task_id = $1::uuid)`, id).Scan(&linked); err != nil {
			return database.Refused(err)
		}
		if linked {
			return nil
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE maintenance_visits SET state = 'planned', task_id = NULL, updated_at = NOW()
		WHERE task_id = $1::uuid AND state = 'ordered'`, id); err != nil {
		return err
	}
	// Lagerbuchungen sind festgeschrieben (Migration 282): so ein Auftrag wird verworfen und
	// archiviert statt gelöscht; die Reservierungen gehen zurück (Auslöser).
	var booked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock_movements WHERE maintenance_task_id = $1::uuid)`, id).Scan(&booked); err != nil {
		return database.Refused(err)
	}
	if booked {
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_task_pending_parts WHERE task_id = $1::uuid`, id); err != nil {
			return database.Refused(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET status = CASE WHEN status IN ('open','in_progress','pending') THEN 'skipped' ELSE status END,
			archived_at = COALESCE(archived_at, NOW()), updated_at = NOW() WHERE id = $1::uuid`, id); err != nil {
			return database.Refused(err)
		}
		if err := tx.Commit(ctx); err != nil {
			return database.Refused(err)
		}
		return &database.ArchivedInstead{Noun: "Auftrag"}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM maintenance_tasks WHERE id=$1::uuid`, id); err != nil {
		return database.Refused(err)
	}
	return tx.Commit(ctx)
}

// ── Massnahmen ───────────────────────────────────────────────

func (r *Repository) AddAction(ctx context.Context, taskID, description, userID string) (*TaskAction, error) {
	return addAction(ctx, r.db, taskID, description, userID)
}

func addAction(ctx context.Context, q querier, taskID, description, userID string) (*TaskAction, error) {
	a := &TaskAction{TaskID: taskID, Description: description, CreatedBy: userID}
	err := q.QueryRow(ctx, `INSERT INTO maintenance_task_actions (task_id, description, created_by)
		VALUES ($1::uuid, $2, $3::uuid) RETURNING id::text, created_at`, taskID, description, userID).Scan(&a.ID, &a.CreatedAt)
	return a, err
}

func (r *Repository) GetActions(ctx context.Context, taskID string) ([]*TaskAction, error) {
	rows, err := r.db.Query(ctx, `SELECT a.id::text, a.task_id::text, a.description, a.created_by::text,
			COALESCE(u.first_name||' '||u.last_name,''), a.created_at
		FROM maintenance_task_actions a LEFT JOIN users u ON u.id = a.created_by
		WHERE a.task_id=$1::uuid ORDER BY a.created_at`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TaskAction{}
	for rows.Next() {
		a := &TaskAction{}
		if err := rows.Scan(&a.ID, &a.TaskID, &a.Description, &a.CreatedBy, &a.CreatedByName, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) CountActions(ctx context.Context, taskID string) (int, error) {
	return countActions(ctx, r.db, taskID)
}

func countActions(ctx context.Context, q querier, taskID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT COUNT(*) FROM maintenance_task_actions WHERE task_id=$1::uuid`, taskID).Scan(&n)
	return n, err
}

// ErrActionNotFound: die Maßnahme gibt es nicht oder sie gehört zu einem anderen Auftrag.
var ErrActionNotFound = errors.New("Maßnahme nicht gefunden")

// DeleteAction löscht die Maßnahme nur, wenn sie zum Auftrag taskID gehört.
func (r *Repository) DeleteAction(ctx context.Context, taskID, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM maintenance_task_actions WHERE id=$1::uuid AND task_id=$2::uuid`, id, taskID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrActionNotFound
	}
	return nil
}

// ── Ersatzteile ──────────────────────────────────────────────

func (r *Repository) AddPendingPart(ctx context.Context, taskID, partID, storageNodeID string, qty float64, userID string) (*PendingPart, error) {
	p := &PendingPart{TaskID: taskID, PartID: partID, StorageNodeID: storageNodeID, Qty: qty, CreatedBy: userID}
	err := r.db.QueryRow(ctx, `INSERT INTO maintenance_task_pending_parts (task_id, part_id, storage_node_id, qty, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid) RETURNING id::text, created_at`,
		taskID, partID, storageNodeID, qty, userID).Scan(&p.ID, &p.CreatedAt)
	return p, err
}

func (r *Repository) GetPendingParts(ctx context.Context, taskID string) ([]*PendingPart, error) {
	return pendingParts(ctx, r.db, taskID)
}

func pendingParts(ctx context.Context, q rowsQuerier, taskID string) ([]*PendingPart, error) {
	rows, err := q.Query(ctx, `SELECT tp.id::text, tp.task_id::text, tp.part_id::text, sp.name, sp.part_number, tp.reserved,
			tp.storage_node_id::text, sn.name, tp.qty, tp.created_by::text, COALESCE(u.first_name||' '||u.last_name,''), tp.created_at
		FROM maintenance_task_pending_parts tp
		JOIN spare_parts sp ON sp.id = tp.part_id
		JOIN storage_nodes sn ON sn.id = tp.storage_node_id
		LEFT JOIN users u ON u.id = tp.created_by
		WHERE tp.task_id=$1::uuid ORDER BY tp.created_at`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PendingPart{}
	for rows.Next() {
		p := &PendingPart{}
		if err := rows.Scan(&p.ID, &p.TaskID, &p.PartID, &p.PartName, &p.PartNumber, &p.Reserved,
			&p.StorageNodeID, &p.StorageName, &p.Qty, &p.CreatedBy, &p.CreatedByName, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePendingPart entfernt einen Eintrag der Merkliste – nur, wenn er zu diesem Auftrag gehört.
func (r *Repository) DeletePendingPart(ctx context.Context, taskID, itemID string) error {
	return inventory.DeletePending(ctx, r.db, "maintenance_task", taskID, itemID)
}

func (r *Repository) GetPartsUsage(ctx context.Context, taskID string) ([]*PartUsage, error) {
	rows, err := r.db.Query(ctx, `SELECT sm.id::text, sm.part_id::text, sp.name, sp.part_number, (sm.qty_before - sm.qty_after), COALESCE(sm.created_by::text, ''),
			COALESCE(u.first_name||' '||u.last_name,''), sm.created_at
		FROM stock_movements sm JOIN spare_parts sp ON sp.id = sm.part_id LEFT JOIN users u ON u.id = sm.created_by
		WHERE sm.maintenance_task_id=$1::uuid ORDER BY sm.created_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PartUsage{}
	for rows.Next() {
		u := &PartUsage{}
		if err := rows.Scan(&u.ID, &u.PartID, &u.PartName, &u.PartNumber, &u.Qty, &u.CreatedBy, &u.CreatedByName, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// PlannedMinutes: geplante Dauer laut Plan (Vorschlag im Abschluss-Assistenten).
func (r *Repository) PlannedMinutes(ctx context.Context, taskID string) int {
	var min int
	_ = r.db.QueryRow(ctx, `SELECT COALESCE(mp.estimated_min, 0) FROM maintenance_tasks mt JOIN maintenance_plans mp ON mp.id = mt.plan_id
		WHERE mt.id = $1::uuid`, taskID).Scan(&min)
	return min
}

// TaskMark: Auftrag eines Plans im Zeitraum (Jahresplan).
type TaskMark struct {
	TaskID    string
	PlanID    string
	Status    TaskStatus
	Due       time.Time
	Completed *time.Time
}

// PlanTaskMarks: Plan-Auftraege, die im Zeitraum faellig waren oder erledigt wurden.
func (r *Repository) PlanTaskMarks(ctx context.Context, from, to time.Time) ([]TaskMark, error) {
	rows, err := r.db.Query(ctx, `SELECT id::text, plan_id::text, status, due_date, completed_at FROM maintenance_tasks
		WHERE plan_id IS NOT NULL AND (
			(status IN ('open','in_progress','pending') AND due_date >= $1 AND due_date < $2)
			OR (status IN ('done','skipped') AND COALESCE(completed_at, due_date) >= $1 AND COALESCE(completed_at, due_date) < $2))`,
		dayStart(from), dayStart(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskMark
	for rows.Next() {
		var m TaskMark
		if err := rows.Scan(&m.TaskID, &m.PlanID, &m.Status, &m.Due, &m.Completed); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetStatusFrom wie SetStatus, aber nur, wenn der Status noch „from“ ist (Board
// per Ziehen, Wettlaufschutz). changed = false: inzwischen geändert.
func (r *Repository) SetStatusFrom(ctx context.Context, id, from string, status TaskStatus) (bool, error) {
	switch status {
	case TaskOpen, TaskInProgress, TaskPending:
	default:
		return false, inputErr("Abschließen nur über „Fertig“")
	}
	q := `UPDATE maintenance_tasks SET status=$2, updated_at=NOW()`
	if status == TaskInProgress {
		q += `, started_at=COALESCE(started_at, NOW())`
	}
	tag, err := r.db.Exec(ctx, q+` WHERE id=$1::uuid AND status::text=$3 AND status IN ('open','in_progress','pending')`, id, status, from)
	if err != nil || tag.RowsAffected() != 1 {
		return false, err
	}
	return true, nil
}
