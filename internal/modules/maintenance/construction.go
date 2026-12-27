package maintenance

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Projektmodus Teil C: Wartungspläne an Anlagen im Bau ruhen bis zur Übergabe. Es entsteht kein Auftrag
// (nextCandidate) und kein Termin im Jahresplan (fillVisits). Mit der Übergabe laufen sie ab diesem Tag
// weiter (ResumeAfterHandover), ohne liegengebliebene Termine nachzuholen.

// notInConstruction: Bedingung „Die Anlage des Plans ist nicht im Bau“; plan ist Tabellenname oder Alias.
func notInConstruction(plan string) string {
	return ` AND NOT EXISTS (SELECT 1 FROM infrastructure_construction ic WHERE ic.infrastructure_id = ` + plan + `.infrastructure_id)`
}

// PlanPaused: ruht der Plan, weil seine Anlage im Bau ist?
func (r *Repository) PlanPaused(ctx context.Context, planID string) (bool, error) {
	var paused bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_plans mp
		JOIN infrastructure_construction ic ON ic.infrastructure_id = mp.infrastructure_id WHERE mp.id = $1::uuid)`, planID).Scan(&paused)
	return paused, err
}

// ResumeAfterHandover setzt in tx die aktiven Pläne der Anlagen infraIDs auf den Übergabetag day. Das
// Kennzeichen „im Bau“ muss in derselben Transaktion schon entfernt sein. Liefert die Kennungen der Pläne;
// der Aufrufer legt nach dem Commit mit EnsurePlanTask an, was schon fällig ist.
//   - Termin am Übergabetag oder davor und kein offener Auftrag: ab dem Übergabetag ein volles Intervall.
//     Ein späterer, bewusst geplanter Termin bleibt.
//   - Zähler „alle …“: der Zähler zählt ab dem Stand der Übergabe. „ab Wert“ bleibt.
//   - Geplante Termine vor dem Übergabetag werden gelöscht (auch von Hand vorgezogene; ihr Rhythmustag wird wieder frei).
//   - yearPlan: für Pläne ohne Jahresplan wird er jetzt erzeugt; vorhandene werden neu gerechnet.
func (r *Repository) ResumeAfterHandover(ctx context.Context, tx pgx.Tx, infraIDs []string, day time.Time, yearPlan bool) ([]string, error) {
	ids, err := queryIDs(ctx, tx, `SELECT id::text FROM maintenance_plans WHERE active AND infrastructure_id = ANY($1::uuid[])`+
		notInConstruction("maintenance_plans")+` ORDER BY id`, infraIDs)
	if err != nil {
		return nil, err
	}
	day = dayStart(day)
	iso := day.Format("2006-01-02")
	for _, id := range ids {
		if err := lockPlan(ctx, tx, id); err != nil {
			return nil, err
		}
		var unit string
		var count int
		var next time.Time
		var counter, hasYear, open bool
		if err := tx.QueryRow(ctx, `SELECT interval_unit, interval_count, next_due_at, counter_field_id IS NOT NULL, year_plan_at IS NOT NULL,
				EXISTS (SELECT 1 FROM maintenance_tasks mt WHERE mt.plan_id = mp.id AND mt.status IN ('open','in_progress','pending'))
			FROM maintenance_plans mp WHERE mp.id = $1::uuid`, id).Scan(&unit, &count, &next, &counter, &hasYear, &open); err != nil {
			return nil, err
		}
		if counter {
			if _, err := tx.Exec(ctx, `UPDATE maintenance_plans mp SET counter_base = COALESCE((SELECT v.value_num FROM asset_readings v
					WHERE v.infrastructure_id = mp.infrastructure_id AND v.field_id = mp.counter_field_id AND v.voided_at IS NULL AND v.value_num IS NOT NULL
					ORDER BY v.measured_at DESC, v.entered_at DESC LIMIT 1), mp.counter_base)
				WHERE mp.id = $1::uuid AND mp.counter_mode = 'every'`, id); err != nil {
				return nil, err
			}
			continue
		}
		if !open && !dayStart(next.Local()).After(day) {
			if _, err := tx.Exec(ctx, `UPDATE maintenance_plans SET next_due_at = $2 WHERE id = $1::uuid`, id, AddInterval(unit, count, day)); err != nil {
				return nil, err
			}
		}
		// löschen statt verwerfen: ein verworfener Termin hielte seinen Rhythmustag besetzt
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_visits
			WHERE plan_id = $1::uuid AND state = 'planned' AND day < $2::date`, id, iso); err != nil {
			return nil, err
		}
		if !hasYear && !yearPlan {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE maintenance_plans SET year_plan_at = COALESCE(year_plan_at, NOW()) WHERE id = $1::uuid`, id); err != nil {
			return nil, err
		}
		if err := r.recalcVisits(ctx, tx, id, day); err != nil {
			return nil, err
		}
		// Mit offenem Auftrag liegt der Termin des Plans womöglich weit zurück – nichts davon nachholen.
		if _, err := tx.Exec(ctx, `DELETE FROM maintenance_visits WHERE plan_id = $1::uuid AND state = 'planned'
			AND NOT date_manual AND NOT staff_manual AND day < $2::date`, id, iso); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
