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
// initial2Key: dasselbe für die Arten aus Paket 2.
const (
	initialKey  = "duedate.initial_done"
	initial2Key = "duedate.initial2_done"
	fullKey     = "duedate.last_full"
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
		res := cal.Place(calc, m.day, m.people, today)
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

// visitsRef (due_dirty.ref_type): die geplanten Wartungstermine sind noch einmal zu rechnen.
const visitsRef = "visits"

// retryAfter: Abstand, bis ein fehlgeschlagener Vorgang erneut drankommt.
const retryAfter = "15 minutes"

// Run bearbeitet die vorgemerkten Änderungen (due_dirty, älter als settle) und einmal am Tag sowie beim
// ersten Mal alle offenen Vorgänge ab heute. Liefert die Zahl geänderter Termine; ran=false, wenn ein
// anderer Server gerade läuft. Wiederholbar.
//
// Alles läuft über die eine Verbindung, die auch die Sperre hält (kein zweiter Platz im Pool nötig). Eine
// Vormerkung wird erst entfernt, wenn sie bearbeitet ist; fehlgeschlagene kommen mit Abstand wieder dran. Ein
// Abbruch verliert deshalb nichts.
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
	const putSQL = `INSERT INTO app_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`
	done, err := setting(initialKey)
	if err != nil {
		return 0, true, err
	}
	last, err := setting(fullKey)
	if err != nil {
		return 0, true, err
	}
	done2, err := setting(initial2Key)
	if err != nil {
		return 0, true, err
	}
	today := Day(now).Format(iso)
	full := done == "" || done2 == "" || last != today

	// vorgemerkte Änderungen lesen (noch nicht entfernen)
	rows, err := conn.Query(ctx, `SELECT ctid::text, ref_type, COALESCE(ref_id::text, ''), initial FROM due_dirty
		WHERE at <= now() - make_interval(secs => $1)`, settle.Seconds())
	if err != nil {
		return 0, true, err
	}
	var list []ref
	claimed := map[ref][]string{} // Zeilen je Vorgang
	var general []string          // „alles prüfen“ und „geplante Termine“
	initial := map[ref]bool{}     // bei der Umstellung fehlgeschlagen: weiter wie bei der Umstellung behandeln
	work := false
	for rows.Next() {
		var row string
		var r ref
		var first bool
		if err := rows.Scan(&row, &r.refType, &r.id, &first); err != nil {
			rows.Close()
			return 0, true, err
		}
		work = true
		if r.id == "" || r.refType == visitsRef {
			general = append(general, row)
			full = full || r.id == ""
			continue
		}
		if first {
			initial[r] = true
		}
		if claimed[r] == nil {
			list = append(list, r)
		}
		claimed[r] = append(claimed[r], row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, true, err
	}
	if !full && !work {
		return 0, true, nil
	}
	if full {
		for _, refType := range allKinds {
			ids, err := candidates(ctx, conn, refType, today)
			if err != nil {
				return 0, true, err
			}
			for _, id := range ids {
				if r := (ref{refType, id}); claimed[r] == nil {
					list = append(list, r)
				}
			}
		}
		pending, err := conn.Query(ctx, `SELECT ref_type, ref_id::text FROM due_dirty WHERE initial AND ref_id IS NOT NULL`)
		if err != nil {
			return 0, true, err
		}
		for pending.Next() {
			var r ref
			if err := pending.Scan(&r.refType, &r.id); err != nil {
				pending.Close()
				return 0, true, err
			}
			initial[r] = true
		}
		pending.Close()
		if err := pending.Err(); err != nil {
			return 0, true, err
		}
	}
	drop := func(rows []string) error {
		if len(rows) == 0 {
			return nil
		}
		_, err := conn.Exec(ctx, `DELETE FROM due_dirty WHERE ctid = ANY($1::text[]::tid[])`, rows)
		return err
	}
	// later: die Vormerkungen eines Vorgangs durch eine spätere ersetzen (ein Befehl: scheitert er, bleiben sie)
	later := func(r ref, first bool) error {
		_, err := conn.Exec(ctx, `WITH old AS (DELETE FROM due_dirty WHERE ref_type = $1 AND ref_id = $2::uuid)
			INSERT INTO due_dirty (ref_type, ref_id, at, initial) VALUES ($1, $2::uuid, now() + interval '`+retryAfter+`', $3)`,
			r.refType, r.id, first)
		return err
	}
	var errs []error // ein Vorgang mit Fehler hält die übrigen nicht auf
	lost := false    // etwas ist weder erledigt noch vorgemerkt: die Laufmarken bleiben stehen
	for _, r := range list {
		if ctx.Err() != nil {
			return changed, true, ctx.Err()
		}
		marker := done
		if !paket1(r.refType) {
			marker = done2
		}
		first := marker == "" || initial[r]
		ch, err := Reconcile(ctx, conn, r.refType, r.id, Options{Now: now, Initial: first})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", r.refType, r.id, err))
			if err := later(r, first); err != nil {
				errs = append(errs, err)
				lost = lost || claimed[r] == nil
			}
			continue
		}
		if ch.Changed {
			changed++
		}
		if err := drop(claimed[r]); err != nil {
			errs = append(errs, err)
		}
		if initial[r] {
			if _, err := conn.Exec(ctx, `DELETE FROM due_dirty WHERE initial AND ref_type = $1 AND ref_id = $2::uuid`, r.refType, r.id); err != nil {
				errs = append(errs, err)
			}
		}
	}
	// geplante Termine: nach jedem Lauf (Zuständige und Abwesenheiten)
	if err := pgx.BeginFunc(ctx, conn, func(vtx pgx.Tx) error { return ShiftVisits(ctx, vtx, nil, "", now) }); err != nil {
		errs = append(errs, fmt.Errorf("geplante Termine: %w", err))
		if err := later(ref{visitsRef, "00000000-0000-0000-0000-000000000000"}, false); err != nil {
			return changed, true, errors.Join(append(errs, err)...)
		}
	}
	if !lost { // sonst bleibt „alles prüfen“ stehen und der nächste Lauf gleicht erneut voll ab
		if err := drop(general); err != nil {
			errs = append(errs, err)
		}
	}
	if full && !lost {
		if _, err := conn.Exec(ctx, putSQL, fullKey, today); err != nil {
			return changed, true, err
		}
		for key, v := range map[string]string{initialKey: done, initial2Key: done2} {
			if v == "" {
				if _, err := conn.Exec(ctx, putSQL, key, today); err != nil {
					return changed, true, err
				}
			}
		}
	}
	return changed, true, errors.Join(errs...)
}

func candidates(ctx context.Context, q Querier, refType, today string) ([]string, error) {
	k := kinds[refType]
	rows, err := q.Query(ctx, `SELECT x.`+k.keyColumn()+`::text FROM `+k.table+` x WHERE `+k.open+` AND `+DaySQL(refType, "x")+` >= $1::date - 1 ORDER BY 1`, today)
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
