package maintenance

import (
	"context"
	"errors"
	"strings"
	"time"

	"pdh/internal/core/readings"
)

// Zählerbasierte Wartungspläne: Statt eines Zeitintervalls entscheidet ein Zähler der Anlage
// (Betriebsstunden, Laufmeter, Abnutzung). Der Auftrag entsteht wie beim Zeitintervall – höchstens ein
// offener je Plan –, sofort beim Eintragen des Werts oder beim stündlichen Abgleich. next_due_at bleibt
// solange weit in der Zukunft, damit der Plan nirgends als überfällig gilt.

const (
	CounterEvery = "every" // alle N seit dem Ausgangswert
	CounterReach = "reach" // ab Wert N (erneut erst, nachdem er darunter lag)
)

// noDueDate: next_due_at eines Zählerplans.
const noDueDate = "9999-01-01"

// Counter: Plan richtet sich nach einem Zähler.
func (p *MaintenancePlan) Counter() bool { return p.CounterFieldID != "" }

// CounterText: „alle 500 h Betriebsstunden“ bzw. „ab 80 % Abnutzung“.
func (p *MaintenancePlan) CounterText() string {
	if !p.Counter() || p.CounterEvery == nil {
		return ""
	}
	v := readings.Format(*p.CounterEvery)
	if p.CounterUnit != "" {
		v += " " + p.CounterUnit
	}
	if p.CounterMode == CounterReach {
		return "ab " + v + " " + p.CounterName
	}
	return "alle " + v + " " + p.CounterName
}

// CounterDueAt: Zählerstand, bei dem der nächste Auftrag entsteht (nil = noch unbekannt).
func (p *MaintenancePlan) CounterDueAt() *float64 {
	if !p.Counter() || p.CounterEvery == nil {
		return nil
	}
	if p.CounterMode == CounterReach {
		return p.CounterEvery
	}
	if p.CounterBase == nil {
		return nil
	}
	v := *p.CounterBase + *p.CounterEvery
	return &v
}

// setCounterTx speichert die Zählerangaben eines Plans.
func setCounterTx(ctx context.Context, q readings.Querier, planID string, in *PlanInput) error {
	if in.CounterFieldID == "" {
		if _, err := q.Exec(ctx, `DELETE FROM asset_reading_shifts WHERE plan_id = $1::uuid`, planID); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE maintenance_plans SET counter_field_id = NULL, counter_mode = 'every', counter_every = NULL,
			counter_base = NULL, next_due_at = CASE WHEN next_due_at > '9000-01-01' THEN CURRENT_DATE ELSE next_due_at END
			WHERE id = $1::uuid`, planID)
		return err
	}
	c, err := readings.Get(ctx, q, in.InfrastructureID, in.CounterFieldID)
	if errors.Is(err, readings.ErrNoMeasure) {
		return inputErr("Die Anlage hat diesen Zähler nicht")
	}
	if err != nil {
		return err
	}
	if !c.Numeric() || (c.Kind != readings.KindCounter && (in.CounterMode != CounterReach || c.Kind != readings.KindMeasure)) {
		return inputErr("Bitte einen Zählerstand wählen (bei „ab Wert“ auch einen Messwert)")
	}
	var oldField, oldMode string
	var oldBase *float64
	if err := q.QueryRow(ctx, `SELECT COALESCE(counter_field_id::text,''), counter_mode, counter_base FROM maintenance_plans WHERE id = $1::uuid`,
		planID).Scan(&oldField, &oldMode, &oldBase); err != nil {
		return err
	}
	same := strings.EqualFold(oldField, in.CounterFieldID) && oldMode == in.CounterMode
	base := in.CounterBase
	if base == nil && same {
		base = oldBase
	}
	// Ein neu gesetzter Ausgangswert gilt für sich: frühere Verschiebungen nicht mehr zurücknehmen.
	if !same || (in.CounterBase != nil && (oldBase == nil || *oldBase != *in.CounterBase)) {
		if _, err := q.Exec(ctx, `DELETE FROM asset_reading_shifts WHERE plan_id = $1::uuid`, planID); err != nil {
			return err
		}
	}
	if base == nil && in.CounterMode == CounterEvery {
		last, err := readings.Last(ctx, q, in.InfrastructureID, in.CounterFieldID, "")
		if err != nil {
			return err
		}
		if last != nil {
			base = last.Num
		}
	}
	if _, err := q.Exec(ctx, `UPDATE maintenance_plans SET counter_field_id = $2::uuid, counter_mode = $3, counter_every = $4,
		counter_base = $5, next_due_at = '`+noDueDate+`', year_plan_at = NULL WHERE id = $1::uuid`,
		planID, in.CounterFieldID, in.CounterMode, *in.CounterEvery, base); err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE maintenance_visits SET state = 'dropped', updated_at = NOW() WHERE plan_id = $1::uuid AND state = 'planned'`, planID)
	return err
}

// counterDue: counter = Plan ist zählerbasiert, due = jetzt ist ein Auftrag fällig.
func counterDue(ctx context.Context, q querier, planID string) (counter, due bool, err error) {
	var field, mode string
	var every, base, now, first *float64
	err = q.QueryRow(ctx, `SELECT COALESCE(mp.counter_field_id::text,''), mp.counter_mode, mp.counter_every, mp.counter_base,
			(SELECT r.value_num FROM asset_readings r WHERE r.infrastructure_id = mp.infrastructure_id AND r.field_id = mp.counter_field_id
			   AND r.voided_at IS NULL AND r.value_num IS NOT NULL ORDER BY r.measured_at DESC, r.entered_at DESC LIMIT 1),
			(SELECT r.value_num FROM asset_readings r WHERE r.infrastructure_id = mp.infrastructure_id AND r.field_id = mp.counter_field_id
			   AND r.voided_at IS NULL AND r.value_num IS NOT NULL ORDER BY r.measured_at, r.entered_at LIMIT 1)
		FROM maintenance_plans mp WHERE mp.id = $1::uuid`, planID).Scan(&field, &mode, &every, &base, &now, &first)
	if err != nil || field == "" {
		return false, false, err
	}
	if every == nil || now == nil {
		return true, false, nil
	}
	if mode == CounterReach {
		return true, *now >= *every && (base == nil || *base < *every), nil
	}
	if base == nil {
		base = first
	}
	return true, base != nil && *now-*base >= *every, nil
}

// scheduleCounter: nach Abschluss oder Überspringen eines Zählerplans den Ausgangswert fortschreiben.
// done = false: kein Zählerplan.
func (r *Repository) scheduleCounter(ctx context.Context, planID, userID string, executed bool) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE maintenance_plans mp SET
			counter_base = COALESCE((SELECT v.value_num FROM asset_readings v WHERE v.infrastructure_id = mp.infrastructure_id
				AND v.field_id = mp.counter_field_id AND v.voided_at IS NULL AND v.value_num IS NOT NULL
				ORDER BY v.measured_at DESC, v.entered_at DESC LIMIT 1), mp.counter_base),
			last_executed_at = CASE WHEN $2 THEN NOW() ELSE mp.last_executed_at END
		WHERE mp.id = $1::uuid AND mp.active AND mp.counter_field_id IS NOT NULL`, planID, executed)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if _, err := r.db.Exec(ctx, `DELETE FROM asset_reading_shifts WHERE plan_id = $1::uuid`, planID); err != nil {
		return false, err
	}
	_, err = r.ensureTaskForPlan(ctx, planID, userID, time.Now())
	return true, err
}

// EnsureCounterPlans: nach einem neuen Zählerstand die Aufträge der betroffenen Pläne anlegen.
func (r *Repository) EnsureCounterPlans(ctx context.Context, infraID, fieldID, actorID string) (int, error) {
	ids, err := queryIDs(ctx, r.db, `SELECT id::text FROM maintenance_plans
		WHERE active AND infrastructure_id = $1::uuid AND counter_field_id = $2::uuid ORDER BY 1`, infraID, fieldID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		tid, err := r.ensureTaskForPlan(ctx, id, actorID, time.Now())
		if err != nil {
			return n, err
		}
		if tid != "" {
			n++
		}
	}
	return n, nil
}

// EnsureCounterPlans (Dienst).
func (s *Service) EnsureCounterPlans(ctx context.Context, infraID, fieldID, actorID string) (int, error) {
	return s.repo.EnsureCounterPlans(ctx, infraID, fieldID, actorID)
}
