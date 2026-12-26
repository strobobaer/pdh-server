package duedate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// initialKey (app_settings): die Umstellung der vorhandenen Termine ist gelaufen. fullKey: Tag des letzten
// vollen Laufs.
const (
	initialKey = "duedate.initial_done"
	fullKey    = "duedate.last_full"
)

// lockKey: nur ein Lauf zur Zeit (auch bei zwei Servern an einer Datenbank).
const lockKey = `hashtext('pdh:duedate')`

// ShiftVisits verlegt die geplanten Wartungstermine (ohne von Hand verschobene) auf Arbeitstage; planID ""
// = alle. Der gerechnete Tag (calc_day) bleibt.
func ShiftVisits(ctx context.Context, q Execer, cal *Calendar, planID string, now time.Time) error {
	today := Day(now)
	rows, err := q.Query(ctx, `SELECT v.id::text, v.calc_day, v.day, COALESCE(v.assigned_to::text, '') FROM maintenance_visits v
		WHERE v.state = 'planned' AND NOT v.date_manual AND v.day >= $1::date AND ($2 = '' OR v.plan_id = NULLIF($2, '')::uuid)`,
		today.Format(iso), planID)
	if err != nil {
		return err
	}
	type move struct {
		id     string
		calc   time.Time
		day    time.Time
		people []string
	}
	var list []move
	for rows.Next() {
		var m move
		var u string
		if err := rows.Scan(&m.id, &m.calc, &m.day, &u); err != nil {
			rows.Close()
			return err
		}
		if u != "" {
			m.people = []string{u}
		}
		list = append(list, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if cal == nil && len(list) > 0 {
		last := today
		for _, m := range list {
			if Day(m.calc).After(last) {
				last = Day(m.calc)
			}
		}
		from, to := window(last, today)
		if cal, err = Load(ctx, q, from, to, nil); err != nil {
			return err
		}
	}
	for _, m := range list {
		calc := Day(m.calc)
		if calc.Before(today) {
			continue
		}
		res := cal.Resolve(calc, m.people, today)
		if res.Day.Equal(Day(m.day)) {
			continue
		}
		if _, err := q.Exec(ctx, `UPDATE maintenance_visits SET day = $2::date, updated_at = now()
			WHERE id = $1::uuid AND state = 'planned' AND NOT date_manual`, m.id, res.Day.Format(iso)); err != nil {
			return err
		}
	}
	return nil
}

type ref struct{ refType, id string }

// Run bearbeitet die vorgemerkten Änderungen (due_dirty, älter als settle) und einmal am Tag sowie beim
// ersten Mal alle offenen Vorgänge ab heute. Liefert die Zahl geänderter Termine; ran=false, wenn ein
// anderer Server gerade läuft. Wiederholbar.
func Run(ctx context.Context, db *pgxpool.Pool, now time.Time, settle time.Duration) (changed int, ran bool, err error) {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return 0, false, err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(`+lockKey+`)`).Scan(&got); err != nil || !got {
		return 0, false, err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(`+lockKey+`)`)
	}()
	setting := func(key string) (string, error) {
		var v string
		err := conn.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&v)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return v, err
	}
	put := func(key, value string) error {
		_, err := conn.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
		return err
	}
	done, err := setting(initialKey)
	if err != nil {
		return 0, true, err
	}
	last, err := setting(fullKey)
	if err != nil {
		return 0, true, err
	}
	today := Day(now).Format(iso)
	full := done == "" || last != today

	// vorgemerkte Änderungen holen (und erst bei Erfolg endgültig entfernen)
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, true, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	rows, err := tx.Query(ctx, `DELETE FROM due_dirty WHERE at <= now() - make_interval(secs => $1) RETURNING ref_type, COALESCE(ref_id::text, '')`,
		settle.Seconds())
	if err != nil {
		return 0, true, err
	}
	seen := map[ref]bool{}
	var list []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.refType, &r.id); err != nil {
			rows.Close()
			return 0, true, err
		}
		if r.id == "" {
			full = true
		} else if !seen[r] {
			seen[r] = true
			list = append(list, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, true, err
	}
	if !full && len(list) == 0 {
		return 0, true, tx.Commit(ctx)
	}
	if full {
		list = list[:0]
		for _, refType := range []string{Ticket, Task, Maintenance} {
			ids, err := candidates(ctx, tx, refType, today)
			if err != nil {
				return 0, true, err
			}
			for _, id := range ids {
				list = append(list, ref{refType, id})
			}
		}
	}
	var errs []error // ein Vorgang mit Fehler hält die übrigen nicht auf
	for _, r := range list {
		if err := ctx.Err(); err != nil {
			return changed, true, err
		}
		ch, err := Reconcile(ctx, db, r.refType, r.id, Options{Now: now, Initial: done == ""})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", r.refType, r.id, err))
			continue
		}
		if ch.Changed {
			changed++
		}
	}
	// geplante Termine: nach jedem Lauf (Zuständige und Abwesenheiten)
	if err := pgx.BeginFunc(ctx, db, func(vtx pgx.Tx) error { return ShiftVisits(ctx, vtx, nil, "", now) }); err != nil {
		errs = append(errs, fmt.Errorf("geplante Termine: %w", err))
	}
	if len(errs) > 0 { // Vormerkungen bleiben für den nächsten Lauf
		return changed, true, errors.Join(errs...)
	}
	if err := tx.Commit(ctx); err != nil {
		return changed, true, err
	}
	if full {
		if err := put(fullKey, today); err != nil {
			return changed, true, err
		}
		if done == "" {
			if err := put(initialKey, today); err != nil {
				return changed, true, err
			}
		}
	}
	return changed, true, nil
}

func candidates(ctx context.Context, q Querier, refType, today string) ([]string, error) {
	k := kinds[refType]
	rows, err := q.Query(ctx, `SELECT x.id::text FROM `+k.table+` x WHERE `+k.open+` AND x.due_date::date >= $1::date - 1 ORDER BY x.id`, today)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
