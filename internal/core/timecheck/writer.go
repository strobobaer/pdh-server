package timecheck

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// rowInfo: die gesperrte Zeile einer Buchung.
type rowInfo struct {
	id, userID string
	start      time.Time
	end        *time.Time
}

// lockRow: Person ohne Sperre lesen → Lock(Person) → Zeile FOR UPDATE lesen → gehört sie noch
// derselben Person? owner == "" heißt jede Person, sonst ErrNotFound bei fremder Zeile.
func lockRow(ctx context.Context, tx pgx.Tx, id, owner string) (rowInfo, error) {
	if !isUUID(id) {
		return rowInfo{}, ErrNotFound
	}
	var uid string
	if err := tx.QueryRow(ctx, `SELECT user_id::text FROM time_entries WHERE id = $1::uuid`, id).Scan(&uid); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return rowInfo{}, ErrNotFound
		}
		return rowInfo{}, err
	}
	if owner != "" && !strings.EqualFold(uid, owner) {
		return rowInfo{}, ErrNotFound
	}
	if err := Lock(ctx, tx, uid); err != nil {
		return rowInfo{}, err
	}
	ri := rowInfo{id: id}
	if err := tx.QueryRow(ctx, `SELECT user_id::text, started_at, ended_at FROM time_entries WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&ri.userID, &ri.start, &ri.end); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return rowInfo{}, ErrNotFound
		}
		return rowInfo{}, err
	}
	if ri.userID != uid || (owner != "" && !strings.EqualFold(ri.userID, owner)) {
		return rowInfo{}, ErrNotFound
	}
	return ri, nil
}

// update schreibt Zeiten, Dauer und (falls gesetzt) die Beschreibung einer Zeile.
func update(ctx context.Context, tx pgx.Tx, id string, s time.Time, e *time.Time, desc *string) error {
	_, err := tx.Exec(ctx, `UPDATE time_entries SET started_at = $2, ended_at = $3, duration_min = $4,
		description = COALESCE($5::text, description) WHERE id = $1::uuid`, id, s, e, Minutes(s, e), desc)
	return database.Refused(err)
}

func (w *Writer) insert(ctx context.Context, tx pgx.Tx, e Entry, s time.Time, end *time.Time) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at, ended_at, duration_min,
			infrastructure_id, it_asset_id, target_kind, origin_via, pending, pending_from)
		VALUES (pdh_uuid_v7(), $1::uuid, $2::time_ref_type, $3::uuid, $4, $5, $6, $7,
			NULLIF($8::text, '')::uuid, NULLIF($9::text, '')::uuid, NULLIF($10::text, ''), $11, $12, NULLIF($13::text, '')::uuid)
		RETURNING id::text`,
		e.UserID, e.RefType, e.RefID, e.Description, s, end, Minutes(s, end),
		e.InfrastructureID, e.ITAssetID, e.TargetKind, e.OriginVia, e.Pending, e.PendingFrom).Scan(&id)
	return id, database.Refused(err)
}

// Create legt eine Buchung an. Strict: Überschneidung → Ablehnung; FitGap: auf die späteste freie
// Lücke kürzen, nichts frei → Result{Skipped: true} ohne Zeile. Mit StopRunning werden die
// laufenden Zeiten der Person beendet; sie gelten für die Vorprüfung schon als beendet, und alles,
// was in Go ablehnen kann, wird VOR dem Beenden geprüft. Kette und Anlegen laufen in einem
// SAVEPOINT: lehnt der Auslöser danach ab, bleibt keine beendete Zeit ohne neue Buchung zurück.
// Eine laufende Buchung (EndedAt nil) wird im Modus FitGap nicht verschoben: ist ihre Strecke ab
// dem Beginn belegt, wird nichts gebucht. FitEdit (von der Person korrigierte Zeit, z. B. vergessene
// Arbeit in der Anwesenheit): in die längste freie Strecke einpassen, nichts frei → *database.Refusal.
func (w *Writer) Create(ctx context.Context, tx pgx.Tx, e Entry, o Opts) (Result, error) {
	if o.Mode == FitEdit && o.StopRunning {
		return Result{}, errFitEditStopRunning
	}
	s, end := trunc(e.StartedAt), truncPtr(e.EndedAt)
	if err := validate(s, end, time.Now()); err != nil {
		return Result{}, err
	}
	// vor jedem Warten: gibt es das Ziel? Dann darf es nach dem Anlegen nicht verschwunden sein.
	seen := o.TargetSeen
	if !seen {
		var err error
		if seen, err = TargetSeen(ctx, tx, e.RefType, e.RefID); err != nil {
			return Result{}, err
		}
	}
	if err := Lock(ctx, tx, e.UserID); err != nil {
		return Result{}, err
	}
	var res Result
	ws, we := s, end
	switch o.Mode {
	case Strict:
		if err := precheck(ctx, tx, e.UserID, o.ActorID, "", s, end, o.StopRunning); err != nil {
			return Result{}, err
		}
	case FitEdit: // nie mit StopRunning (oben abgewiesen): laufende Zeiten zählen beim Einpassen als Belegung
		gs, ge, short, err := fitEdit(ctx, tx, e.UserID, o.ActorID, "", s, end)
		if err != nil {
			return Result{}, err
		}
		ws, we, res.Shortened = gs, ge, short
	default:
		gs, ge, short, ok, err := fit(ctx, tx, e.UserID, "", s, end, o.StopRunning)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			res.Skipped = true
		} else {
			ws, we, res.Shortened = gs, ge, short
		}
	}
	from, to := s, endOrNow(end)
	work := func(tx pgx.Tx) error {
		if o.StopRunning {
			st, sf, sto, err := stopChain(ctx, tx, e.UserID, nil, s)
			if err != nil {
				return err
			}
			res.Stopped = st
			if len(st) > 0 {
				from, to = minTime(from, sf), maxTime(to, sto)
			}
		}
		if res.Skipped {
			return nil
		}
		if w.beforeInsert != nil {
			w.beforeInsert()
		}
		id, err := w.insert(ctx, tx, e, ws, we)
		if err != nil {
			return err
		}
		if err := TargetGone(ctx, tx, seen, e.RefType, e.RefID); err != nil {
			return err
		}
		res.ID, res.StartedAt, res.EndedAt, res.Minutes = id, ws, we, minutesVal(ws, we)
		from, to = minTime(from, ws), maxTime(to, endOrNow(we))
		return nil
	}
	if err := inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		if err := work(sp); err != nil {
			return err
		}
		if res.Skipped && len(res.Stopped) == 0 {
			return nil
		}
		return w.afterWrite(ctx, sp, e.UserID, from, to)
	}); err != nil {
		return Result{}, err
	}
	return res, nil
}

// inSavepoint führt fn in einem SAVEPOINT aus: bei einem Fehler wird darauf zurückgerollt, sodass
// die äußere Transaktion ohne Teilzustand weiter benutzbar (auch bestätigbar) bleibt.
func inSavepoint(ctx context.Context, tx pgx.Tx, fn func(sp pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(sp); err != nil {
		_ = sp.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return sp.Commit(ctx)
}

// Change ändert Beginn, Ende und Beschreibung. Bleiben die Zeiten gleich (auch bei einer Altzeile
// mit Ende vor Beginn oder alter Überschneidung), wird nichts geprüft; nur geänderte Zeiten gehen
// durch die Vorprüfung (Strict), das Kürzen auf die Lücke (FitGap) bzw. das Einpassen in die längste
// freie Strecke (FitEdit; Result.Shortened = eingepasst, StartedAt/EndedAt = gebucht, nichts frei →
// *database.Refusal, die Zeile bleibt).
func (w *Writer) Change(ctx context.Context, tx pgx.Tx, id, owner string, c Change, o Opts) (Result, error) {
	if o.Mode == FitEdit && o.StopRunning {
		return Result{}, errFitEditStopRunning
	}
	ri, err := lockRow(ctx, tx, id, owner)
	if err != nil {
		return Result{}, err
	}
	ns, ne := trunc(c.StartedAt), truncPtr(c.EndedAt)
	from, to := ri.start, endOrNow(ri.end)
	res := Result{ID: id}
	// nur die Beschreibung (falls gesetzt) schreiben, die Zeiten bleiben – im SAVEPOINT samt Haken
	keepTimes := func() error {
		return inSavepoint(ctx, tx, func(sp pgx.Tx) error {
			if c.Description != nil {
				if _, err := sp.Exec(ctx, `UPDATE time_entries SET description = $2 WHERE id = $1::uuid`, id, *c.Description); err != nil {
					return database.Refused(err)
				}
			}
			return w.afterWrite(ctx, sp, ri.userID, from, to)
		})
	}
	if ns.Equal(ri.start) && samePtr(ne, ri.end) {
		if err := keepTimes(); err != nil {
			return Result{}, err
		}
		res.StartedAt, res.EndedAt, res.Minutes = ri.start, ri.end, minutesVal(ri.start, ri.end)
		return res, nil
	}
	if err := validate(ns, ne, time.Now()); err != nil {
		return Result{}, err
	}
	ws, we := ns, ne
	switch o.Mode {
	case Strict:
		if err := precheck(ctx, tx, ri.userID, o.ActorID, id, ns, ne, false); err != nil {
			return Result{}, err
		}
	case FitEdit:
		gs, ge, short, err := fitEdit(ctx, tx, ri.userID, o.ActorID, id, ns, ne)
		if err != nil {
			return Result{}, err
		}
		ws, we, res.Shortened = gs, ge, short
	default:
		gs, ge, short, ok, err := fit(ctx, tx, ri.userID, id, ns, ne, false)
		if err != nil {
			return Result{}, err
		}
		if !ok { // Zeit bleibt, wie sie ist; was nichts mit der Zeit zu tun hat, wird gespeichert
			if err := keepTimes(); err != nil {
				return Result{}, err
			}
			return Result{ID: id, StartedAt: ri.start, EndedAt: ri.end, Minutes: minutesVal(ri.start, ri.end), Skipped: true}, nil
		}
		ws, we, res.Shortened = gs, ge, short
	}
	if err := inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		if err := update(ctx, sp, id, ws, we, c.Description); err != nil {
			return err
		}
		return w.afterWrite(ctx, sp, ri.userID, minTime(from, ws), maxTime(to, endOrNow(we)))
	}); err != nil {
		return Result{}, err
	}
	res.StartedAt, res.EndedAt, res.Minutes = ws, we, minutesVal(ws, we)
	return res, nil
}

// Stop beendet eine laufende Zeit von Hand bei at: volle Dauer (keine Kappung auf die
// Regelarbeitszeit), auf die späteste freie Lücke gekürzt; ohne Lücke endet sie mit 0 Minuten
// (Skipped). Ältere laufende Zeiten derselben Person enden vorher als Kette.
func (w *Writer) Stop(ctx context.Context, tx pgx.Tx, id, owner string, at time.Time) (Result, error) {
	ri, err := lockRow(ctx, tx, id, owner)
	if err != nil {
		return Result{}, err
	}
	if ri.end != nil {
		return Result{}, ErrNotRunning
	}
	at = trunc(at)
	if at.Before(ri.start) {
		return Result{}, &database.Refusal{Msg: msgEndBeforeStart}
	}
	if at.After(time.Now().Add(futureTolerance)) {
		return Result{}, &database.Refusal{Msg: msgFuture}
	}
	var res Result
	if err := inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		chain, cf, ct, err := stopChain(ctx, sp, ri.userID, &runKey{id: id, start: ri.start}, ri.start)
		if err != nil {
			return err
		}
		res = Result{ID: id, Stopped: chain}
		from, to := ri.start, maxTime(at, time.Now()) // die Zeile lief: der Zeitraum reicht bis mindestens jetzt
		if len(chain) > 0 {
			from, to = minTime(from, cf), maxTime(to, ct)
		}
		gs, ge, short, ok, err := fit(ctx, sp, ri.userID, id, ri.start, &at, false)
		if err != nil {
			return err
		}
		if !ok {
			gs, ge, short, res.Skipped = ri.start, &ri.start, false, true
		}
		if err := update(ctx, sp, id, gs, ge, nil); err != nil {
			return err
		}
		res.StartedAt, res.EndedAt, res.Minutes, res.Shortened = gs, ge, minutesVal(gs, ge), short
		return w.afterWrite(ctx, sp, ri.userID, from, to)
	}); err != nil {
		return Result{}, err
	}
	return res, nil
}

// StopRunning beendet alle laufenden Zeiten der Person als Kette: jede ältere beim Beginn der
// nächsten, die letzte bei at. Kein Ende liegt hinter at; eine laufende Zeit, die erst nach at
// begonnen hat, endet bei ihrem Beginn mit 0 Minuten (Stopped.Skipped) – deshalb nur mit at = jetzt
// aufrufen. Eine vergessene Zeit (Ende mehr als StaleAfter nach dem Beginn) wird höchstens bis
// Beginn + Regelarbeitszeit gebucht, mit Vermerk. Terminal-Arbeit gehört nicht dazu.
func (w *Writer) StopRunning(ctx context.Context, tx pgx.Tx, userID string, at time.Time) ([]Stopped, error) {
	if err := Lock(ctx, tx, userID); err != nil {
		return nil, err
	}
	at = trunc(at)
	if err := validate(at, nil, time.Now()); err != nil { // nur die Zukunft: at liegt nie vor sich selbst
		return nil, err
	}
	var st []Stopped
	if err := inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		var from, to time.Time
		var err error
		st, from, to, err = stopChain(ctx, sp, userID, nil, at)
		if err != nil || len(st) == 0 {
			return err
		}
		return w.afterWrite(ctx, sp, userID, from, to)
	}); err != nil {
		return nil, err
	}
	return st, nil
}

// runKey: Stelle einer laufenden Zeile in der Reihenfolge (Beginn, Kennung).
type runKey struct {
	id    string
	start time.Time
}

// stopChain beendet die laufenden Zeiten der Person (bei before ≠ nil nur die älteren als diese
// Zeile) als Kette; die letzte endet bei lastEnd. Die Person ist schon gesperrt. Liefert den
// Zeitraum, den die Änderungen berühren (nur sinnvoll, wenn die Liste nicht leer ist).
func stopChain(ctx context.Context, tx pgx.Tx, userID string, before *runKey, lastEnd time.Time) ([]Stopped, time.Time, time.Time, error) {
	type run struct {
		id, desc string
		start    time.Time
	}
	var runs []run
	var rows pgx.Rows
	var err error
	if before == nil {
		rows, err = tx.Query(ctx, `SELECT id::text, started_at, COALESCE(description, '') FROM time_entries
			WHERE user_id = $1::uuid AND ended_at IS NULL ORDER BY started_at, id FOR UPDATE`, userID)
	} else {
		rows, err = tx.Query(ctx, `SELECT id::text, started_at, COALESCE(description, '') FROM time_entries
			WHERE user_id = $1::uuid AND ended_at IS NULL AND (started_at, id) < ($2::timestamptz, $3::uuid)
			ORDER BY started_at, id FOR UPDATE`, userID, before.start, before.id)
	}
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	for rows.Next() {
		var r run
		if err := rows.Scan(&r.id, &r.start, &r.desc); err != nil {
			rows.Close()
			return nil, time.Time{}, time.Time{}, err
		}
		runs = append(runs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	var out []Stopped
	now := time.Now()
	var from, to time.Time
	for i, r := range runs {
		e := lastEnd
		if i+1 < len(runs) {
			e = runs[i+1].start
		}
		if e.After(lastEnd) { // nichts ragt über den Endpunkt der Kette hinaus (Create: nie in die neue Buchung)
			e = lastEnd
		}
		if e.Before(r.start) {
			e = r.start
		}
		st := Stopped{ID: r.id}
		var desc *string
		if e.Sub(r.start) > StaleAfter {
			reg, err := RegularDayMinutes(ctx, tx, userID, r.start)
			if err != nil {
				return nil, time.Time{}, time.Time{}, err
			}
			if capEnd := r.start.Add(time.Duration(reg) * time.Minute); capEnd.Before(e) {
				e = capEnd
			}
			d := staleDescription(r.desc)
			desc = &d
			st.Stale, st.Regular = true, reg
		}
		gs, ge, short := r.start, &r.start, false
		if e.After(r.start) {
			a, b, s2, ok, err := fit(ctx, tx, userID, r.id, r.start, &e, false)
			if err != nil {
				return nil, time.Time{}, time.Time{}, err
			}
			if ok {
				gs, ge, short = a, b, s2
			}
		}
		st.Skipped = !ge.After(gs)
		if err := update(ctx, tx, r.id, gs, ge, desc); err != nil {
			return nil, time.Time{}, time.Time{}, err
		}
		st.StartedAt, st.EndedAt, st.Minutes, st.Shortened = gs, *ge, minutesVal(gs, ge), short
		out = append(out, st)
		if i == 0 {
			from, to = r.start, now
		}
		from, to = minTime(from, minTime(r.start, gs)), maxTime(to, maxTime(maxTime(*ge, e), now)) // lief bis jetzt
	}
	return out, from, to, nil
}

// Reopen nimmt das Beenden einer Zeit zurück (Assistent): Ende auf NULL und Dauer auf dur, nur
// wenn das Ende noch expectEnd ist (±1 ms). Passt es nicht mehr, geschieht nichts.
func (w *Writer) Reopen(ctx context.Context, tx pgx.Tx, id string, expectEnd time.Time, dur *int) error {
	ri, err := lockRow(ctx, tx, id, "")
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	return inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		tag, err := sp.Exec(ctx, `UPDATE time_entries SET ended_at = NULL, duration_min = $3
			WHERE id = $1::uuid AND ended_at IS NOT NULL AND ABS(EXTRACT(EPOCH FROM (ended_at - $2::timestamptz))) < 0.001`,
			id, expectEnd, dur)
		if err != nil {
			return database.Refused(err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return w.afterWrite(ctx, sp, ri.userID, ri.start, maxTime(expectEnd, time.Now()))
	})
}

// Delete löscht eine Buchung (owner leer = jede Person).
func (w *Writer) Delete(ctx context.Context, tx pgx.Tx, id, owner string) (Result, error) {
	ri, err := lockRow(ctx, tx, id, owner)
	if err != nil {
		return Result{}, err
	}
	if err := inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		if _, err := sp.Exec(ctx, `DELETE FROM time_entries WHERE id = $1::uuid`, id); err != nil {
			return database.Refused(err)
		}
		return w.afterWrite(ctx, sp, ri.userID, ri.start, endOrNow(ri.end))
	}); err != nil {
		return Result{}, err
	}
	return Result{ID: id, StartedAt: ri.start, EndedAt: ri.end, Minutes: minutesVal(ri.start, ri.end)}, nil
}

// Confirm bestätigt eine unbestätigte Buchung (pending = false).
func (w *Writer) Confirm(ctx context.Context, tx pgx.Tx, id, owner string) error {
	ri, err := lockRow(ctx, tx, id, owner)
	if err != nil {
		return err
	}
	return inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		tag, err := sp.Exec(ctx, `UPDATE time_entries SET pending = false WHERE id = $1::uuid AND pending`, id)
		if err != nil {
			return database.Refused(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return w.afterWrite(ctx, sp, ri.userID, ri.start, endOrNow(ri.end))
	})
}
