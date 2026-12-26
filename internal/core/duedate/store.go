package duedate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/assignees"
	"pdh/internal/core/workdays"
	"pdh/pkg/appsettings"
)

// Arten mit dieser Regel (Paket 2 ergänzt weitere in kinds). Störungen sind bewusst nicht dabei.
const (
	Ticket      = "ticket"
	Task        = "task"
	Maintenance = "maintenance_task"
	// Plan: nur für den von Hand bestätigten „nächsten Termin“ eines Wartungsplans.
	Plan = "maintenance_plan"
)

// Querier: Pool oder Transaktion.
type Querier = workdays.Querier

// Execer: Querier, der auch schreibt.
type Execer interface {
	Querier
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Beginner: Pool oder Transaktion (dort ein Sicherungspunkt).
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

type kind struct {
	table string
	// SQL-Ausdrücke über die Zeile x
	open, exempt, external string
	dateOnly               bool // due_date ist DATE
}

const openStates = `x.status::text IN ('open','in_progress','pending') AND x.archived_at IS NULL`

// runningStop: zu diesem Vorgang läuft gerade ein Stillstand.
const runningStop = `EXISTS (SELECT 1 FROM downtimes d WHERE d.planned_id = x.id AND d.ended_at IS NULL AND d.archived_at IS NULL)`

var kinds = map[string]kind{
	Ticket: {table: "tickets", open: openStates,
		exempt:   `x.plant_stopped OR ` + runningStop,
		external: `EXISTS (SELECT 1 FROM sync_links l WHERE l.ref_type = 'ticket' AND l.ref_id = x.id)`},
	Task: {table: "tasks", open: openStates, dateOnly: true,
		exempt: `x.stop_from IS NOT NULL OR ` + runningStop,
		// Kalibrieraufgaben folgen der Frist des Messmittels (Paket 2)
		external: `EXISTS (SELECT 1 FROM gauges g WHERE g.calib_task_id = x.id)`},
	Maintenance: {table: "maintenance_tasks", open: openStates,
		exempt: `x.stop_from IS NOT NULL OR ` + runningStop, external: `false`},
}

// DaySQL: der Kalendertag der Fälligkeit (Ortszeit) des Vorgangs <alias>, unabhängig von der Zone der Sitzung.
func DaySQL(refType, alias string) string {
	if kinds[refType].dateOnly {
		return alias + ".due_date"
	}
	return "pdh_local_day(" + alias + ".due_date)"
}

// Supported: für diese Art gilt die Regel.
func Supported(refType string) bool { _, ok := kinds[refType]; return ok }

type record struct {
	due                    *time.Time
	open, exempt, external bool
	manual                 bool // Wartung: due_manual
}

func load(ctx context.Context, q Querier, refType, id string, lock bool) (record, error) {
	k := kinds[refType]
	manual := "false"
	if refType == Maintenance {
		manual = "x.due_manual"
	}
	sql := `SELECT x.due_date, COALESCE(` + k.open + `, false), COALESCE(` + k.exempt + `, false), ` + k.external + `, ` + manual +
		` FROM ` + k.table + ` x WHERE x.id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE OF x`
	}
	var r record
	err := q.QueryRow(ctx, sql, id).Scan(&r.due, &r.open, &r.exempt, &r.external, &r.manual)
	return r, err
}

// People: zuständige Personen des Vorgangs (ohne Person: nur Gruppe oder niemand).
func People(ctx context.Context, q Execer, refType, id string) ([]string, error) {
	switch refType {
	case Ticket, Task:
		aq, ok := q.(assignees.Q)
		if !ok {
			return nil, fmt.Errorf("duedate: %T liest keine Zuständigen", q)
		}
		return assignees.List(ctx, aq, refType, id)
	case Maintenance:
		var u string
		err := q.QueryRow(ctx, `SELECT COALESCE(assigned_to::text, '') FROM maintenance_tasks WHERE id = $1::uuid`, id).Scan(&u)
		if err != nil || u == "" {
			return nil, err
		}
		return []string{u}, nil
	}
	return nil, nil
}

type entry struct {
	planned, set time.Time
	protected    bool
	confirmed    bool
}

func getEntry(ctx context.Context, q Querier, refType, id string) (*entry, error) {
	var e entry
	err := q.QueryRow(ctx, `SELECT planned_day, set_day, protected, confirmed_at IS NOT NULL FROM due_shifts
		WHERE ref_type = $1 AND ref_id = $2::uuid`, refType, id).Scan(&e.planned, &e.set, &e.protected, &e.confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	e.planned, e.set = Day(e.planned), Day(e.set)
	return &e, err
}

// Confirm merkt einen von Hand bestätigten Tag: er wird nie automatisch verschoben.
func Confirm(ctx context.Context, q Execer, refType, id string, day time.Time, userID string) error {
	_, err := q.Exec(ctx, `INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, confirmed_by, confirmed_at)
		VALUES ($1, $2::uuid, $3::date, $3::date, NULLIF($4, '')::uuid, now())
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, reason = '',
			protected = false, confirm_open = false, away = false, away_notified_at = NULL,
			confirmed_by = excluded.confirmed_by, confirmed_at = now(), updated_at = now()`,
		refType, id, Day(day).Format(iso), userID)
	return err
}

// recheck: ein ungeprüft gespeicherter Tag. Der Eintrag sorgt dafür, dass der Nachlauf ihn wie einen
// gerechneten Termin prüft (auch bei von Hand gesetzten Wartungsaufträgen).
func recheck(ctx context.Context, q Execer, refType, id string, day time.Time) error {
	_, err := q.Exec(ctx, `INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day)
		VALUES ($1, $2::uuid, $3::date, $3::date)
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, reason = '',
			protected = false, confirm_open = false, away = false, away_notified_at = NULL, confirmed_by = NULL,
			confirmed_at = NULL, updated_at = now()`, refType, id, Day(day).Format(iso))
	return err
}

// Forget löscht den Eintrag: der jetzige Termin ist der gerechnete.
func Forget(ctx context.Context, q Execer, refType, id string) error {
	_, err := q.Exec(ctx, `DELETE FROM due_shifts WHERE ref_type = $1 AND ref_id = $2::uuid`, refType, id)
	return err
}

// Options eines Abgleichs.
type Options struct {
	Cal     *Calendar // nil = laden
	Now     time.Time // Null = jetzt
	Quiet   bool      // beim Anlegen: kein Verlaufseintrag
	Initial bool      // Umstellung nach dem Update: Handtermine erkennen und stehen lassen
}

// Change: was der Abgleich getan hat (Changed=false: nichts).
type Change struct {
	Changed  bool
	Old, New time.Time
}

// Reconcile bringt die Fälligkeit eines Vorgangs auf den Stand der Regel. Wiederholbar: ein zweiter Lauf
// ändert nichts. Eigene Transaktion bzw. Sicherungspunkt; bei einem Fehler bleibt das Datum, wie es ist.
func Reconcile(ctx context.Context, db Beginner, refType, id string, o Options) (Change, error) {
	var ch Change
	if !Supported(refType) {
		return ch, nil
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		ch, err = reconcile(ctx, tx, refType, id, o)
		return err
	})
	if err != nil {
		return Change{}, err
	}
	return ch, nil
}

// Apply: Reconcile nach dem Anlegen oder nach dem Wegfall eines Grundes; ein Fehler wird nur protokolliert.
// Liefert den neuen Termin, wenn er sich geändert hat.
func Apply(ctx context.Context, db Beginner, refType, id string, quiet bool) (time.Time, bool) {
	ch, err := Reconcile(ctx, db, refType, id, Options{Quiet: quiet})
	if err != nil {
		log.Warn().Err(err).Str("bereich", "faelligkeit").Str("art", refType).Str("id", id).Msg("arbeitstag nicht geprüft, datum bleibt")
		return time.Time{}, false
	}
	return ch.New, ch.Changed
}

func reconcile(ctx context.Context, tx pgx.Tx, refType, id string, o Options) (Change, error) {
	var none Change
	rec, err := load(ctx, tx, refType, id, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, nil
	}
	if err != nil {
		return none, err
	}
	today := Day(o.Now)
	if !rec.open || rec.external || rec.due == nil || Day(*rec.due).Before(today) {
		return none, nil // erledigt, fremd oder schon überfällig: nie anfassen
	}
	due := Day(*rec.due)
	e, err := getEntry(ctx, tx, refType, id)
	if err != nil {
		return none, err
	}
	valid := e != nil && e.set.Equal(due) // sonst überholt
	if valid && (e.confirmed || e.protected) {
		return none, nil
	}
	if rec.exempt {
		// Maschinenstillstand: ein vorher verlegter Termin geht auf den gerechneten Tag zurück
		if !valid || e.planned.Equal(due) || e.planned.Before(today) {
			return none, nil
		}
		if err := write(ctx, tx, refType, id, rec, e.planned, o, "Maschinenstillstand: zurück auf den gerechneten Tag"); err != nil {
			return none, err
		}
		return Change{Changed: true, Old: due, New: e.planned}, Forget(ctx, tx, refType, id)
	}
	planned := due
	if valid {
		planned = e.planned
	}
	people, err := People(ctx, tx, refType, id)
	if err != nil {
		return none, err
	}
	cal := o.Cal
	if cal == nil {
		from, to := window(planned, today)
		if due.After(planned) { // auch den gesetzten Tag abdecken
			_, to = window(due, today)
		}
		if cal, err = Load(ctx, tx, from, to, nonNil(people)); err != nil {
			return none, err
		}
	}
	if !valid {
		hand := rec.manual
		if !hand && o.Initial {
			if hand, err = handInHistory(ctx, tx, refType, id); err != nil {
				return none, err
			}
		}
		if hand { // von Hand gesetzt: nie verschieben, an einem freien Tag „Bitte bestätigen“
			if !o.Initial {
				return none, nil
			}
			reason, _ := cal.Reason(due, people)
			_, err := tx.Exec(ctx, `INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason, protected, confirm_open)
				VALUES ($1, $2::uuid, $3::date, $3::date, $4, true, $5)
				ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day,
					reason = excluded.reason, protected = true, confirm_open = excluded.confirm_open, confirmed_at = NULL,
					confirmed_by = NULL, away = false, updated_at = now()`,
				refType, id, due.Format(iso), reason, reason != "")
			return none, err
		}
	}
	res := cal.Place(planned, due, people, today)
	if res.Planned.Before(today) && res.Day.Equal(due) && !res.Away {
		return none, nil // gerechneter Tag vorbei, der gesetzte geht noch: stehen lassen
	}
	change := !res.Day.Equal(due)
	if change {
		msg := "Fälligkeit auf einen Arbeitstag verlegt"
		if res.Day.Equal(res.Planned) {
			msg = "Fälligkeit zurück auf den gerechneten Tag"
		}
		if err := write(ctx, tx, refType, id, rec, res.Day, o, msg); err != nil {
			return none, err
		}
	}
	if !res.Shifted() && !res.Away {
		if e != nil {
			err = Forget(ctx, tx, refType, id)
		}
		return Change{Changed: change, Old: due, New: res.Day}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason, away)
		VALUES ($1, $2::uuid, $3::date, $4::date, $5, $6)
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day,
			reason = excluded.reason, away = excluded.away, protected = false, confirm_open = false, confirmed_at = NULL,
			confirmed_by = NULL, away_notified_at = CASE WHEN excluded.away THEN due_shifts.away_notified_at END, updated_at = now()
		WHERE (due_shifts.planned_day, due_shifts.set_day, due_shifts.reason, due_shifts.away, due_shifts.confirmed_at IS NULL)
			IS DISTINCT FROM (excluded.planned_day, excluded.set_day, excluded.reason, excluded.away, true)`,
		refType, id, res.Planned.Format(iso), res.Day.Format(iso), res.Reason, res.Away)
	return Change{Changed: change, Old: due, New: res.Day}, err
}

// write setzt die neue Fälligkeit (Uhrzeit bleibt), bei Wartung „anstehend ab“ dazu, schreibt den Verlauf und
// nimmt den Änderungshinweis wieder aus der Warteschlange (sonst Benachrichtigungsflut).
func write(ctx context.Context, tx pgx.Tx, refType, id string, rec record, day time.Time, o Options, message string) error {
	k := kinds[refType]
	var value any = OnDay(*rec.due, day)
	if k.dateOnly {
		value = day.Format(iso)
	}
	set := `due_date = $2, updated_at = now()`
	if refType == Maintenance {
		// der gerechnete Tag bleibt für den Rhythmus stehen
		set += `, planned_for = CASE WHEN plan_id IS NOT NULL THEN COALESCE(planned_for, pdh_local_day(due_date)) ELSE planned_for END`
	}
	if _, err := tx.Exec(ctx, `UPDATE `+k.table+` SET `+set+` WHERE id = $1::uuid`, id, value); err != nil {
		return err
	}
	if refType == Maintenance {
		if err := upcomingFrom(ctx, tx, id, day); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'update' AND created_at = now()
		AND fields <@ ARRAY['due_date','planned_for','upcoming_from']::text[]`, id); err != nil {
		return err
	}
	if o.Quiet {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message)
		VALUES ($1, $2::uuid, 'update', 'due_date', $3, $4, $5)`,
		refType, id, Day(*rec.due).Format("02.01.2006"), day.Format("02.01.2006"), message)
	return err
}

// upcomingFrom: „anstehend ab“ eines Auftrags aus einem Plan neu (Vorlauf in Arbeitstagen).
func upcomingFrom(ctx context.Context, tx pgx.Tx, id string, day time.Time) error {
	var lead int
	err := tx.QueryRow(ctx, `SELECT COALESCE(mp.lead_workdays,
			(SELECT value::int FROM app_settings WHERE key = $2 AND value ~ '^([0-9]|[1-5][0-9]|60)$'), $3)
		FROM maintenance_tasks mt JOIN maintenance_plans mp ON mp.id = mt.plan_id WHERE mt.id = $1::uuid`,
		id, appsettings.KeyMaintenanceLeadWorkdays, appsettings.DefaultMaintenanceLeadWorkdays).Scan(&lead)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	from, err := workdays.LeadDayQ(ctx, tx, day, lead)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE maintenance_tasks SET upcoming_from = $2::date WHERE id = $1::uuid`, id, from.Format(iso))
	return err
}

// handInHistory: stammt die letzte Änderung der Fälligkeit von einer Person (Kalender, Planer)?
func handInHistory(ctx context.Context, q Querier, refType, id string) (bool, error) {
	var yes bool
	err := q.QueryRow(ctx, `SELECT COALESCE(NOT u.is_system_user, false) FROM record_history h
		LEFT JOIN users u ON u.id = h.created_by
		WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND h.field_name IN ('due_date', 'Fälligkeit')
		ORDER BY h.created_at DESC, h.id DESC LIMIT 1`, refType, id).Scan(&yes)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return yes, err
}

// OpenSQL: Bedingung „Vorgang <alias> ist offen und nicht archiviert“ (für Listen).
func OpenSQL(alias string) string { return strings.ReplaceAll(openStates, "x.", alias+".") }
