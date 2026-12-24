package web

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/workdays"
)

// Produktionskalender für Grafana: Das PDH schreibt die Produktionszeiträume in die Datenbank (Migration 461), die
// Sichten stat.downtimes_production, faults_production und tickets_production rechnen damit. Gerechnet wird mit derselben Regel wie im PDH (loadWorkPlans, withCalendar).
//
// Abdeckung: ab dem ältesten Stillstand bzw. der ältesten Störung oder dem ältesten Ticket, mindestens die letzten 2 Jahre, höchstens 10 Jahre zurück, und
// calendarFutureDays Tage voraus. Ältere Stillstände haben in Grafana keine Produktionszeit (leer).
// Neu gebaut wird beim Start, nach jeder Änderung an den Grundlagen (Merker-Tabelle, per Trigger gefüllt),
// einmal je Tag und wenn etwas vor dem abgedeckten Zeitraum nachgetragen wird. Nur am aktiven Server.

const (
	calendarPastYears  = 2
	calendarMaxYears   = 10
	calendarFutureDays = 62
	calendarInterval   = 30 * time.Second
	defaultCalendarID  = "00000000-0000-0000-0000-000000000000" // Vorgabe (ohne eigene oder geerbte Zeiten)
)

// calendarSpan: abzudeckender Zeitraum, ganze Tage in Ortszeit. earliest: frühester Beginn einer Dauer.
func calendarSpan(now time.Time, earliest *time.Time) (from, to time.Time) {
	y, m, d := now.In(workLocation).Date()
	day := func(years, days int) time.Time { return time.Date(y+years, m, d+days, 0, 0, 0, 0, workLocation) }
	from = day(-calendarPastYears, 0)
	if earliest != nil {
		ey, em, ed := earliest.In(workLocation).Date()
		if first := time.Date(ey, em, ed-1, 0, 0, 0, 0, workLocation); first.Before(from) {
			from = first
		}
	}
	if floor := day(-calendarMaxYears, 0); from.Before(floor) {
		from = floor
	}
	return from, day(0, calendarFutureDays+1)
}

// splitDaily teilt Zeiträume über 24 Stunden (rund um die Uhr verschmilzt sonst zu einem einzigen).
func splitDaily(iv []workInterval) []workInterval {
	out := make([]workInterval, 0, len(iv))
	for _, w := range iv {
		for w.End.Sub(w.Start) > 24*time.Hour {
			next := w.Start.Add(24 * time.Hour)
			out = append(out, workInterval{w.Start, next})
			w.Start = next
		}
		out = append(out, w)
	}
	return out
}

// StartProductionCalendar hält den Kalender aktuell (nur am aktiven Server aufrufen).
func (h *Handler) StartProductionCalendar(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		tick := time.NewTicker(calendarInterval)
		defer tick.Stop()
		force := true // nach dem Start immer neu: ein Update kann die Regel geändert haben
		for {
			if !h.maintSkip("produktionskalender") {
				if _, err := h.refreshProductionCalendar(ctx, time.Now(), force); err != nil {
					componentLog("arbeitszeit").Error().Err(err).Msg("produktionskalender aufbauen")
				} else {
					force = false
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

// refreshProductionCalendar baut den Kalender neu, wenn nötig (force: immer). built meldet, ob gebaut wurde.
func (h *Handler) refreshProductionCalendar(ctx context.Context, now time.Time, force bool) (built bool, err error) {
	var earliest *time.Time
	if err := h.db.QueryRow(ctx, `SELECT LEAST((SELECT min(started_at) FROM downtimes),
		(SELECT min(detected_at) FROM faults), (SELECT min(created_at) FROM tickets))`).Scan(&earliest); err != nil {
		return false, err
	}
	from, to := calendarSpan(now, earliest)
	today := now.In(workLocation).Format("2006-01-02")
	if !force {
		var current bool
		if err := h.db.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM production_calendar_dirty)
			AND EXISTS (SELECT 1 FROM production_calendar_state WHERE built_day = $1::date AND covered_from <= $2)`,
			today, from).Scan(&current); err != nil {
			return false, err
		}
		if current {
			return false, nil
		}
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('production_calendar'))`); err != nil {
		return false, err
	}
	// Erst die Merker wegnehmen, dann lesen: Was danach geändert wird, legt einen neuen Merker an.
	if _, err := tx.Exec(ctx, `DELETE FROM production_calendar_dirty`); err != nil {
		return false, err
	}
	plants, intervals, err := h.calendarRows(ctx, from, to)
	if err != nil {
		return false, err
	}
	for _, q := range []string{`DELETE FROM production_calendar`, `DELETE FROM production_calendar_plant`} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return false, err
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"production_calendar_plant"},
		[]string{"infrastructure_id", "calendar_id"}, pgx.CopyFromRows(plants)); err != nil {
		return false, err
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"production_calendar"},
		[]string{"calendar_id", "started_at", "ended_at"}, pgx.CopyFromRows(intervals)); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO production_calendar_state (covered_from, covered_to, built_day)
		VALUES ($1, $2, $3::date) ON CONFLICT (only_row) DO UPDATE SET covered_from = EXCLUDED.covered_from,
		covered_to = EXCLUDED.covered_to, built_day = EXCLUDED.built_day, built_at = now()`, from, to, today); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// calendarRows: je Anlage mit Zeiten ihr Kalender und je Kalender (dazu die Vorgabe) die Zeiträume.
// Anders als die Anzeige bricht der Aufbau bei einem Lesefehler ab, statt mit Rückfallwerten zu rechnen.
func (h *Handler) calendarRows(ctx context.Context, from, to time.Time) (plants, intervals [][]any, err error) {
	rows, err := h.db.Query(ctx, `SELECT id::text FROM infrastructure`)
	if err != nil {
		return nil, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	plans, err := h.loadWorkPlans(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	free, err := workdays.FreeDaysQ(ctx, h.db, from.AddDate(0, 0, -1), to.AddDate(0, 0, 1))
	if err != nil {
		return nil, nil, err
	}
	def, err := h.readProductionDefault(ctx)
	if err != nil {
		return nil, nil, err
	}
	calendars := map[string]*workPlan{defaultCalendarID: {}}
	for id, p := range plans {
		if p.Defined {
			plants = append(plants, []any{id, p.SourceID})
			calendars[p.SourceID] = p
		}
	}
	for id, p := range calendars {
		for _, w := range splitDaily(p.withCalendar(free, def).intervals(from, to, workLocation)) {
			intervals = append(intervals, []any{id, w.Start, w.End})
		}
	}
	return plants, intervals, nil
}
