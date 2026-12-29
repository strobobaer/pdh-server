package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/pkg/response"
)

type Repository struct{ db repoDB }

// repoDB: Pool oder (über InTx) eine Transaktion.
type repoDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// txConn: eine laufende Transaktion; eigene Transaktionen des Speichers werden zu Sicherungspunkten.
type txConn struct{ pgx.Tx }

func (t txConn) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) { return t.Begin(ctx) }

func NewRepository(db *pgxpool.Pool) *Repository {
	if db == nil {
		return &Repository{}
	}
	return &Repository{db: db}
}

// InTx: derselbe Speicher innerhalb einer Transaktion des Aufrufers. Nicht für Wege, die nach dem
// Speichern benachrichtigen (neuer Auftrag aus dem Plan) – die laufen nach dem Festschreiben.
func (r *Repository) InTx(tx pgx.Tx) *Repository { return &Repository{db: txConn{tx}} }

// LockPlan: dieselbe Sperre je Plan, die auch Abschluss, Abgleich und Ausschalten nehmen, dazu die
// Zeilen des Plans und seiner Checklisten gegen Änderungen über die Seite.
func LockPlan(ctx context.Context, tx pgx.Tx, planID string) error {
	if err := lockPlan(ctx, tx, planID); err != nil {
		return err
	}
	for _, q := range []string{`SELECT 1 FROM maintenance_plans WHERE id = $1::uuid FOR UPDATE`,
		`SELECT 1 FROM maintenance_plan_checklists WHERE plan_id = $1::uuid FOR UPDATE`} {
		if _, err := tx.Exec(ctx, q, planID); err != nil {
			return err
		}
	}
	return nil
}

// MarkPlanActive schaltet den Plan nur ein; Jahresplan und Auftrag entstehen mit SetPlanActive.
func (r *Repository) MarkPlanActive(ctx context.Context, id string) error {
	_, err := r.db.Exec(ctx, `UPDATE maintenance_plans SET active=true WHERE id=$1::uuid`, id)
	return err
}

// ErrInput kennzeichnet Eingabefehler (HTTP 400 statt 500).
var ErrInput = errors.New("ungültige eingabe")

func inputErr(msg string) error { return fmt.Errorf("%w: %s", ErrInput, msg) }

// fieldErr: Eingabefehler, der sein Feld nennt (Sprung dorthin, Kopfzeile X-PDH-Field der Schnittstelle).
func fieldErr(field, msg string) error {
	return fmt.Errorf("%w: %w", ErrInput, &response.FieldError{Field: field, Text: msg})
}

// checkTypePriority: Wartungsart und Priorität prüfen; leer = vorbeugend, mittel.
func checkTypePriority(t *PlanType, p *Priority) error {
	switch *t {
	case PlanPreventive, PlanInspection, PlanCalibration, PlanCleaning:
	case "":
		*t = PlanPreventive
	default:
		return fieldErr("type", "Unbekannte Wartungsart")
	}
	switch *p {
	case PrioLow, PrioMedium, PrioHigh, PrioCritical:
	case "":
		*p = PrioMedium
	default:
		return fieldErr("priority", "Unbekannte Priorität")
	}
	return nil
}

const planSelect = `
	SELECT mp.id::text, mp.name, COALESCE(mp.description,''), mp.type, mp.infrastructure_id::text,
	       mp.interval_unit, mp.interval_count, mp.schedule_mode, mp.lead_workdays, mp.year_plan_at,
	       (SELECT count(*) FROM maintenance_visits v WHERE v.plan_id = mp.id AND v.state = 'planned'),
	       mp.estimated_min, mp.priority,
	       mp.assigned_to::text, mp.responsible_to::text, mp.assigned_group_id::text, mp.cost_center_id::text,
	       mp.active, mp.last_executed_at, mp.next_due_at, mp.created_by::text, mp.created_at,
	       mp.interval_type, mp.interval_days,
	       COALESCE(i.name,''), COALESCE(u.first_name||' '||u.last_name,''), COALESCE(ru.first_name||' '||ru.last_name,''),
	       COALESCE(g.name,''), COALESCE(cc.number,''), COALESCE(cc.name,''),
	       COALESCE((SELECT mt.id::text FROM maintenance_tasks mt WHERE mt.plan_id = mp.id
	                 AND mt.status IN ('open','in_progress','pending') ORDER BY mt.due_date LIMIT 1), ''),
	       mp.is_round,
	       COALESCE(mp.counter_field_id::text,''), mp.counter_mode, mp.counter_every, mp.counter_base,
	       COALESCE(cf.name,''), COALESCE(cf.unit,''),
	       (SELECT r.value_num FROM asset_readings r WHERE r.infrastructure_id = mp.infrastructure_id AND r.field_id = mp.counter_field_id
	          AND r.voided_at IS NULL ORDER BY r.measured_at DESC, r.entered_at DESC LIMIT 1),
	       (SELECT GREATEST(count(*) - 1, 0) FROM record_assignees ra WHERE ra.ref_type = 'maintenance_plan' AND ra.ref_id = mp.id)
	FROM maintenance_plans mp
	LEFT JOIN field_defs cf ON cf.id = mp.counter_field_id
	LEFT JOIN infrastructure i ON i.id = mp.infrastructure_id
	LEFT JOIN users u ON u.id = mp.assigned_to
	LEFT JOIN users ru ON ru.id = mp.responsible_to
	LEFT JOIN user_groups g ON g.id = mp.assigned_group_id
	LEFT JOIN cost_centers cc ON cc.id = mp.cost_center_id`

func scanPlan(row interface{ Scan(...interface{}) error }) (*MaintenancePlan, error) {
	p := &MaintenancePlan{}
	err := row.Scan(&p.ID, &p.Name, &p.Description, &p.Type, &p.InfrastructureID,
		&p.IntervalUnit, &p.IntervalCount, &p.ScheduleMode, &p.LeadWorkdays, &p.YearPlanAt, &p.VisitCount,
		&p.EstimatedMin, &p.Priority,
		&p.AssignedTo, &p.ResponsibleTo, &p.AssignedGroupID, &p.CostCenterID,
		&p.Active, &p.LastExecutedAt, &p.NextDueAt, &p.CreatedBy, &p.CreatedAt,
		&p.Interval, &p.IntervalDays,
		&p.InfraName, &p.AssigneeName, &p.ResponsibleName, &p.GroupName, &p.CostCenterNumber, &p.CostCenterName,
		&p.OpenTaskID, &p.IsRound,
		&p.CounterFieldID, &p.CounterMode, &p.CounterEvery, &p.CounterBase, &p.CounterName, &p.CounterUnit, &p.CounterNow, &p.AssigneeMore)
	return p, err
}

// ListPlans: aktive (oder mit inactive=true alle) Plaene, optional je Anlage.
func (r *Repository) ListPlans(ctx context.Context, infraID string, inactive bool) ([]*MaintenancePlan, error) {
	q := planSelect + ` WHERE ($1 = '' OR mp.infrastructure_id::text = $1) AND (mp.active OR $2)
		ORDER BY COALESCE(i.name,''), mp.next_due_at, mp.name`
	rows, err := r.db.Query(ctx, q, infraID, inactive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MaintenancePlan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPlan: ein Plan (auch inaktiv) samt Checklisten.
func (r *Repository) GetPlan(ctx context.Context, id string) (*MaintenancePlan, error) {
	p, err := scanPlan(r.db.QueryRow(ctx, planSelect+` WHERE mp.id = $1::uuid`, id))
	if err != nil {
		return nil, err
	}
	if p.Checklists, err = r.PlanChecklists(ctx, id); err != nil {
		return p, err
	}
	m, err := assignees.Load(ctx, r.db, assignees.MaintPlan, []string{p.ID})
	p.Assignees = m[p.ID]
	return p, err
}

// normalizePlan prueft und vervollstaendigt die Eingabe.
func normalizePlan(in *PlanInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Name == "" || len([]rune(in.Name)) > 255 {
		return inputErr("Bitte einen Namen angeben (höchstens 255 Zeichen)")
	}
	if strings.TrimSpace(in.InfrastructureID) == "" {
		return inputErr("Bitte eine Anlage wählen")
	}
	if in.IntervalUnit == "" && in.Interval != "" {
		in.IntervalUnit, in.IntervalCount = UnitFromLegacy(in.Interval)
	}
	switch in.IntervalUnit {
	case UnitDay, UnitWeek, UnitMonth, UnitYear:
	case "":
		in.IntervalUnit = UnitMonth
	default:
		return inputErr("Intervall: Tage, Wochen, Monate oder Jahre")
	}
	if in.IntervalCount < 1 {
		in.IntervalCount = 1
	}
	if in.IntervalCount > 1000 {
		return inputErr("Intervall zu groß")
	}
	if in.ScheduleMode != ScheduleFixed {
		in.ScheduleMode = ScheduleFromCompletion
	}
	if in.LeadWorkdays == nil && in.LeadDays > 0 { // Altform: Kalendertage wie Migration 213 umrechnen
		n := (in.LeadDays*5 + 6) / 7
		if n > 60 {
			n = 60
		}
		in.LeadWorkdays = &n
	}
	if in.LeadWorkdays != nil && (*in.LeadWorkdays < 0 || *in.LeadWorkdays > 60) {
		return inputErr("Vorlauf: 0 bis 60 Arbeitstage")
	}
	if in.EstimatedMin < 0 || in.EstimatedMin > 24*60*7 {
		return inputErr("Geplante Dauer ungültig")
	}
	if err := checkTypePriority(&in.Type, &in.Priority); err != nil {
		return err
	}
	if in.NextDueAt == "" {
		in.NextDueAt = in.FirstDueAt
	}
	stations := 0
	for i := range in.Checklists {
		c := &in.Checklists[i]
		c.InfrastructureID = strings.TrimSpace(c.InfrastructureID)
		if !in.IsRound {
			c.InfrastructureID = "" // nur Rundgaenge haben Stationen
		} else if c.InfrastructureID == "" {
			c.InfrastructureID = in.InfrastructureID
		}
		if strings.TrimSpace(c.TemplateID) != "" {
			stations++
		}
		switch c.RhythmUnit {
		case RhythmAlways, UnitDay, UnitWeek, UnitMonth, UnitYear:
		case "":
			c.RhythmUnit = RhythmAlways
		default:
			return inputErr("Takt der Checkliste ungültig")
		}
		if c.RhythmCount < 1 {
			c.RhythmCount = 1
		}
	}
	in.CounterFieldID = strings.TrimSpace(in.CounterFieldID)
	if in.CounterFieldID != "" {
		if !uuidRe.MatchString(in.CounterFieldID) {
			return inputErr("Zähler nicht gefunden")
		}
		if in.CounterMode != CounterReach {
			in.CounterMode = CounterEvery
		}
		if in.CounterEvery == nil || *in.CounterEvery <= 0 {
			return inputErr("Bitte den Zählerwert angeben (größer als 0)")
		}
		in.NextDueAt = "" // der Termin entsteht aus dem Zähler
	}
	if in.IsRound && stations == 0 {
		return inputErr("Ein Rundgang braucht mindestens eine Station (Anlage mit Checkliste)")
	}
	return nil
}

func nullID(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}

// CreatePlan legt einen Plan samt Checklisten an.
func (r *Repository) CreatePlan(ctx context.Context, in *PlanInput, userID string) (string, error) {
	return r.createPlan(ctx, in, userID, "")
}

// createPlan: CreatePlan; copyOf = Plan, dessen weitere Zuständige (nur aktive) mitkommen.
func (r *Repository) createPlan(ctx context.Context, in *PlanInput, userID, copyOf string) (string, error) {
	if err := normalizePlan(in); err != nil {
		return "", err
	}
	in.Assignees = assignees.Reconcile(nil, in.Assignees, in.AssignedTo)
	in.AssignedTo = assignees.Main(in.Assignees, in.AssignedTo)
	next := dayStart(time.Now())
	if d, err := time.ParseInLocation("2006-01-02", in.NextDueAt, time.Local); err == nil {
		next = d
	}
	iv, days := LegacyInterval(in.IntervalUnit, in.IntervalCount)
	tx, err := r.db.Begin(ctx) // Plan und Zählerangaben gemeinsam – sonst bliebe ein Zeitplan zurück
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if in.Assignees != nil {
		// vor dem Anlegen: danach stünde die Hauptperson schon in der Liste und gälte als Bestand. Die
		// Sperre hält ein gleichzeitiges Deaktivieren bis zum Speichern auf.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id::text = ANY($1::text[]) ORDER BY id FOR SHARE`, []string(in.Assignees)); err != nil {
			return "", err
		}
		if _, err := assignees.Check(ctx, tx, in.Assignees); err != nil {
			return "", assigneeErr(err)
		}
	}
	if copyOf != "" {
		// Hauptperson und weitere Zuständige aus demselben Stand der Vorlage
		if err := tx.QueryRow(ctx, `SELECT assigned_to::text FROM maintenance_plans WHERE id = $1::uuid FOR SHARE`, copyOf).Scan(&in.AssignedTo); err != nil {
			return "", err
		}
	}
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO maintenance_plans (name, description, type, infrastructure_id, interval_type, interval_days,
			interval_unit, interval_count, schedule_mode, lead_workdays, estimated_min, priority,
			assigned_to, responsible_to, assigned_group_id, cost_center_id, active, next_due_at, created_by, is_round)
		VALUES ($1, $2, $3::maintenance_type, $4::uuid, $5::maintenance_interval, $6,
			$7, $8, $9, $10, $11, $12::maintenance_priority,
			$13::uuid, $14::uuid, $15::uuid, $16::uuid, $20, $17, $18::uuid, $19)
		RETURNING id::text`,
		in.Name, in.Description, in.Type, in.InfrastructureID, iv, days,
		in.IntervalUnit, in.IntervalCount, in.ScheduleMode, in.LeadWorkdays, in.EstimatedMin, in.Priority,
		nullID(in.AssignedTo), nullID(in.ResponsibleTo), nullID(in.AssignedGroupID), nullID(in.CostCenterID), next, userID, in.IsRound, !in.Inactive).Scan(&id)
	if err != nil {
		return "", err
	}
	if in.Assignees != nil {
		if _, err := assignees.Set(ctx, tx, assignees.MaintPlan, id, in.Assignees, userID); err != nil {
			return "", assigneeErr(err)
		}
	}
	if copyOf != "" {
		if err := assignees.CopyOthers(ctx, tx, assignees.MaintPlan, copyOf, assignees.MaintPlan, id); err != nil {
			return "", err
		}
	}
	if in.CounterFieldID != "" {
		if err := setCounterTx(ctx, tx, id, in); err != nil {
			return "", err
		}
	}
	// Bestätigung des nächsten Termins, bevor der erste Auftrag entsteht
	if err := duedate.Remember(ctx, tx, duedate.Plan, id, in.due, in.dueBy); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, r.SetPlanChecklists(ctx, id, in.Checklists)
}

// UpdatePlan aendert alle Felder eines Plans samt Checklisten. Ein neuer
// naechster Termin wird auf den noch nicht begonnenen Auftrag uebertragen.
// Alles in einer Transaktion: Scheitert ein Teil (z. B. die Checklisten an einem Altbestand), bleibt nichts
// gespeichert. Sperren: erst der Plan, dann seine nicht abgeschlossenen Aufträge (nach Kennung), dann Zeilen.
func (r *Repository) UpdatePlan(ctx context.Context, id string, in *PlanInput) error {
	if err := normalizePlan(in); err != nil {
		return err
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockPlan(ctx, tx, id); err != nil {
		return err
	}
	// Merker vor der Planänderung (sie überträgt den Termin auf den offenen Auftrag), in derselben Transaktion
	if err := duedate.Remember(ctx, tx, duedate.Plan, id, in.due, in.dueBy); err != nil {
		return err
	}
	if err := r.updatePlanTx(ctx, tx, id, in); err != nil {
		return doubleChecklistErr(err, "Checklisten nicht gespeichert")
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	for task, ch := range in.taskChanges {
		assignees.Notify(ctx, assignees.Maintenance, task, ch, in.dueBy)
	}
	return nil
}

// assigneeErr: Eingabefehler der Zuständigen als HTTP 400.
func assigneeErr(err error) error {
	if assignees.IsInput(err) {
		return inputErr(err.Error())
	}
	return err
}

// updatePlanTx: UpdatePlan in der Transaktion des Aufrufers (hält lockPlan).
func (r *Repository) updatePlanTx(ctx context.Context, tx pgx.Tx, id string, in *PlanInput) error {
	iv, days := LegacyInterval(in.IntervalUnit, in.IntervalCount)
	var next *time.Time
	if d, err := time.ParseInLocation("2006-01-02", in.NextDueAt, time.Local); err == nil {
		next = &d
	}
	// alle nicht abgeschlossenen Aufträge des Plans sperren, bevor irgendeine Zeile geändert wird
	ids, err := queryIDs(ctx, tx, `SELECT id::text FROM maintenance_tasks WHERE plan_id=$1::uuid AND status IN `+openStatuses+` ORDER BY id`, id)
	if err != nil {
		return err
	}
	live, untouched, err := lockTasksTx(ctx, tx, ids)
	if err != nil {
		return err
	}
	// alter Stand: Rhythmus und Besetzung, um geplante Termine nachzuziehen
	var oldUnit, oldMode string
	var oldCount int
	var oldNext time.Time
	var oldGroup *string
	var yearPlan, active bool
	if err := tx.QueryRow(ctx, `SELECT interval_unit, interval_count, schedule_mode, next_due_at, assigned_group_id::text,
		year_plan_at IS NOT NULL, active FROM maintenance_plans WHERE id = $1::uuid`, id).
		Scan(&oldUnit, &oldCount, &oldMode, &oldNext, &oldGroup, &yearPlan, &active); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return inputErr("Wartungsplan nicht gefunden")
		}
		return err
	}
	// Zuständige: ohne Liste gilt nur die Hauptperson (weitere bleiben), mit Liste genau diese
	oldPeople, err := assignees.List(ctx, tx, assignees.MaintPlan, id)
	if err != nil {
		return err
	}
	in.Assignees = assignees.Reconcile(oldPeople, in.Assignees, in.AssignedTo)
	in.AssignedTo = assignees.Main(in.Assignees, in.AssignedTo)
	if in.Assignees != nil {
		if _, err := assignees.Set(ctx, tx, assignees.MaintPlan, id, in.Assignees, in.dueBy); err != nil {
			return assigneeErr(err)
		}
	}
	tag, err := tx.Exec(ctx, `
		UPDATE maintenance_plans SET name=$2, description=$3, type=$4::maintenance_type, infrastructure_id=$5::uuid,
			interval_type=$6::maintenance_interval, interval_days=$7, interval_unit=$8, interval_count=$9,
			schedule_mode=$10, lead_workdays=$11, estimated_min=$12, priority=$13::maintenance_priority,
			assigned_to=$14::uuid, responsible_to=$15::uuid, assigned_group_id=$16::uuid, cost_center_id=$17::uuid,
			next_due_at=COALESCE($18, next_due_at), is_round=$19
		WHERE id=$1::uuid`,
		id, in.Name, in.Description, in.Type, in.InfrastructureID, iv, days, in.IntervalUnit, in.IntervalCount,
		in.ScheduleMode, in.LeadWorkdays, in.EstimatedMin, in.Priority,
		nullID(in.AssignedTo), nullID(in.ResponsibleTo), nullID(in.AssignedGroupID), nullID(in.CostCenterID), next, in.IsRound)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return inputErr("Wartungsplan nicht gefunden")
	}
	if err := setCounterTx(ctx, tx, id, in); err != nil {
		return err
	}
	// Wechselt der Plan die Anlage (oder wird er Rundgang), gelten seine Messwert-Zuordnungen an der alten Anlage nicht mehr.
	if _, err := tx.Exec(ctx, `DELETE FROM infra_measure_plans WHERE plan_id = $1::uuid
		AND (infrastructure_id IS DISTINCT FROM NULLIF($2, '')::uuid OR $3::boolean)`, id, in.InfrastructureID, in.IsRound); err != nil {
		return err
	}
	if in.MeasureFields != nil { // Messwerte, die dieser Plan abfragt
		if err := setPlanMeasuresTx(ctx, tx, id, in.InfrastructureID, *in.MeasureFields); err != nil {
			return err
		}
	}
	// Stammdaten und Termin auf den offenen, noch nicht begonnenen Auftrag uebertragen –
	// vor dem Neurechnen der geplanten Termine, damit der neue Tag als beauftragt gilt
	// (sonst entstünde dort zusätzlich ein geplanter Termin und später ein zweiter Auftrag).
	// Fälligkeit und Besetzung nur, wenn sie sich am Plan geändert haben und am Auftrag nicht von Hand gesetzt sind
	dueChanged := next != nil && !dayStart(*next).Equal(dayStart(oldNext.Local()))
	people, err := assignees.List(ctx, tx, assignees.MaintPlan, id)
	if err != nil {
		return err
	}
	peopleChanged := strings.Join(oldPeople, ",") != strings.Join(people, ",")
	staffChanged := peopleChanged || !sameID(oldGroup, nullID(in.AssignedGroupID))
	nextDay := ""
	if next != nil {
		nextDay = next.Format("2006-01-02") // Kalendertag in Ortszeit, nicht ::date in der Zone der DB-Sitzung
	}
	if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks mt SET title = mp.name, description = COALESCE(mp.description,''),
			type = mp.type, infrastructure_id = mp.infrastructure_id, priority = mp.priority,
			assigned_group_id = CASE WHEN $2 AND NOT mt.staff_manual THEN mp.assigned_group_id ELSE mt.assigned_group_id END,
			responsible_to = mp.responsible_to, cost_center_id = mp.cost_center_id,
			due_date = CASE WHEN $3 AND NOT mt.due_manual THEN mp.next_due_at ELSE mt.due_date END,
			planned_for = CASE WHEN $3 AND NOT mt.due_manual THEN NULLIF($4, '')::date ELSE mt.planned_for END,
			updated_at = NOW()
		FROM maintenance_plans mp WHERE mp.id = $1::uuid AND mt.plan_id = mp.id AND mt.status = 'open'`, id, staffChanged, dueChanged, nextDay); err != nil {
		return err
	}
	if peopleChanged { // offene Aufträge folgen dem Plan, außer ihre Besetzung wurde von Hand geändert
		tasks, err := queryIDs(ctx, tx, `SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid AND status = 'open' AND NOT staff_manual ORDER BY id`, id)
		if err != nil {
			return err
		}
		for _, task := range tasks {
			ch, err := assignees.Follow(ctx, tx, assignees.MaintPlan, id, assignees.Maintenance, task, in.dueBy)
			if err != nil {
				return err
			}
			if in.taskChanges == nil {
				in.taskChanges = map[string]assignees.Change{}
			}
			in.taskChanges[task] = ch
		}
	}
	// geplante Termine: neuer Rhythmus → neu rechnen; nur neue Besetzung → übernehmen, wo nicht von Hand besetzt
	if yearPlan && active { // wie RecalcVisits: nur bei erzeugtem Jahresplan eines aktiven Plans
		rhythm := oldUnit != in.IntervalUnit || oldCount != in.IntervalCount || oldMode != in.ScheduleMode || dueChanged
		switch {
		case rhythm:
			if err := r.recalcVisits(ctx, tx, id, time.Now()); err != nil {
				return err
			}
		case staffChanged:
			if _, err := tx.Exec(ctx, `UPDATE maintenance_visits SET assigned_group_id = $2::uuid, updated_at = NOW()
				WHERE plan_id = $1::uuid AND state = 'planned' AND NOT staff_manual`, id, nullID(in.AssignedGroupID)); err != nil {
				return err
			}
			if err := assignees.VisitsFollowPlan(ctx, tx, id); err != nil {
				return err
			}
		}
	}
	if dueChanged { // „anstehend ab“ zum neuen Tag
		var taskID string
		err := tx.QueryRow(ctx, `SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid AND status = 'open' AND NOT due_manual LIMIT 1`, id).Scan(&taskID)
		switch {
		case errors.Is(err, pgx.ErrNoRows): // kein offener Auftrag mit Termin vom Plan
		case err != nil:
			return err
		default:
			// Vorlauf wie eben gespeichert; Einstellungen und Feiertage über diese Transaktion – unter den
			// gehaltenen Sperren nie eine zweite Verbindung aus dem Pool.
			// Ein Lesefehler kommt mit seiner Ursache zurück, nicht erst als Folgefehler der abgebrochenen Transaktion.
			order, err := orderDayQ(ctx, tx, dayStart(*next), in.LeadWorkdays)
			if err != nil {
				return fmt.Errorf("Vorlauf und Feiertage lesen: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET upcoming_from = $2::date WHERE id = $1::uuid`,
				taskID, order.Format("2006-01-02")); err != nil {
				return err
			}
		}
	}
	if dueChanged { // neuer Termin vom Plan: auf einen Arbeitstag (außer am Plan von Hand bestätigt)
		ids, err := queryIDs(ctx, tx, `SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid AND status = 'open' AND NOT due_manual`, id)
		if err != nil {
			return err
		}
		for _, taskID := range ids {
			if err := applyPlanTaskTx(ctx, tx, id, taskID, ""); err != nil {
				return err
			}
		}
	}
	// Checklisten setzen und alle nicht abgeschlossenen Aufträge des Plans abgleichen (oben gesperrt)
	if err := setPlanChecklistsTx(ctx, tx, id, in.Checklists, untouched); err != nil {
		return err
	}
	for _, taskID := range live {
		if err := r.EnsureStepsTx(ctx, tx, taskID); err != nil {
			return err
		}
	}
	return nil
}

// SetPlanActive: Plan aktivieren/deaktivieren. Beim Deaktivieren wird der
// offene, noch nicht begonnene Auftrag entfernt (der Plan ruht).
func (r *Repository) SetPlanActive(ctx context.Context, id string, active bool) error {
	if !active {
		return r.deactivatePlan(ctx, id)
	}
	if _, err := r.db.Exec(ctx, `UPDATE maintenance_plans SET active=$2 WHERE id=$1::uuid`, id, active); err != nil {
		return err
	}
	return r.PlanActivated(ctx, id)
}

// PlanActivated: was nach dem Einschalten folgt (Jahresplan, Auftrag) – aus dem jetzigen Stand des
// Plans unter dessen Sperre. Schaltet selbst nichts ein: ein inzwischen ausgeschalteter Plan ruht.
func (r *Repository) PlanActivated(ctx context.Context, id string) error {
	// ein früher erzeugter Jahresplan entsteht von selbst neu
	var yearPlan bool
	_ = r.db.QueryRow(ctx, `SELECT year_plan_at IS NOT NULL AND active FROM maintenance_plans WHERE id = $1::uuid`, id).Scan(&yearPlan)
	if yearPlan {
		if _, err := r.GenerateYearPlan(ctx, id, "", time.Now()); err != nil {
			return err
		}
	}
	_, err := r.ensureTaskForPlan(ctx, id, "", time.Now())
	return err
}

// deactivatePlan: Plan ruht. Der offene Auftrag wird nur entfernt, wenn an ihm wirklich nichts erfasst ist
// (kein Wert, kein Haken, kein Foto, kein Material, keine Maßnahme, keine Zeit, keine offene Arbeit) – geprüft unter der Sperre des Auftrags,
// sodass ein gleichzeitig gespeicherter erster Wert zählt. Sperren: erst der Plan, dann die Aufträge.
func (r *Repository) deactivatePlan(ctx context.Context, id string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockPlan(ctx, tx, id); err != nil {
		return err
	}
	ids, err := queryIDs(ctx, tx, `SELECT id::text FROM maintenance_tasks WHERE plan_id=$1::uuid AND status='open' ORDER BY id`, id)
	if err != nil {
		return err
	}
	_, untouched, err := lockTasksTx(ctx, tx, ids)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE maintenance_plans SET active=false WHERE id=$1::uuid`, id); err != nil {
		return err
	}
	// Die Buchungstabellen nur sperren, wenn wirklich ein Auftrag entfernt würde – sonst scheiterte das
	// Ruhenlassen an fremden Buchungen.
	var removable bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_tasks mt WHERE mt.id = ANY($1::uuid[]) AND mt.status='open' AND `+unbooked+`
		AND NOT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = mt.id AND `+touchedOf("s")+`)
		AND NOT EXISTS (SELECT 1 FROM maintenance_task_pending_parts p WHERE p.task_id = mt.id)
		AND NOT EXISTS (SELECT 1 FROM maintenance_task_actions a WHERE a.task_id = mt.id))`, untouched).Scan(&removable); err != nil {
		return err
	}
	if removable {
		// gebuchte Zeit und offene Arbeit am Terminal zählen als erfasst: solche Aufträge bleiben stehen
		// (nach der Sperre noch einmal geprüft)
		if err := lockBookings(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_tasks mt WHERE mt.id = ANY($1::uuid[]) AND mt.status='open' AND `+unbooked+`
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = mt.id AND `+touchedOf("s")+`)
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_pending_parts p WHERE p.task_id = mt.id)
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_actions a WHERE a.task_id = mt.id)
			AND NOT EXISTS (SELECT 1 FROM stock_movements sm WHERE sm.maintenance_task_id = mt.id)`, untouched); err != nil {
			return err
		}
		// Aufträge mit Lagerbuchungen (festgeschrieben) lassen sich nicht löschen: verwerfen und archivieren
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks mt SET status='skipped', archived_at = COALESCE(mt.archived_at, NOW()), updated_at = NOW()
			WHERE mt.id = ANY($1::uuid[]) AND mt.status='open' AND `+unbooked+`
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = mt.id AND `+touchedOf("s")+`)
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_pending_parts p WHERE p.task_id = mt.id)
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_actions a WHERE a.task_id = mt.id)
			AND EXISTS (SELECT 1 FROM stock_movements sm WHERE sm.maintenance_task_id = mt.id)`, untouched); err != nil {
			return err
		}
	}
	// ruhender Plan: keine geplanten Termine; beauftragte mit noch vorhandenem Auftrag und
	// entfallene bleiben. Termine, deren Auftrag eben entfernt wurde, entstehen beim Aktivieren neu.
	if _, err := tx.Exec(ctx, `DELETE FROM maintenance_visits WHERE plan_id = $1::uuid
		AND (state = 'planned' OR (state = 'ordered' AND task_id IS NULL))`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// sameID: beide nil oder gleiche Kennung.
func sameID(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// DuplicatePlan: Kopie eines Plans (inkl. Checklisten) als „… Kopie“. Die Hauptperson bleibt, weitere
// Zuständige kommen mit, soweit sie noch aktiv sind.
func (r *Repository) DuplicatePlan(ctx context.Context, id, userID string) (string, error) {
	p, err := r.GetPlan(ctx, id)
	if err != nil {
		return "", err
	}
	in := &PlanInput{Name: p.Name + " Kopie", Description: p.Description, Type: p.Type, InfrastructureID: p.InfrastructureID,
		CounterFieldID: p.CounterFieldID, CounterMode: p.CounterMode, CounterEvery: p.CounterEvery,
		IntervalUnit: p.IntervalUnit, IntervalCount: p.IntervalCount, ScheduleMode: p.ScheduleMode, LeadWorkdays: p.LeadWorkdays,
		EstimatedMin: p.EstimatedMin, Priority: p.Priority, AssignedTo: p.AssignedTo, ResponsibleTo: p.ResponsibleTo,
		AssignedGroupID: p.AssignedGroupID, CostCenterID: p.CostCenterID, NextDueAt: p.NextDueAt.Local().Format("2006-01-02"),
		IsRound: p.IsRound}
	for _, c := range p.Checklists {
		in.Checklists = append(in.Checklists, PlanChecklistInput{TemplateID: c.TemplateID, RhythmUnit: c.RhythmUnit, RhythmCount: c.RhythmCount,
			InfrastructureID: c.InfrastructureID})
	}
	return r.createPlan(ctx, in, userID, id)
}

// PlanChecklists: Checklisten eines Plans mit Takt und „wieder faellig ab“.
func (r *Repository) PlanChecklists(ctx context.Context, planID string) ([]*PlanChecklist, error) {
	return planChecklists(ctx, r.db, planID)
}

// planChecklists: wie PlanChecklists, gelesen über q (Pool oder Transaktion).
func planChecklists(ctx context.Context, q rowsQuerier, planID string) ([]*PlanChecklist, error) {
	rows, err := q.Query(ctx, `SELECT pc.id::text, pc.plan_id::text, pc.template_id::text, t.name, pc.sort_order,
			pc.rhythm_unit, pc.rhythm_count, pc.last_done_at,
			(SELECT COUNT(*) FROM maintenance_checklist_template_items i WHERE i.template_id = t.id AND i.active),
			COALESCE(pc.infrastructure_id::text,''), COALESCE(inf.name,'')
		FROM maintenance_plan_checklists pc JOIN maintenance_checklist_templates t ON t.id = pc.template_id
		LEFT JOIN infrastructure inf ON inf.id = pc.infrastructure_id
		WHERE pc.plan_id = $1::uuid ORDER BY pc.sort_order, t.name`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PlanChecklist{}
	for rows.Next() {
		c := &PlanChecklist{}
		if err := rows.Scan(&c.ID, &c.PlanID, &c.TemplateID, &c.TemplateName, &c.SortOrder,
			&c.RhythmUnit, &c.RhythmCount, &c.LastDoneAt, &c.ItemCount, &c.InfrastructureID, &c.InfraName); err != nil {
			return nil, err
		}
		if c.RhythmUnit != RhythmAlways && c.LastDoneAt != nil {
			n := AddInterval(c.RhythmUnit, c.RhythmCount, *c.LastDoneAt)
			c.NextFrom = &n
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetPlanChecklists ersetzt die Checklisten eines Plans (Reihenfolge = Liste).
// „Zuletzt erledigt“ bleibt fuer weiter zugeordnete Vorlagen erhalten.
// Bei Rundgaengen ist jede Station (Anlage + Checkliste) ein Eintrag.
func (r *Repository) SetPlanChecklists(ctx context.Context, planID string, list []PlanChecklistInput) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := setPlanChecklistsTx(ctx, tx, planID, list, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// setPlanChecklistsTx: SetPlanChecklists in der Transaktion des Aufrufers. untouchedTasks: offene,
// gesperrte (lockTasksTx) und noch unberührte Aufträge des Plans – ihre Punkte an entfallenden
// Plan-Checklisten werden vorher entfernt. Sonst blieben sie nach dem Löschen der Plan-Checkliste
// (plan_checklist_id ON DELETE SET NULL) als scheinbare Zusatz-Checkliste stehen.
func setPlanChecklistsTx(ctx context.Context, tx pgx.Tx, planID string, list []PlanChecklistInput, untouchedTasks []string) error {
	keep := []string{}
	seen := map[string]bool{}
	for i, c := range list {
		if strings.TrimSpace(c.TemplateID) == "" {
			continue
		}
		key := c.TemplateID + ":" + c.InfrastructureID
		if seen[key] {
			return inputErr("Diese Checkliste steht an derselben Anlage schon im Plan")
		}
		seen[key] = true
		keep = append(keep, key)
		if _, err := tx.Exec(ctx, `INSERT INTO maintenance_plan_checklists (plan_id, template_id, infrastructure_id, sort_order, rhythm_unit, rhythm_count)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6)
			ON CONFLICT (plan_id, template_id, (COALESCE(infrastructure_id, '00000000-0000-0000-0000-000000000000'::uuid)))
			DO UPDATE SET sort_order=EXCLUDED.sort_order, rhythm_unit=EXCLUDED.rhythm_unit, rhythm_count=EXCLUDED.rhythm_count`,
			planID, c.TemplateID, nullID(&c.InfrastructureID), (i+1)*10, c.RhythmUnit, c.RhythmCount); err != nil {
			return err
		}
	}
	if len(untouchedTasks) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_task_steps s WHERE s.task_id = ANY($3::uuid[]) `+untouchedStep+`
			AND s.plan_checklist_id IN (
				SELECT id FROM maintenance_plan_checklists WHERE plan_id=$1::uuid
				AND NOT (template_id::text || ':' || COALESCE(infrastructure_id::text,'') = ANY($2)))`, planID, keep, untouchedTasks); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM maintenance_plan_checklists WHERE plan_id=$1::uuid
		AND NOT (template_id::text || ':' || COALESCE(infrastructure_id::text,'') = ANY($2))`, planID, keep)
	return err
}
