package maintenance

import (
	"context"
	"errors"
	"fmt"
	"pdh/internal/core/duedate"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"pdh/internal/core/readings"
)

// Fällige Messung ohne Auftrag: Messgrößen mit „löst allein einen Auftrag aus“ bekommen selbst einen
// Wartungsauftrag, wenn kein offener oder anstehender Auftrag sie abfragt. Höchstens ein offener je Anlage.

// autoHorizon: so viele Tage voraus gilt ein Auftrag oder Planterm als „anstehend“.
const autoHorizon = 7

// autoCreator: PDH-Systembenutzer (Migration 072).
const autoCreator = "00000000-0000-4000-8000-00000000d0d1"

// EnsureMeasureTasks: Abgleich aller Anlagen; nicht auf einer Datenbank im Lesebetrieb (Spiegel).
func (r *Repository) EnsureMeasureTasks(ctx context.Context, now time.Time) (int, error) {
	var replica bool
	if err := r.db.QueryRow(ctx, `SELECT pg_is_in_recovery()`).Scan(&replica); err != nil || replica {
		return 0, err
	}
	ids, err := readings.AutoAssets(ctx, r.db)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ids {
		tid, err := r.ensureMeasureTask(ctx, id, now)
		if err != nil {
			errs = append(errs, fmt.Errorf("anlage %s: %w", id, err))
			continue
		}
		if tid != "" {
			n++
		}
	}
	return n, errors.Join(errs...)
}

// EnsureMeasureTask (Dienst): eine Anlage, z. B. nach einem neuen Zählerstand.
func (s *Service) EnsureMeasureTask(ctx context.Context, infraID string) (string, error) {
	return s.repo.ensureMeasureTask(ctx, infraID, time.Now())
}

func (r *Repository) ensureMeasureTask(ctx context.Context, infraID string, now time.Time) (string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('wertauftrag:' || $1::uuid::text, 0))`, infraID); err != nil {
		return "", err
	}
	// Ruht: Anlage inaktiv oder (auch über eine übergeordnete) im Bau; es gibt schon einen offenen.
	var rest bool
	if err := tx.QueryRow(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, construction_project_id, active, 0 AS depth FROM infrastructure WHERE id = $1::uuid
			UNION ALL SELECT p.id, p.parent_id, p.construction_project_id, u.active, u.depth + 1
			  FROM up u JOIN infrastructure p ON p.id = u.parent_id WHERE u.depth < 50)
		SELECT EXISTS (SELECT 1 FROM up WHERE construction_project_id IS NOT NULL OR NOT active)
			OR EXISTS (SELECT 1 FROM maintenance_tasks WHERE infrastructure_id = $1::uuid AND measure_auto IS NOT NULL
				AND status IN ('open','in_progress','pending') AND archived_at IS NULL)`, infraID).Scan(&rest); err != nil || rest {
		return "", err
	}
	cfgs, err := readings.Configs(ctx, tx, infraID, false)
	if err != nil {
		return "", err
	}
	supplied, err := readings.Supplied(ctx, tx, infraID, now)
	if err != nil {
		return "", err
	}
	owners, err := readings.LoadPlanOwners(ctx, tx, infraID)
	if err != nil {
		return "", err
	}
	today := dayStart(now)
	var fields, names []string
	var first readings.Config
	for _, c := range cfgs {
		// „bei jeder Wartung“ hat keinen eigenen Termin
		if !c.Auto || supplied[c.FieldID] || (c.CycleType != readings.CycleTime && c.CycleType != readings.CycleCounter) ||
			(c.CycleType == readings.CycleCounter && c.CycleFieldID == "") {
			continue
		}
		if owners.Of(c.FieldID).Paused { // der zuständige Plan ruht: die Abfrage pausiert mit ihm
			continue
		}
		last, err := readings.Last(ctx, tx, infraID, c.FieldID, "")
		if err != nil {
			return "", err
		}
		// Ein abgeschlossener Auftrag ohne eingetragenen Wert zählt wie eine Messung – sonst käme er sofort wieder.
		var closed *time.Time
		if err := tx.QueryRow(ctx, `SELECT max(COALESCE(completed_at, updated_at)) FROM maintenance_tasks
			WHERE infrastructure_id = $1::uuid AND $2::uuid = ANY(measure_auto)
			  AND (status IN ('done','skipped') OR archived_at IS NOT NULL)`, infraID, c.FieldID).Scan(&closed); err != nil {
			return "", err
		}
		if closed != nil && (last == nil || closed.After(last.MeasuredAt)) {
			last = &readings.Reading{MeasuredAt: *closed}
		}
		due, err := readings.Due(ctx, tx, c, last, now)
		if err != nil {
			return "", err
		}
		if !due {
			continue
		}
		from := "" // frühestes Fälligkeitsdatum, bei dem ein Auftrag die Messung mit abfragt
		if c.CycleType == readings.CycleTime && last != nil {
			from = readings.NextDay(c, last.MeasuredAt).Format("2006-01-02")
		}
		var covered bool
		if err := tx.QueryRow(ctx, `WITH cover AS (
				SELECT p.id FROM maintenance_plans p WHERE
					((NOT p.is_round AND p.infrastructure_id = $1::uuid)
					OR (p.is_round AND EXISTS (SELECT 1 FROM maintenance_plan_checklists pc WHERE pc.plan_id = p.id AND pc.infrastructure_id = $1::uuid)))
						AND ($4::text = '' OR p.id = NULLIF($4::text, '')::uuid))
			SELECT EXISTS (SELECT 1 FROM maintenance_tasks t LEFT JOIN maintenance_plans p ON p.id = t.plan_id
					WHERE t.status IN ('open','in_progress','pending') AND t.archived_at IS NULL
					  AND (t.plan_id IN (SELECT id FROM cover) OR (t.infrastructure_id = $1::uuid AND NOT COALESCE(p.is_round, false) AND ($4::text = '' OR t.plan_id = NULLIF($4::text, '')::uuid)))
					  AND t.due_date::date <= $3::date AND t.due_date::date >= COALESCE(NULLIF($2, '')::date, '-infinity'))
				OR EXISTS (SELECT 1 FROM maintenance_plans p WHERE p.id IN (SELECT id FROM cover) AND p.active AND p.counter_field_id IS NULL
					  AND p.next_due_at::date <= $3::date AND p.next_due_at::date >= COALESCE(NULLIF($2, '')::date, '-infinity'))`,
			infraID, from, today.AddDate(0, 0, autoHorizon).Format("2006-01-02"), owners.Of(c.FieldID).PlanID).Scan(&covered); err != nil {
			return "", err
		}
		if covered {
			continue
		}
		if len(fields) == 0 || (first.TicketGroupID == "" && c.TicketGroupID != "") {
			first = c
		}
		fields, names = append(fields, c.FieldID), append(names, c.Name)
	}
	if len(fields) == 0 {
		return "", nil
	}
	group, err := readings.TicketGroup(ctx, tx, first)
	if err != nil {
		return "", err
	}
	title := first.InfraName + " – fällige Messung"
	if rs := []rune(title); len(rs) > 200 {
		title = string(rs[:200])
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO maintenance_tasks
			(id, title, description, type, infrastructure_id, priority, status, due_date, created_by, assigned_group_id, measure_auto)
		VALUES (pdh_uuid_v7(), $1, $2, 'inspection', $3::uuid, 'medium', 'open', $4, $5::uuid, NULLIF($6, '')::uuid, $7::uuid[])
		RETURNING id::text`, title, "Automatisch angelegt, weil eine Messung fällig ist: "+strings.Join(names, ", ")+".",
		infraID, today, autoCreator, group, fields).Scan(&id); err != nil {
		return "", err
	}
	duedate.Apply(ctx, tx, duedate.Maintenance, id, true)
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	log.Info().Str("bereich", "wartung").Str("auftrag", id).Msg("auftrag zur fälligen messung angelegt")
	runPlanTaskCreatedHooks(ctx, id, "")
	return id, nil
}
