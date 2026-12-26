package duedate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/assignees"
	"pdh/internal/core/workdays"
	"pdh/pkg/appsettings"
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

type record struct {
	due                    *time.Time
	open, exempt, external bool
	manual                 bool // von Hand gesetzt: bei der Umstellung stehen lassen
	deadline               bool // nie nach hinten verlegen
}

func load(ctx context.Context, q Querier, refType, id string, lock bool) (record, error) {
	k := kinds[refType]
	sql := `SELECT ` + k.dueExpr() + `, COALESCE(` + k.open + `, false), COALESCE(` + orFalse(k.exempt) + `, false), ` + orFalse(k.external) +
		`, ` + orFalse(k.manual) + `, ` + orFalse(k.deadline) + ` FROM ` + k.table + ` x WHERE x.` + k.keyColumn() + ` = $1::uuid`
	if lock {
		sql += ` FOR UPDATE OF x`
	}
	var r record
	err := q.QueryRow(ctx, sql, id).Scan(&r.due, &r.open, &r.exempt, &r.external, &r.manual, &r.deadline)
	if err != nil || !r.open {
		return r, err
	}
	if check := openChecks[refType]; check != nil {
		r.open, err = check(ctx, q, id)
	}
	return r, err
}

// People: zuständige Personen des Vorgangs (ohne Person: nur Gruppe oder niemand).
func People(ctx context.Context, q Execer, refType, id string) ([]string, error) {
	k, ok := kinds[refType]
	if !ok {
		return nil, nil
	}
	if k.assignees != "" {
		aq, ok := q.(assignees.Q)
		if !ok {
			return nil, fmt.Errorf("duedate: %T liest keine Zuständigen", q)
		}
		return assignees.List(ctx, aq, k.assignees, id)
	}
	var u string
	err := q.QueryRow(ctx, `SELECT COALESCE((`+k.people+`)::text, '')`, id).Scan(&u)
	if err != nil || u == "" {
		return nil, err
	}
	return []string{u}, nil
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
	By      string    // wer geändert hat ("" = der Nachlauf)
	// Computed: den Termin hat niemand gewählt (Vorgabe), auch bei Arten, die sonst als Handtermin gelten.
	Computed bool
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

// ApplyDefault legt eine Vorgabe, die niemand gewählt hat (Wiedervorlage am Terminal), ohne Nachfrage an einen
// Arbeitstag. Wie Apply; Fehler werden nur protokolliert.
func ApplyDefault(ctx context.Context, db Beginner, refType, id string) (time.Time, bool) {
	ch, err := Reconcile(ctx, db, refType, id, Options{Computed: true})
	if err != nil {
		log.Warn().Err(err).Str("bereich", "faelligkeit").Str("art", refType).Str("id", id).Msg("arbeitstag nicht geprüft, datum bleibt")
		return time.Time{}, false
	}
	return ch.New, ch.Changed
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
	if kinds[refType].derived {
		return reconcileDerived(ctx, tx, refType, id, due, e, o)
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
		hand := rec.manual && !o.Computed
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
	if rec.deadline && !planned.Before(today) && res.Day.After(res.Planned) {
		res.Day = res.Planned // die Frist rückt nie nach hinten
	}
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
	return Change{Changed: change, Old: due, New: res.Day}, putShift(ctx, tx, refType, id, res)
}

// putShift merkt den verlegten Termin (ein unveränderter Eintrag bleibt, wie er ist).
func putShift(ctx context.Context, tx pgx.Tx, refType, id string, res Result) error {
	_, err := tx.Exec(ctx, `INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason, away)
		VALUES ($1, $2::uuid, $3::date, $4::date, $5, $6)
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day,
			reason = excluded.reason, away = excluded.away, protected = false, confirm_open = false, confirmed_at = NULL,
			confirmed_by = NULL, away_notified_at = CASE WHEN excluded.away THEN due_shifts.away_notified_at END, updated_at = now()
		WHERE (due_shifts.planned_day, due_shifts.set_day, due_shifts.reason, due_shifts.away, due_shifts.confirmed_at IS NULL)
			IS DISTINCT FROM (excluded.planned_day, excluded.set_day, excluded.reason, excluded.away, true)`,
		refType, id, res.Planned.Format(iso), res.Day.Format(iso), res.Reason, res.Away)
	return err
}

// reconcileDerived: die Frist (due) bleibt, wie sie ist; nur der Arbeitstag davor steht in due_shifts und gilt,
// solange planned_day noch die Frist ist. Nie nach der Frist.
func reconcileDerived(ctx context.Context, tx pgx.Tx, refType, id string, due time.Time, e *entry, o Options) (Change, error) {
	var none Change
	today := Day(o.Now)
	valid := e != nil && e.planned.Equal(due)
	current := due
	if valid {
		current = e.set
	}
	if valid && (e.confirmed || current.Before(today)) {
		return none, nil // bestätigt bzw. der verlegte Tag ist schon vorbei
	}
	people, err := People(ctx, tx, refType, id)
	if err != nil {
		return none, err
	}
	cal := o.Cal
	if cal == nil {
		from, to := window(due, today)
		if cal, err = Load(ctx, tx, from, to, nonNil(people)); err != nil {
			return none, err
		}
	}
	res := cal.Resolve(due, people, today)
	if res.Day.After(due) {
		res.Day = due
	}
	change := !res.Day.Equal(current)
	if change {
		msg := "Termin auf einen Arbeitstag vor der Frist verlegt"
		if res.Day.Equal(due) {
			msg = "Termin wieder am Tag der Frist"
		}
		if err := Follow(ctx, tx, refType, id, current, res.Day); err != nil {
			return none, err
		}
		if err := history(ctx, tx, refType, id, current, res.Day, o, msg); err != nil {
			return none, err
		}
	}
	if !res.Shifted() && !res.Away {
		if e != nil {
			err = Forget(ctx, tx, refType, id)
		}
		return Change{Changed: change, Old: current, New: res.Day}, err
	}
	return Change{Changed: change, Old: current, New: res.Day}, putShift(ctx, tx, refType, id, res)
}

// Follow: die offene Kalibrieraufgabe zieht mit, solange sie noch auf dem bisherigen Termin steht.
func Follow(ctx context.Context, tx pgx.Tx, refType, id string, from, to time.Time) error {
	if refType != Gauge {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE tasks t SET due_date = $3::date, updated_at = now() FROM gauges g
		WHERE g.id = $1::uuid AND t.id = g.calib_task_id AND t.due_date = $2::date AND t.status::text NOT IN ('resolved', 'closed')`,
		id, from.Format(iso), to.Format(iso))
	return err
}

// history schreibt den Verlaufseintrag beim Datensatz bzw. seinem Stamm (ohne Eintrag: keiner).
func history(ctx context.Context, tx pgx.Tx, refType, id string, from, to time.Time, o Options, message string) error {
	k := kinds[refType]
	if o.Quiet || k.history == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		SELECT h.ref_type, h.ref_id, 'update', $2, $3, $4, $5, NULLIF($6, '')::uuid FROM (`+k.history+`) h(ref_type, ref_id)`,
		id, k.field(), from.Format("02.01.2006"), to.Format("02.01.2006"), message, o.By)
	return err
}

// History: Verlaufseintrag zu einer Änderung durch eine Person.
func History(ctx context.Context, tx pgx.Tx, refType, id string, from, to time.Time, userID, message string) error {
	return history(ctx, tx, refType, id, from, to, Options{By: userID}, message)
}

// EffectiveDay: der Tag, an dem etwas ansteht – bei abgeleiteten Arten der Arbeitstag vor der Frist, sonst die
// Fälligkeit selbst. Null ohne Termin.
func EffectiveDay(ctx context.Context, q Querier, refType, id string) (time.Time, error) {
	rec, err := load(ctx, q, refType, id, false)
	if err != nil || rec.due == nil {
		return time.Time{}, err
	}
	due := Day(*rec.due)
	if !kinds[refType].derived {
		return due, nil
	}
	e, err := getEntry(ctx, q, refType, id)
	if err != nil {
		return time.Time{}, err
	}
	if e != nil && e.planned.Equal(due) {
		return e.set, nil
	}
	return due, nil
}

// RhythmBase: ab welchem Tag der nächste Termin nach einer Durchführung am done zählt. Wurde zwischen dem
// verlegten Tag und der Frist erledigt, zählt die Frist – sonst wanderte der Termin mit jedem Mal nach vorn.
// Vor dem Ändern der Frist in derselben Transaktion aufrufen. done behält seine Zeitzone.
func RhythmBase(ctx context.Context, q Querier, refType, id string, done time.Time) (time.Time, error) {
	rec, err := load(ctx, q, refType, id, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return done, nil
	}
	if err != nil || rec.due == nil {
		return done, err
	}
	e, err := getEntry(ctx, q, refType, id)
	if err != nil {
		return done, err
	}
	due, d := Day(*rec.due), done.Format(iso)
	if e == nil || e.confirmed || !e.planned.Equal(due) || d < e.set.Format(iso) || d >= due.Format(iso) {
		return done, nil
	}
	return time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, done.Location()), nil
}

// write setzt die neue Fälligkeit (Uhrzeit bleibt), bei Wartung „anstehend ab“ dazu, schreibt den Verlauf und
// nimmt den Änderungshinweis wieder aus der Warteschlange (sonst Benachrichtigungsflut).
func write(ctx context.Context, tx pgx.Tx, refType, id string, rec record, day time.Time, o Options, message string) error {
	k := kinds[refType]
	if err := SetDue(ctx, tx, refType, id, rec.due, day); err != nil {
		return err
	}
	if refType == Maintenance {
		if err := upcomingFrom(ctx, tx, id, day); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'update' AND created_at = now()
		AND fields <@ $2::text[]`, id, k.columns()); err != nil {
		return err
	}
	return history(ctx, tx, refType, id, Day(*rec.due), day, o, message)
}

// SetDue schreibt die Fälligkeit eines Vorgangs auf den Tag day; old (kann fehlen) liefert die Uhrzeit. Nicht
// für abgeleitete Arten (die Frist bleibt).
func SetDue(ctx context.Context, q Execer, refType, id string, old *time.Time, day time.Time) error {
	k, ok := kinds[refType]
	if !ok || k.derived {
		return fmt.Errorf("duedate: %s hat keine eigene Fälligkeit", refType)
	}
	var value any = day.Format(iso)
	if !k.dateOnly {
		t := Day(day).Add(12 * time.Hour)
		if old != nil {
			t = *old
		}
		value = OnDay(t, Day(day))
	}
	set := k.write
	if set == "" {
		set = `due_date = $2, updated_at = now()`
	}
	if refType == Maintenance {
		// der gerechnete Tag bleibt für den Rhythmus stehen
		set += `, planned_for = CASE WHEN plan_id IS NOT NULL THEN COALESCE(planned_for, pdh_local_day(due_date)) ELSE planned_for END`
	}
	_, err := q.Exec(ctx, `UPDATE `+k.table+` SET `+set+` WHERE `+k.keyColumn()+` = $1::uuid`, id, value)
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
