//go:build integration

package timecheck

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// uuid: Kennung eines echten Tickets – gebucht wird nur auf Vorgänge, die es gibt (TargetGone).
func (e *env) uuid() string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `WITH u AS (INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			SELECT x, x || '@x', 'x', 'T', 'U', 'viewer', '', '' FROM (SELECT 'zz-tk-' || gen_random_uuid()) y(x) RETURNING id)
		INSERT INTO tickets (title, created_by) SELECT 'zz Zeitprüfung', id FROM u RETURNING id::text`).Scan(&id))
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `WITH t AS (DELETE FROM tickets WHERE id = $1::uuid RETURNING created_by) DELETE FROM users WHERE id IN (SELECT created_by FROM t)`, id) })
	return id
}

func (e *env) entry(uid string, s time.Time, end *time.Time) Entry {
	return Entry{UserID: uid, RefType: "ticket", RefID: e.uuid(), StartedAt: s, EndedAt: end, Description: ""}
}

func (e *env) count(uid string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid`, uid).Scan(&n))
	return n
}

type dbRow struct {
	start   time.Time
	end     *time.Time
	dur     *int
	desc    string
	pending bool
}

func (e *env) row(id string) dbRow {
	e.t.Helper()
	var r dbRow
	e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at, duration_min, COALESCE(description, ''), pending FROM time_entries WHERE id = $1::uuid`, id).
		Scan(&r.start, &r.end, &r.dur, &r.desc, &r.pending))
	return r
}

// legacy legt Altdaten an, die der Auslöser heute ablehnt: e.add schreibt in f in EINE Transaktion mit
// SET LOCAL session_replication_role = replica – der Auslöser ist nur dort aus, andere Testprozesse sehen ihn nie
// abgeschaltet (P4; der Labor-Benutzer ist Superuser). Nur gültige Bezüge schreiben: auch Fremdschlüssel prüft
// PostgreSQL in dieser Rolle nicht.
func (e *env) legacy(f func()) {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck
	_, err = tx.Exec(e.ctx, `SET LOCAL session_replication_role = replica`)
	e.must(err)
	e.old = tx
	defer func() { e.old = nil }()
	f()
	e.must(tx.Commit(e.ctx))
}

func (e *env) writer() *Writer { return New(e.pool) }

func (e *env) create(w *Writer, en Entry, o Opts) (Result, error) {
	var res Result
	err := w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		res, err = w.Create(e.ctx, tx, en, o)
		return err
	})
	return res, err
}

func TestCreateStrictOwnText(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("cs-own")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	_, err := e.create(w, e.entry(u, e.day(1, 11, 0), tp(e.day(1, 12, 0))), Opts{})
	rf := refusal(t, err)
	if !strings.HasPrefix(rf.Msg, "Die Zeit überschneidet sich mit deiner Buchung von ") || !strings.HasSuffix(rf.Msg, "10:00 bis 11:30.") {
		t.Errorf("Text: %q", rf.Msg)
	}
	if e.count(u) != 1 {
		t.Error("keine neue Zeile erwartet")
	}
	// laufende Zeit
	u2 := e.user("cs-own2")
	e.must(e.add(u2, e.day(1, 8, 0), nil))
	_, err = e.create(w, e.entry(u2, e.day(1, 9, 0), tp(e.day(1, 10, 0))), Opts{ActorID: u2})
	rf = refusal(t, err)
	if !strings.HasPrefix(rf.Msg, "Die Zeit überschneidet sich mit deiner laufenden Zeit seit ") || !strings.HasSuffix(rf.Msg, "08:00 – bitte sie zuerst beenden.") {
		t.Errorf("laufend: %q", rf.Msg)
	}
	// Terminal
	u3 := e.user("cs-own3")
	now := time.Now()
	_, err = e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2)`, u3, now.Add(-time.Hour))
	e.must(err)
	_, err = e.create(w, e.entry(u3, now.Add(-30*time.Minute), tp(now)), Opts{})
	rf = refusal(t, err)
	if !strings.HasPrefix(rf.Msg, "Die Zeit überschneidet sich mit deiner laufenden Arbeit am Terminal seit ") || !strings.HasSuffix(rf.Msg, " – bitte sie zuerst am Terminal beenden.") {
		t.Errorf("Terminal: %q", rf.Msg)
	}
}

func TestCreateStrictOtherPersonText(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u, actor := e.user("co-p"), e.user("co-a")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	_, err := e.create(w, e.entry(u, e.day(1, 11, 0), tp(e.day(1, 12, 0))), Opts{ActorID: actor})
	rf := refusal(t, err)
	if !strings.HasPrefix(rf.Msg, "Bei T U überschneidet sich die Zeit mit einer Buchung von ") || !strings.HasSuffix(rf.Msg, "10:00 bis 11:30.") {
		t.Errorf("Text: %q", rf.Msg)
	}
	e.must(e.add(actor, e.day(1, 8, 0), nil))
	u2 := e.user("co-p2")
	e.must(e.add(u2, e.day(1, 8, 0), nil))
	_, err = e.create(w, e.entry(u2, e.day(1, 9, 0), tp(e.day(1, 10, 0))), Opts{ActorID: actor})
	rf = refusal(t, err)
	if !strings.HasPrefix(rf.Msg, "Bei T U überschneidet sich die Zeit mit einer laufenden Zeit seit ") || strings.Contains(rf.Msg, "bitte") {
		t.Errorf("laufend: %q", rf.Msg)
	}
	if e.count(u) != 1 {
		t.Error("keine neue Zeile erwartet")
	}
}

func TestCreateFitGap(t *testing.T) {
	e := newEnv(t)
	w := e.writer()

	u := e.user("fg-full")
	res, err := e.create(w, e.entry(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))), Opts{Mode: FitGap})
	e.must(err)
	if res.Skipped || res.Shortened || res.Minutes != 60 || res.ID == "" {
		t.Errorf("volle Lücke: %+v", res)
	}

	u2 := e.user("fg-half")
	e.must(e.add(u2, e.day(1, 10, 30), nil))
	res, err = e.create(w, e.entry(u2, e.day(1, 10, 0), tp(e.day(1, 11, 0))), Opts{Mode: FitGap})
	e.must(err)
	if res.Skipped || !res.Shortened || res.Minutes != 30 {
		t.Errorf("halbe Lücke: %+v", res)
	}
	if r := e.row(res.ID); !r.start.Equal(e.day(1, 10, 0)) || r.end == nil || !r.end.Equal(e.day(1, 10, 30)) {
		t.Errorf("gespeichert: %+v", r)
	}

	u3 := e.user("fg-none")
	e.must(e.add(u3, e.day(1, 9, 0), tp(e.day(1, 12, 0))))
	res, err = e.create(w, e.entry(u3, e.day(1, 10, 0), tp(e.day(1, 11, 0))), Opts{Mode: FitGap})
	e.must(err)
	if !res.Skipped || res.ID != "" {
		t.Errorf("keine Lücke: %+v", res)
	}
	if e.count(u3) != 1 {
		t.Error("keine Zeile erwartet")
	}
}

func TestStartStopsRunning(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("ss")
	now := time.Now()
	e.must(e.add(u, now.Add(-time.Hour), nil))
	res, err := e.create(w, e.entry(u, now, nil), Opts{StopRunning: true})
	e.must(err)
	if len(res.Stopped) != 1 {
		t.Fatalf("Stopped: %+v", res.Stopped)
	}
	st := res.Stopped[0]
	if st.Minutes != 60 || st.Stale || st.Skipped || !st.EndedAt.Equal(trunc(now)) {
		t.Errorf("beendete Zeit: %+v", st)
	}
	var running int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, u).Scan(&running))
	if running != 1 || res.EndedAt != nil {
		t.Errorf("laufend: %d, Ergebnis %+v", running, res)
	}
}

func TestStopRunningChain(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("chain")
	now := time.Now()
	base := now.Add(-5 * time.Hour)
	e.legacy(func() {
		for i := 0; i < 3; i++ {
			e.must(e.add(u, base.Add(time.Duration(i)*time.Hour), nil))
		}
	})
	var st []Stopped
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		st, err = w.StopRunning(e.ctx, tx, u, now)
		return err
	}))
	if len(st) != 3 {
		t.Fatalf("Stopped: %+v", st)
	}
	want := []int{60, 60, 180}
	for i, s := range st {
		if s.Minutes != want[i] || s.Stale || s.Skipped {
			t.Errorf("Zeile %d: %+v", i, s)
		}
	}
	if !st[0].EndedAt.Equal(trunc(base.Add(time.Hour))) || !st[2].EndedAt.Equal(trunc(now)) {
		t.Errorf("Enden: %v %v", st[0].EndedAt, st[2].EndedAt)
	}
	if e.count(u) != 3 {
		t.Error("nichts darf gelöscht werden")
	}
}

// P5 (C4.w5): Bestand von vor dem Update – zwei laufende Zeiten derselben Person. Der erste Stopp von Hand löst ihn
// ohne Ablehnung auf, egal welche der beiden gestoppt wird (der erste Start: TestStopRunningChain).
func TestStopLegacyParallelRunning(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	now := time.Now()
	older, younger := trunc(now.Add(-3*time.Hour)), trunc(now.Add(-time.Hour))
	setup := func(name string) (u, oldID, youngID string) {
		u = e.user(name)
		e.legacy(func() {
			e.must(e.add(u, older, nil))
			e.must(e.add(u, younger, nil))
		})
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid AND started_at = $2`, u, older).Scan(&oldID))
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid AND started_at = $2`, u, younger).Scan(&youngID))
		return
	}
	stop := func(id, u string) (Result, error) {
		var res Result
		err := w.InTx(e.ctx, func(tx pgx.Tx) error {
			var err error
			res, err = w.Stop(e.ctx, tx, id, u, now)
			return err
		})
		return res, err
	}
	running := func(u string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, u).Scan(&n))
		return n
	}

	// die jüngere gestoppt: die ältere endet als Kette bei ihrem Beginn
	u, oldID, youngID := setup("plr-young")
	res, err := stop(youngID, u)
	if err != nil {
		t.Fatalf("jüngere stoppen: %v", err)
	}
	if len(res.Stopped) != 1 || res.Stopped[0].ID != oldID || !res.Stopped[0].EndedAt.Equal(younger) || res.Minutes != minutesVal(younger, tp(trunc(now))) {
		t.Errorf("jüngere: %+v", res)
	}
	if running(u) != 0 {
		t.Error("es läuft noch eine Zeit")
	}

	// die ältere gestoppt: endet vor der jüngeren (die laufende belegt ab ihrem Beginn), die jüngere läuft weiter
	u, oldID, _ = setup("plr-old")
	res, err = stop(oldID, u)
	if err != nil {
		t.Fatalf("ältere stoppen: %v", err)
	}
	if res.Skipped || res.EndedAt == nil || res.EndedAt.After(younger) || !res.StartedAt.Equal(older) {
		t.Errorf("ältere: %+v", res)
	}
	if running(u) != 1 {
		t.Error("die jüngere muss weiterlaufen")
	}
}

func TestStopRunningStaleRegular(t *testing.T) {
	e := newEnv(t)
	e.keepRegular()
	e.setRegular("450")
	w := e.writer()
	u := e.user("stale450")
	start := e.day(3, 7, 0)
	e.must(e.add(u, start, nil))
	var st []Stopped
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		st, err = w.StopRunning(e.ctx, tx, u, time.Now())
		return err
	}))
	if len(st) != 1 || !st[0].Stale || st[0].Regular != 450 || st[0].Minutes != 450 || st[0].Skipped {
		t.Fatalf("Stopped: %+v", st)
	}
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	r := e.row(id)
	if r.end == nil || !r.end.Equal(start.Add(450*time.Minute)) || r.dur == nil || *r.dur != 450 || !strings.HasSuffix(r.desc, StaleNote) {
		t.Errorf("Zeile: %+v", r)
	}
}

func TestStopRunningStaleDefault(t *testing.T) {
	e := newEnv(t)
	e.keepRegular()
	_, err := e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = 'time_regular_day_minutes'`)
	e.must(err)
	w := e.writer()
	u := e.user("stale480")
	e.must(e.add(u, e.day(2, 7, 0), nil))
	var st []Stopped
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		st, err = w.StopRunning(e.ctx, tx, u, time.Now())
		return err
	}))
	if len(st) != 1 || st[0].Minutes != 480 || st[0].Regular != 480 {
		t.Errorf("Stopped: %+v", st)
	}
}

func TestStopRunningStaleOvernightOnce(t *testing.T) {
	e := newEnv(t)
	e.keepRegular()
	e.setRegular("480")
	w := e.writer()
	u := e.user("overnight")
	e.must(e.add(u, e.day(2, 22, 0), nil)) // vorgestern 22:00: über zwei Mitternächte
	var st []Stopped
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		st, err = w.StopRunning(e.ctx, tx, u, time.Now())
		return err
	}))
	if len(st) != 1 || st[0].Minutes != 480 || !st[0].Stale || !st[0].EndedAt.Equal(e.day(2, 22, 0).Add(480*time.Minute)) {
		t.Errorf("Stopped: %+v", st)
	}
}

func TestStopRunningStaleNoGap(t *testing.T) {
	e := newEnv(t)
	e.keepRegular()
	e.setRegular("480")
	w := e.writer()
	u := e.user("nogap")
	e.legacy(func() {
		e.must(e.add(u, e.day(2, 8, 0), nil))
		e.must(e.add(u, e.day(2, 8, 0), tp(e.day(2, 16, 0))))
	})
	var st []Stopped
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		st, err = w.StopRunning(e.ctx, tx, u, time.Now())
		return err
	}))
	if len(st) != 1 || !st[0].Skipped || !st[0].Stale || st[0].Minutes != 0 {
		t.Fatalf("Stopped: %+v", st)
	}
	r := e.row(st[0].ID)
	if r.end == nil || !r.end.Equal(r.start) || r.dur == nil || *r.dur != 0 || !strings.HasSuffix(r.desc, StaleNote) {
		t.Errorf("Zeile: %+v", r)
	}
}

func TestStopRunningStaleChain(t *testing.T) {
	e := newEnv(t)
	e.keepRegular()
	e.setRegular("480")
	w := e.writer()
	u := e.user("stalechain")
	now := time.Now()
	older, younger := now.Add(-21*time.Hour), now.Add(-time.Hour)
	e.legacy(func() {
		e.must(e.add(u, older, nil))
		e.must(e.add(u, younger, nil))
	})
	var st []Stopped
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		st, err = w.StopRunning(e.ctx, tx, u, now)
		return err
	}))
	if len(st) != 2 {
		t.Fatalf("Stopped: %+v", st)
	}
	if !st[0].Stale || st[0].Minutes != 480 || !strings.HasSuffix(e.row(st[0].ID).desc, StaleNote) {
		t.Errorf("ältere: %+v", st[0])
	}
	if st[1].Stale || st[1].Minutes != 60 || !st[1].EndedAt.Equal(trunc(now)) {
		t.Errorf("jüngere: %+v", st[1])
	}
}

func TestStopManualFullDuration(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("manual")
	now := time.Now()
	e.must(e.add(u, now.Add(-20*time.Hour), nil))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	var res Result
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		res, err = w.Stop(e.ctx, tx, id, u, now)
		return err
	}))
	if res.Minutes != 1200 || res.Skipped || res.Shortened {
		t.Errorf("Ergebnis: %+v", res)
	}
	if r := e.row(id); strings.Contains(r.desc, StaleNote) || r.end == nil || r.dur == nil || *r.dur != 1200 {
		t.Errorf("Zeile: %+v", r)
	}
}

func TestStopFitGap(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	stop := func(id, uid string, at time.Time) Result {
		var res Result
		e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
			var err error
			res, err = w.Stop(e.ctx, tx, id, uid, at)
			return err
		}))
		return res
	}
	idOf := func(uid string) string {
		var id string
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, uid).Scan(&id))
		return id
	}

	u := e.user("sfg")
	e.legacy(func() {
		e.must(e.add(u, e.day(1, 9, 0), nil))
		e.must(e.add(u, e.day(1, 9, 30), tp(e.day(1, 9, 45))))
	})
	id := idOf(u)
	res := stop(id, u, e.day(1, 10, 0))
	if !res.Shortened || res.Skipped || res.Minutes != 15 || !res.StartedAt.Equal(e.day(1, 9, 45)) || res.EndedAt == nil || !res.EndedAt.Equal(e.day(1, 10, 0)) {
		t.Errorf("gekürzt: %+v", res)
	}
	if r := e.row(id); !r.start.Equal(e.day(1, 9, 45)) {
		t.Errorf("Zeile: %+v", r)
	}

	u2 := e.user("sfg2")
	e.legacy(func() {
		e.must(e.add(u2, e.day(1, 9, 0), nil))
		e.must(e.add(u2, e.day(1, 9, 0), tp(e.day(1, 10, 0))))
	})
	id2 := idOf(u2)
	res = stop(id2, u2, e.day(1, 10, 0))
	if !res.Skipped || res.Minutes != 0 {
		t.Errorf("ohne Lücke: %+v", res)
	}
	if r := e.row(id2); r.end == nil || !r.end.Equal(r.start) || r.dur == nil || *r.dur != 0 {
		t.Errorf("Zeile: %+v", r)
	}
	// läuft nicht mehr
	var err error
	err = w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Stop(e.ctx, tx, id2, u2, e.day(1, 10, 0))
		return err
	})
	if !errors.Is(err, ErrNotRunning) {
		t.Errorf("zweiter Stopp: %v", err)
	}
}

func TestStopRefusals(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("stoprf")
	now := time.Now()
	e.must(e.add(u, now.Add(-time.Hour), nil))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{now.Add(-2 * time.Hour), "Das Ende liegt vor dem Beginn."},
		{now.Add(10 * time.Minute), "Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."},
	} {
		err := w.InTx(e.ctx, func(tx pgx.Tx) error {
			_, err := w.Stop(e.ctx, tx, id, u, c.at)
			return err
		})
		if rf := refusal(t, err); rf.Msg != c.want {
			t.Errorf("Text: %q", rf.Msg)
		}
	}
}

func TestChangeLegacyNoTimeChange(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("legchg")
	e.legacy(func() { e.must(e.add(u, e.day(1, 15, 0), tp(e.day(1, 14, 0)))) })
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	txt := "neuer Text"
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 15, 0), EndedAt: tp(e.day(1, 14, 0)), Description: &txt}, Opts{})
		return err
	}))
	if r := e.row(id); r.desc != txt || !r.start.Equal(e.day(1, 15, 0)) || r.end == nil || !r.end.Equal(e.day(1, 14, 0)) {
		t.Errorf("Zeile: %+v", r)
	}
	// eine Änderung der Zeit wird geprüft
	err := w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 15, 0), EndedAt: tp(e.day(1, 14, 30))}, Opts{})
		return err
	})
	if rf := refusal(t, err); rf.Msg != "Das Ende liegt vor dem Beginn." {
		t.Errorf("Text: %q", rf.Msg)
	}
}

func TestChangeStrictAndFit(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("chg")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
	e.must(e.add(u, e.day(1, 12, 0), tp(e.day(1, 13, 0))))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid AND started_at = $2`, u, e.day(1, 12, 0)).Scan(&id))
	err := w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 10, 30), EndedAt: tp(e.day(1, 13, 0))}, Opts{})
		return err
	})
	refusal(t, err)
	var res Result
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		res, err = w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 10, 30), EndedAt: tp(e.day(1, 13, 0))}, Opts{Mode: FitGap})
		return err
	}))
	if !res.Shortened || res.Minutes != 120 || !res.StartedAt.Equal(e.day(1, 11, 0)) {
		t.Errorf("gekürzt: %+v", res)
	}
	var res2 Result
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		res2, err = w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 11, 30), EndedAt: tp(e.day(1, 12, 0))}, Opts{})
		return err
	}))
	if res2.Minutes != 30 || res2.Skipped {
		t.Errorf("frei: %+v", res2)
	}
}

func TestWriterRace(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("race")
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = w.InTx(e.ctx, func(tx pgx.Tx) error {
				_, err := w.Create(e.ctx, tx, e.entry(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))), Opts{})
				return err
			})
		}(i)
	}
	close(start)
	wg.Wait()
	ok, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case database.IsRefusal(err):
			refused++
		default:
			t.Errorf("unerwarteter Fehler: %v", err)
		}
	}
	if ok != 1 || refused != 1 || e.count(u) != 1 {
		t.Errorf("gelungen %d, abgelehnt %d, Zeilen %d", ok, refused, e.count(u))
	}
}

// Check (Vorprüfung) und Auslöser müssen dasselbe Urteil fällen.
func TestCheckMatchesTrigger(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	now := time.Now()
	type attempt struct {
		s time.Time
		e *time.Time
	}
	cases := []struct {
		name  string
		setup func(uid string)
		try   attempt
	}{
		{"frei", func(string) {}, attempt{e.day(1, 10, 0), tp(e.day(1, 11, 0))}},
		{"Ende vor Beginn", func(string) {}, attempt{e.day(1, 11, 0), tp(e.day(1, 10, 0))}},
		{"Beginn in der Zukunft", func(string) {}, attempt{now.Add(10 * time.Minute), nil}},
		{"Ende in der Zukunft", func(string) {}, attempt{now.Add(-time.Hour), tp(now.Add(10 * time.Minute))}},
		{"Ende knapp in der Zukunft", func(string) {}, attempt{now.Add(-time.Hour), tp(now.Add(4 * time.Minute))}},
		{"Überschneidung", func(u string) { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0)))) }, attempt{e.day(1, 10, 30), tp(e.day(1, 11, 30))}},
		{"aneinander (hinten)", func(u string) { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0)))) }, attempt{e.day(1, 11, 0), tp(e.day(1, 12, 0))}},
		{"aneinander (vorn)", func(u string) { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0)))) }, attempt{e.day(1, 9, 0), tp(e.day(1, 10, 0))}},
		{"umschließt", func(u string) { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0)))) }, attempt{e.day(1, 9, 0), tp(e.day(1, 12, 0))}},
		{"leere Zeit mitten in einer Buchung", func(u string) { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0)))) }, attempt{e.day(1, 10, 30), tp(e.day(1, 10, 30))}},
		{"laufende Zeit belegt", func(u string) { e.must(e.add(u, e.day(1, 8, 0), nil)) }, attempt{now.Add(-time.Hour), tp(now.Add(-30 * time.Minute))}},
		{"vor der laufenden Zeit", func(u string) { e.must(e.add(u, e.day(1, 8, 0), nil)) }, attempt{e.day(2, 7, 0), tp(e.day(1, 8, 0))}},
		{"laufend vor späterer Buchung", func(u string) { e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0)))) }, attempt{e.day(1, 9, 0), nil}},
		{"Terminal-Arbeit", func(u string) {
			_, err := e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2)`, u, now.Add(-time.Hour))
			e.must(err)
		}, attempt{now.Add(-30 * time.Minute), tp(now)}},
		{"vergessene Terminal-Arbeit", func(u string) {
			_, err := e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2)`, u, now.Add(-19*time.Hour))
			e.must(err)
		}, attempt{now.Add(-30 * time.Minute), tp(now)}},
		{"Altzeilen (leer, negativ) belegen nichts", func(u string) {
			e.legacy(func() {
				e.must(e.add(u, e.day(1, 10, 30), tp(e.day(1, 10, 30))))
				e.must(e.add(u, e.day(1, 11, 0), tp(e.day(1, 10, 0))))
			})
		}, attempt{e.day(1, 10, 0), tp(e.day(1, 11, 0))}},
		{"über Mitternacht", func(u string) { e.must(e.add(u, e.day(2, 22, 0), tp(e.day(1, 6, 0)))) }, attempt{e.day(1, 5, 0), tp(e.day(1, 7, 0))}},
	}
	for i, c := range cases {
		u := e.user("cm" + string(rune('a'+i)))
		c.setup(u)
		checkErr := w.Check(e.ctx, e.pool, e.entry(u, c.try.s, c.try.e), Opts{})
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		_, rawErr := tx.Exec(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, $3, 0)`, u, c.try.s, c.try.e)
		_ = tx.Rollback(e.ctx)
		if (checkErr != nil) != (rawErr != nil) {
			t.Errorf("%s: Check = %v, Auslöser = %v", c.name, checkErr, rawErr)
		}
		if checkErr != nil && !database.IsRefusal(checkErr) {
			t.Errorf("%s: Check liefert keine Ablehnung: %v", c.name, checkErr)
		}
	}
}

func TestAfterWriteCalled(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	type call struct {
		uid      string
		from, to time.Time
	}
	var calls []call
	w.SetAfterWrite(func(ctx context.Context, tx pgx.Tx, uid string, from, to time.Time) error {
		calls = append(calls, call{uid, from, to})
		return nil
	})
	u := e.user("aw")
	run := func(fn func(tx pgx.Tx) error) []call {
		calls = nil
		e.must(w.InTx(e.ctx, fn))
		return calls
	}
	one := func(name string, cs []call, from, to time.Time) {
		t.Helper()
		if len(cs) != 1 {
			t.Fatalf("%s: %d Aufrufe", name, len(cs))
		}
		if cs[0].uid != u || cs[0].from.After(from) || cs[0].to.Before(to) {
			t.Errorf("%s: %+v, erwartet Zeitraum mindestens %v bis %v", name, cs[0], from, to)
		}
	}

	var id string
	cs := run(func(tx pgx.Tx) error {
		res, err := w.Create(e.ctx, tx, e.entry(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))), Opts{})
		id = res.ID
		return err
	})
	one("Create", cs, e.day(1, 10, 0), e.day(1, 11, 0))

	cs = run(func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 10, 30), EndedAt: tp(e.day(1, 12, 0))}, Opts{})
		return err
	})
	one("Change", cs, e.day(1, 10, 0), e.day(1, 12, 0))

	var runID string
	run(func(tx pgx.Tx) error {
		res, err := w.Create(e.ctx, tx, e.entry(u, e.day(1, 13, 0), nil), Opts{})
		runID = res.ID
		return err
	})
	cs = run(func(tx pgx.Tx) error {
		_, err := w.Stop(e.ctx, tx, runID, u, e.day(1, 14, 0))
		return err
	})
	one("Stop", cs, e.day(1, 13, 0), e.day(1, 14, 0))

	cs = run(func(tx pgx.Tx) error {
		_, err := w.Delete(e.ctx, tx, id, u)
		return err
	})
	one("Delete", cs, e.day(1, 10, 30), e.day(1, 12, 0))

	var pid string
	run(func(tx pgx.Tx) error {
		en := e.entry(u, e.day(1, 15, 0), tp(e.day(1, 16, 0)))
		en.Pending = true
		res, err := w.Create(e.ctx, tx, en, Opts{})
		pid = res.ID
		return err
	})
	cs = run(func(tx pgx.Tx) error { return w.Confirm(e.ctx, tx, pid, u) })
	one("Confirm", cs, e.day(1, 15, 0), e.day(1, 16, 0))
	if e.row(pid).pending {
		t.Error("Confirm hat pending nicht gelöscht")
	}

	// ohne Haken
	w2 := e.writer()
	u2 := e.user("aw2")
	if _, err := e.create(w2, e.entry(u2, e.day(1, 10, 0), tp(e.day(1, 11, 0))), Opts{}); err != nil {
		t.Errorf("ohne Haken: %v", err)
	}
}

func TestOwnerGuard(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	owner, other := e.user("og-o"), e.user("og-x")
	e.must(e.add(owner, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, owner).Scan(&id))
	e.must(func() error {
		_, err := e.pool.Exec(e.ctx, `UPDATE time_entries SET pending = true WHERE id = $1::uuid`, id)
		return err
	}())
	txt := "fremd"
	ops := map[string]func(tx pgx.Tx) error{
		"Change": func(tx pgx.Tx) error {
			_, err := w.Change(e.ctx, tx, id, other, Change{StartedAt: e.day(1, 10, 0), EndedAt: tp(e.day(1, 11, 30)), Description: &txt}, Opts{})
			return err
		},
		"Stop": func(tx pgx.Tx) error { _, err := w.Stop(e.ctx, tx, id, other, e.day(1, 11, 0)); return err },
		"Delete": func(tx pgx.Tx) error {
			_, err := w.Delete(e.ctx, tx, id, other)
			return err
		},
		"Confirm": func(tx pgx.Tx) error { return w.Confirm(e.ctx, tx, id, other) },
	}
	for name, op := range ops {
		if err := w.InTx(e.ctx, op); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, erwartet ErrNotFound", name, err)
		}
	}
	r := e.row(id)
	if r.desc != "" || r.end == nil || !r.end.Equal(e.day(1, 11, 0)) || !r.pending {
		t.Errorf("Zeile verändert: %+v", r)
	}
	// owner "" = jede Person
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error { return w.Confirm(e.ctx, tx, id, "") }))
	if e.row(id).pending {
		t.Error("Confirm mit leerem owner hat nicht bestätigt")
	}
}

func TestSetAttrs(t *testing.T) {
	e := newEnv(t)
	u := e.user("attrs")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	// erst setzen (Tätigkeit, eine vorhandene Anlage), dann leeren – und die Spalten danach lesen (F15, C4.kl2)
	var act string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO cost_activities (number, name, created_by) VALUES ('ATTR', 'Attrs', $1::uuid) RETURNING id::text`, u).Scan(&act))
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, u)
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_activities WHERE id = $1::uuid`, act)
	})
	var infra string
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM infrastructure ORDER BY created_at LIMIT 1`).Scan(&infra)
	read := func() (a, i, cc string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(activity_id::text, ''), COALESCE(infrastructure_id::text, ''), COALESCE(cost_center_id::text, '')
			FROM time_entries WHERE id = $1::uuid`, id).Scan(&a, &i, &cc))
		return
	}
	e.must(SetActivity(e.ctx, e.pool, id, act))
	if infra != "" {
		e.must(SetInfra(e.ctx, e.pool, id, infra))
	}
	if a, i, _ := read(); a != act || i != infra {
		t.Fatalf("gesetzt: Tätigkeit %q Anlage %q, erwartet %q %q", a, i, act, infra)
	}
	e.must(SetActivity(e.ctx, e.pool, id, ""))
	e.must(SetInfra(e.ctx, e.pool, id, ""))
	if a, i, cc := read(); a != "" || i != "" || cc != "" {
		t.Errorf("nach dem Leeren: Tätigkeit %q Anlage %q Kostenstelle %q, erwartet leer", a, i, cc)
	}
}

func TestReopen(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("reopen")
	end := e.day(1, 11, 0)
	e.must(e.add(u, e.day(1, 10, 0), &end))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	// falsches Ende: nichts geschieht
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error { return w.Reopen(e.ctx, tx, id, e.day(1, 11, 30), nil) }))
	if e.row(id).end == nil {
		t.Error("falsches Ende darf nicht öffnen")
	}
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error { return w.Reopen(e.ctx, tx, id, end, nil) }))
	if r := e.row(id); r.end != nil || r.dur != nil {
		t.Errorf("nicht geöffnet: %+v", r)
	}
}

// Check und Create (mit StopRunning) müssen dasselbe Urteil fällen.
func TestCheckStopRunningMatchesCreate(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	now := time.Now()
	type tc struct {
		name  string
		setup func(u string)
		s     time.Time
		end   *time.Time
		mode  Mode
		want  bool // abgelehnt?
	}
	running := func(u string) { e.must(e.add(u, e.day(1, 8, 0), nil)) }
	cases := []tc{
		{"laufende Zeit wird beendet", running, e.day(1, 12, 0), tp(e.day(1, 13, 0)), Strict, false},
		{"laufende Zeit, FitGap", running, e.day(1, 12, 0), tp(e.day(1, 13, 0)), FitGap, false},
		{"Buchung belegt weiter", func(u string) {
			e.legacy(func() {
				e.must(e.add(u, e.day(1, 8, 0), nil))
				e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
			})
		}, e.day(1, 10, 30), tp(e.day(1, 11, 30)), Strict, true},
		{"Terminal-Arbeit wird nicht beendet", func(u string) {
			_, err := e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2)`, u, now.Add(-time.Hour))
			e.must(err)
		}, now.Add(-30 * time.Minute), tp(now), Strict, true},
	}
	for i, c := range cases {
		u := e.user("cr" + string(rune('a'+i)))
		c.setup(u)
		en := e.entry(u, c.s, c.end)
		checkErr := w.Check(e.ctx, e.pool, en, Opts{Mode: c.mode, StopRunning: true})
		_, createErr := e.create(w, en, Opts{Mode: c.mode, StopRunning: true})
		if (checkErr != nil) != c.want || (createErr != nil) != c.want {
			t.Errorf("%s: Check = %v, Create = %v, abgelehnt erwartet: %v", c.name, checkErr, createErr, c.want)
		}
	}
	// ohne StopRunning bleibt die bisherige Ablehnung mit wörtlichem Text
	u := e.user("cr-ohne")
	e.must(e.add(u, e.day(1, 8, 0), nil))
	err := w.Check(e.ctx, e.pool, e.entry(u, e.day(1, 12, 0), tp(e.day(1, 13, 0))), Opts{})
	rf := refusal(t, err)
	if !strings.HasPrefix(rf.Msg, "Die Zeit überschneidet sich mit deiner laufenden Zeit seit ") || !strings.HasSuffix(rf.Msg, "08:00 – bitte sie zuerst beenden.") {
		t.Errorf("Text: %q", rf.Msg)
	}
}

// Eine Ablehnung in Create mit StopRunning darf keine beendeten Zeiten hinterlassen, auch wenn
// der Aufrufer die äußere Transaktion danach bestätigt.
func TestCreateStopRunningRefusedNoPartialState(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("partial")
	e.legacy(func() {
		e.must(e.add(u, e.day(1, 8, 0), nil))
		e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
	})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = w.Create(e.ctx, tx, e.entry(u, e.day(1, 10, 30), tp(e.day(1, 11, 30))), Opts{StopRunning: true})
	refusal(t, err)
	e.must(tx.Commit(e.ctx))
	var running, total int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE ended_at IS NULL), count(*) FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&running, &total))
	if running != 1 || total != 2 {
		t.Errorf("laufend %d, Zeilen %d; erwartet 1 und 2", running, total)
	}
}

// AfterWrite meldet bei einer laufenden Zeile einen Zeitraum bis mindestens jetzt.
func TestAfterWriteRunningUntilNow(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	var got [][2]time.Time
	w.SetAfterWrite(func(ctx context.Context, tx pgx.Tx, uid string, from, to time.Time) error {
		got = append(got, [2]time.Time{from, to})
		return nil
	})
	u := e.user("awnow")
	var id string
	e.must(e.add(u, e.day(1, 13, 0), nil))
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&id))
	before := time.Now()
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Stop(e.ctx, tx, id, u, e.day(1, 14, 0))
		return err
	}))
	if len(got) != 1 || got[0][1].Before(before) || got[0][0].After(e.day(1, 13, 0)) {
		t.Errorf("Stop: %v, erwartet bis mindestens %v", got, before)
	}
	got = nil
	u2 := e.user("awnow2")
	e.must(e.add(u2, e.day(1, 13, 0), nil))
	before = time.Now()
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.StopRunning(e.ctx, tx, u2, e.day(1, 14, 0))
		return err
	}))
	if len(got) != 1 || got[0][1].Before(before) || got[0][0].After(e.day(1, 13, 0)) {
		t.Errorf("StopRunning: %v, erwartet bis mindestens %v", got, before)
	}
}

func TestLockCanonicalKey(t *testing.T) {
	e := newEnv(t)
	u := e.user("lockkey")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(Lock(e.ctx, tx, strings.ToUpper(u)))
	tx2, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx2.Rollback(e.ctx)
	var got bool
	e.must(tx2.QueryRow(e.ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('zeit:' || $1::uuid::text, 0))`, u).Scan(&got))
	if got {
		t.Error("Kennung in Großbuchstaben muss denselben Schlüssel sperren")
	}
}

func TestInTxPanicRollsBack(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("panic")
	func() {
		defer func() { _ = recover() }()
		_ = w.InTx(e.ctx, func(tx pgx.Tx) error {
			e.must(Lock(e.ctx, tx, u))
			panic("x")
		})
	}()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	var got bool
	e.must(tx.QueryRow(e.ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('zeit:' || $1::uuid::text, 0))`, u).Scan(&got))
	if !got {
		t.Error("Transaktion nach Panic noch offen")
	}
}

func TestChangeFitGapNoGapKeepsDescription(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("chgnogap")
	e.must(e.add(u, e.day(1, 9, 0), tp(e.day(1, 12, 0))))
	e.must(e.add(u, e.day(1, 13, 0), tp(e.day(1, 14, 0))))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid AND started_at = $2`, u, e.day(1, 13, 0)).Scan(&id))
	txt := "bleibt"
	var res Result
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		res, err = w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 10, 0), EndedAt: tp(e.day(1, 11, 0)), Description: &txt}, Opts{Mode: FitGap})
		return err
	}))
	r := e.row(id)
	if !res.Skipped || res.ID != id || r.desc != txt || !r.start.Equal(e.day(1, 13, 0)) {
		t.Errorf("Ergebnis %+v, Zeile %+v", res, r)
	}
}

// Zwei laufende Altzeiten (08:00 und 10:00), neue Buchung ab 09:00 mit StopRunning: die ältere endet
// um 09:00 (nicht um 10:00), die jüngere – sie begann nach dem gewünschten Beginn – bei ihrem
// eigenen Beginn mit 0 Minuten. Check und Create stimmen überein.
func TestCreateStopRunningBackdated(t *testing.T) {
	for _, mode := range []Mode{Strict, FitGap} {
		e := newEnv(t)
		w := e.writer()
		u := e.user("backdated")
		e.legacy(func() {
			e.must(e.add(u, e.day(1, 8, 0), nil))
			e.must(e.add(u, e.day(1, 10, 0), nil))
		})
		en := e.entry(u, e.day(1, 9, 0), tp(e.day(1, 9, 30)))
		if err := w.Check(e.ctx, e.pool, en, Opts{Mode: mode, StopRunning: true}); err != nil {
			t.Fatalf("Modus %v: Check: %v", mode, err)
		}
		res, err := e.create(w, en, Opts{Mode: mode, StopRunning: true})
		if err != nil {
			t.Fatalf("Modus %v: Create: %v", mode, err)
		}
		if len(res.Stopped) != 2 || res.Skipped || res.Minutes != 30 {
			t.Fatalf("Modus %v: %+v", mode, res)
		}
		if st := res.Stopped[0]; st.Minutes != 60 || !st.EndedAt.Equal(e.day(1, 9, 0)) {
			t.Errorf("Modus %v, ältere: %+v", mode, st)
		}
		if st := res.Stopped[1]; st.Minutes != 0 || !st.EndedAt.Equal(e.day(1, 10, 0)) || !st.Skipped {
			t.Errorf("Modus %v, jüngere: %+v", mode, st)
		}
	}
}

// Eine Ablehnung des Auslösers NACH der Vorprüfung rollt Kette und Anlegen auf den SAVEPOINT
// zurück; die äußere Transaktion darf bestätigt werden.
func TestCreateStopRunningSavepointRollback(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("savepoint")
	now := time.Now()
	e.must(e.add(u, now.Add(-5*time.Hour), nil))
	w.beforeInsert = func() { // Terminal-Arbeit beginnt, nachdem die Vorprüfung ja gesagt hat
		_, err := e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2)`, u, now.Add(-time.Hour))
		e.must(err)
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = w.Create(e.ctx, tx, e.entry(u, now.Add(-30*time.Minute), tp(now)), Opts{StopRunning: true})
	rf := refusal(t, err)
	if !strings.Contains(rf.Msg, "laufenden Arbeit am Terminal") {
		t.Errorf("Text: %q", rf.Msg)
	}
	e.must(tx.Commit(e.ctx))
	var running, total int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE ended_at IS NULL), count(*) FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&running, &total))
	if running != 1 || total != 1 {
		t.Errorf("laufend %d, Zeilen %d; erwartet 1 und 1", running, total)
	}
}

// StopRunning mit einem at, das abgelehnt wird, hinterlässt keine beendete Zeit.
func TestStopRunningRefusedNoPartialState(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("srpartial")
	now := time.Now()
	e.legacy(func() {
		e.must(e.add(u, now.Add(-5*time.Hour), nil))
		e.must(e.add(u, now.Add(-3*time.Hour), nil))
	})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = w.StopRunning(e.ctx, tx, u, now.Add(time.Hour))
	if rf := refusal(t, err); rf.Msg != "Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen." {
		t.Errorf("Text: %q", rf.Msg)
	}
	e.must(tx.Commit(e.ctx))
	var running int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, u).Scan(&running))
	if running != 2 {
		t.Errorf("laufend %d, erwartet 2", running)
	}
}

// Liefert der Haken nach dem Schreiben einen Fehler, bleibt von Change, Delete, Confirm und Reopen
// nichts übrig – auch wenn der Aufrufer die äußere Transaktion trotzdem bestätigt.
func TestNoPartialStateOnAfterWriteError(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	boom := errors.New("haken")
	fail := false
	w.SetAfterWrite(func(context.Context, pgx.Tx, string, time.Time, time.Time) error {
		if fail {
			return boom
		}
		return nil
	})
	u := e.user("awfail")
	end := e.day(1, 11, 0)
	e.must(e.add(u, e.day(1, 10, 0), &end))
	var id string
	e.must(e.pool.QueryRow(e.ctx, `UPDATE time_entries SET pending = true, description = 'alt' WHERE user_id = $1::uuid RETURNING id::text`, u).Scan(&id))
	// in einer Transaktion ausführen, den Fehler erwarten und trotzdem bestätigen
	commitAnyway := func(name string, op func(tx pgx.Tx) error) {
		t.Helper()
		fail = true
		defer func() { fail = false }()
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		if err := op(tx); !errors.Is(err, boom) {
			_ = tx.Rollback(e.ctx)
			t.Fatalf("%s: %v, erwartet den Fehler des Hakens", name, err)
		}
		e.must(tx.Commit(e.ctx))
	}
	same := func(name string) {
		t.Helper()
		r := e.row(id)
		if r.desc != "alt" || !r.start.Equal(e.day(1, 10, 0)) || r.end == nil || !r.end.Equal(end) || !r.pending {
			t.Errorf("%s: Zeile verändert: %+v", name, r)
		}
	}
	txt := "neu"
	commitAnyway("Change nur Text", func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 10, 0), EndedAt: &end, Description: &txt}, Opts{})
		return err
	})
	same("Change nur Text")
	commitAnyway("Change Zeiten", func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 9, 0), EndedAt: &end, Description: &txt}, Opts{})
		return err
	})
	same("Change Zeiten")
	commitAnyway("Confirm", func(tx pgx.Tx) error { return w.Confirm(e.ctx, tx, id, u) })
	same("Confirm")
	commitAnyway("Reopen", func(tx pgx.Tx) error { return w.Reopen(e.ctx, tx, id, end, nil) })
	same("Reopen")
	// FitGap ohne Lücke: nur der Text würde geschrieben
	other := e.day(1, 12, 0)
	e.must(e.add(u, e.day(1, 11, 0), &other))
	commitAnyway("Change FitGap ohne Lücke", func(tx pgx.Tx) error {
		_, err := w.Change(e.ctx, tx, id, u, Change{StartedAt: e.day(1, 11, 0), EndedAt: &other, Description: &txt}, Opts{Mode: FitGap})
		return err
	})
	same("Change FitGap ohne Lücke")
	commitAnyway("Delete", func(tx pgx.Tx) error { _, err := w.Delete(e.ctx, tx, id, u); return err })
	same("Delete")
}

// ---- Korrektur von Hand: FitEdit (Aufgabe 7b) ----

func (e *env) change(w *Writer, id, owner string, c Change, o Opts) (Result, error) {
	var res Result
	err := w.InTx(e.ctx, func(tx pgx.Tx) error {
		var err error
		res, err = w.Change(e.ctx, tx, id, owner, c, o)
		return err
	})
	return res, err
}

// idAt: Kennung der Buchung der Person, die zu s beginnt.
func (e *env) idAt(uid string, s time.Time) string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM time_entries WHERE user_id = $1::uuid AND started_at = $2`, uid, s).Scan(&id))
	return id
}

// fitted prüft an der Datenbank: Die Zeile liegt ganz in [ws, we), ist mindestens 1 Minute (bzw. so lang wie
// gewünscht, wenn kürzer) lang und überschneidet keine andere Buchung und keine laufende Terminal-Arbeit der
// Person (halboffen, laufend ab Beginn).
func (e *env) fitted(id string, ws, we time.Time) {
	e.t.Helper()
	r := e.row(id)
	if r.end == nil {
		e.t.Fatalf("Zeile %s läuft", id)
	}
	if r.start.Before(ws) || r.end.After(we) {
		e.t.Errorf("Zeile %v–%v liegt nicht in %v–%v", r.start, *r.end, ws, we)
	}
	minLen := time.Minute
	if we.Sub(ws) < minLen {
		minLen = we.Sub(ws)
	}
	if r.end.Sub(r.start) < minLen {
		e.t.Errorf("Zeile zu kurz: %v", r.end.Sub(r.start))
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT
		(SELECT count(*) FROM time_entries o, time_entries t WHERE t.id = $1::uuid AND o.user_id = t.user_id AND o.id <> t.id
			AND COALESCE(o.ended_at, 'infinity') > o.started_at
			AND o.started_at < COALESCE(t.ended_at, 'infinity') AND COALESCE(o.ended_at, 'infinity') > t.started_at)
		+ (SELECT count(*) FROM work_sessions w, time_entries t WHERE t.id = $1::uuid AND w.user_id = t.user_id AND w.ended_at IS NULL
			AND w.started_at < COALESCE(t.ended_at, 'infinity'))`, id).Scan(&n))
	if n != 0 {
		e.t.Errorf("Zeile %s überschneidet %d andere Belegungen", id, n)
	}
}

// Gewünscht 08:00–12:00, gebucht 10:00–11:30: frei sind 08:00–10:00 (120 min) und 11:30–12:00 (30 min) –
// eingepasst wird in die längste Strecke.
func TestFitEditChange(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("fe-chg")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	e.must(e.add(u, e.day(1, 8, 0), tp(e.day(1, 9, 0))))
	id := e.idAt(u, e.day(1, 8, 0))
	res, err := e.change(w, id, u, Change{StartedAt: e.day(1, 8, 0), EndedAt: tp(e.day(1, 12, 0))}, Opts{Mode: FitEdit, ActorID: u})
	e.must(err)
	if !res.Shortened || res.Skipped || res.Minutes != 120 || !res.StartedAt.Equal(e.day(1, 8, 0)) || res.EndedAt == nil || !res.EndedAt.Equal(e.day(1, 10, 0)) {
		t.Errorf("Ergebnis: %+v", res)
	}
	r := e.row(id)
	if !r.start.Equal(e.day(1, 8, 0)) || r.end == nil || !r.end.Equal(e.day(1, 10, 0)) || r.dur == nil || *r.dur != 120 {
		t.Errorf("Zeile: %+v", r)
	}
	e.fitted(id, e.day(1, 8, 0), e.day(1, 12, 0))
	// ohne Überschneidung: nichts eingepasst
	res, err = e.change(w, id, u, Change{StartedAt: e.day(1, 7, 0), EndedAt: tp(e.day(1, 9, 30))}, Opts{Mode: FitEdit})
	e.must(err)
	if res.Shortened || res.Minutes != 150 {
		t.Errorf("frei: %+v", res)
	}
}

// FitGap bleibt unverändert: dieselbe Lage bucht dort die späteste Lücke (Board, Terminal, Stop).
func TestFitGapUnchanged(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("fe-fg")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	e.must(e.add(u, e.day(1, 8, 0), tp(e.day(1, 9, 0))))
	id := e.idAt(u, e.day(1, 8, 0))
	res, err := e.change(w, id, u, Change{StartedAt: e.day(1, 8, 0), EndedAt: tp(e.day(1, 12, 0))}, Opts{Mode: FitGap})
	e.must(err)
	if !res.Shortened || !res.StartedAt.Equal(e.day(1, 11, 30)) || !res.EndedAt.Equal(e.day(1, 12, 0)) {
		t.Errorf("FitGap: %+v", res)
	}
	// ohne Lücke weiter Skipped statt Ablehnung
	u2 := e.user("fe-fg2")
	e.must(e.add(u2, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	res, err = e.create(w, e.entry(u2, e.day(1, 10, 0), tp(e.day(1, 11, 30))), Opts{Mode: FitGap})
	if err != nil || !res.Skipped {
		t.Errorf("FitGap ohne Lücke: %+v %v", res, err)
	}
}

// Nichts frei: Ablehnung mit dem Satz und der Buchung, die im Weg ist; die Zeile bleibt.
func TestFitEditNoGap(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("fe-nogap")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	e.must(e.add(u, e.day(1, 8, 0), tp(e.day(1, 9, 0))))
	id := e.idAt(u, e.day(1, 8, 0))
	txt := "neu"
	_, err := e.change(w, id, u, Change{StartedAt: e.day(1, 10, 0), EndedAt: tp(e.day(1, 11, 30)), Description: &txt}, Opts{Mode: FitEdit, ActorID: u})
	rf := refusal(t, err)
	if !strings.HasPrefix(rf.Msg, msgNoGap+" ") || !strings.Contains(rf.Msg, "Die Zeit überschneidet sich mit deiner Buchung von ") || !strings.HasSuffix(rf.Msg, "10:00 bis 11:30.") {
		t.Errorf("Text: %q", rf.Msg)
	}
	if r := e.row(id); !r.start.Equal(e.day(1, 8, 0)) || !r.end.Equal(e.day(1, 9, 0)) || r.desc != "" {
		t.Errorf("Zeile geändert: %+v", r)
	}
	// andere Person bucht: die Meldung nennt den Namen
	actor := e.user("fe-actor")
	_, err = e.change(w, id, "", Change{StartedAt: e.day(1, 10, 15), EndedAt: tp(e.day(1, 11, 0))}, Opts{Mode: FitEdit, ActorID: actor})
	if rf := refusal(t, err); !strings.HasPrefix(rf.Msg, msgNoGap+" Bei T U überschneidet sich die Zeit mit einer Buchung von ") {
		t.Errorf("fremd: %q", rf.Msg)
	}
	// Create ebenso: keine Zeile
	_, err = e.create(w, e.entry(u, e.day(1, 10, 30), tp(e.day(1, 11, 0))), Opts{Mode: FitEdit})
	refusal(t, err)
	if e.count(u) != 2 {
		t.Errorf("Zeilen: %d", e.count(u))
	}
}

// Gleiche Zeiten trotz alter Überschneidung: früher Ausstieg, nichts an den Zeiten geändert.
func TestFitEditUnchanged(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("fe-same")
	e.legacy(func() {
		e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
		e.must(e.add(u, e.day(1, 10, 30), tp(e.day(1, 11, 30))))
	})
	id := e.idAt(u, e.day(1, 10, 30))
	txt := "nur Text"
	res, err := e.change(w, id, u, Change{StartedAt: e.day(1, 10, 30), EndedAt: tp(e.day(1, 11, 30)), Description: &txt}, Opts{Mode: FitEdit})
	e.must(err)
	if res.Shortened || !res.StartedAt.Equal(e.day(1, 10, 30)) {
		t.Errorf("Ergebnis: %+v", res)
	}
	if r := e.row(id); r.desc != txt || !r.start.Equal(e.day(1, 10, 30)) || !r.end.Equal(e.day(1, 11, 30)) {
		t.Errorf("Zeile: %+v", r)
	}
}

// Create mit FitEdit (vergessene Arbeit in der Anwesenheit): eingepasst wie Change.
func TestFitEditCreate(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("fe-create")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 30))))
	res, err := e.create(w, e.entry(u, e.day(1, 8, 0), tp(e.day(1, 12, 0))), Opts{Mode: FitEdit})
	e.must(err)
	if res.ID == "" || !res.Shortened || res.Minutes != 120 || !res.EndedAt.Equal(e.day(1, 10, 0)) {
		t.Errorf("Ergebnis: %+v", res)
	}
	e.fitted(res.ID, e.day(1, 8, 0), e.day(1, 12, 0))
}

// Laufende Zeit: beginnt nach dem spätesten Ende der Belegungen ab dem gewünschten Beginn; eine andere
// laufende Zeit oder laufende Terminal-Arbeit lehnt ab (nie zwei laufende Zeiten).
func TestFitEditRunning(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	u := e.user("fe-run")
	e.must(e.add(u, e.day(1, 9, 0), tp(e.day(1, 9, 30))))
	e.must(e.add(u, e.day(2, 13, 0), tp(e.day(2, 14, 0))))
	id := e.idAt(u, e.day(2, 13, 0))
	res, err := e.change(w, id, u, Change{StartedAt: e.day(1, 8, 0)}, Opts{Mode: FitEdit})
	e.must(err)
	if !res.Shortened || res.EndedAt != nil || !res.StartedAt.Equal(e.day(1, 9, 30)) {
		t.Errorf("Ergebnis: %+v", res)
	}
	if r := e.row(id); !r.start.Equal(e.day(1, 9, 30)) || r.end != nil || r.dur != nil {
		t.Errorf("Zeile: %+v", r)
	}
	// andere laufende Zeit: Ablehnung, nichts geändert
	u2 := e.user("fe-run2")
	e.must(e.add(u2, e.day(1, 12, 0), nil))
	e.must(e.add(u2, e.day(2, 13, 0), tp(e.day(2, 14, 0))))
	id2 := e.idAt(u2, e.day(2, 13, 0))
	_, err = e.change(w, id2, u2, Change{StartedAt: e.day(1, 8, 0)}, Opts{Mode: FitEdit})
	if rf := refusal(t, err); !strings.HasPrefix(rf.Msg, msgNoGap+" Die Zeit überschneidet sich mit deiner laufenden Zeit seit ") {
		t.Errorf("laufende Zeit: %q", rf.Msg)
	}
	// auch mit einem Beginn nach dem der anderen laufenden Zeit (sie belegt ab ihrem Beginn alles)
	_, err = e.change(w, id2, u2, Change{StartedAt: e.day(1, 14, 0)}, Opts{Mode: FitEdit})
	refusal(t, err)
	if r := e.row(id2); r.end == nil {
		t.Error("zweite laufende Zeit entstanden")
	}
	// laufende Arbeit am Terminal: Ablehnung
	u3 := e.user("fe-run3")
	e.must(e.add(u3, e.day(2, 13, 0), tp(e.day(2, 14, 0))))
	id3 := e.idAt(u3, e.day(2, 13, 0))
	_, err = e.pool.Exec(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'ticket', gen_random_uuid(), now() - interval '1 hour')`, u3)
	e.must(err)
	_, err = e.change(w, id3, u3, Change{StartedAt: time.Now().Add(-30 * time.Minute)}, Opts{Mode: FitEdit})
	if rf := refusal(t, err); !strings.Contains(rf.Msg, "laufenden Arbeit am Terminal seit ") {
		t.Errorf("Terminal: %q", rf.Msg)
	}
	// bis jetzt keine Minute frei (Buchung endet in 3 Minuten): Ablehnung
	u4 := e.user("fe-run4")
	now := time.Now()
	e.must(e.add(u4, now.Add(-20*time.Minute), tp(now.Add(3*time.Minute))))
	e.must(e.add(u4, e.day(2, 13, 0), tp(e.day(2, 14, 0))))
	id4 := e.idAt(u4, e.day(2, 13, 0))
	_, err = e.change(w, id4, u4, Change{StartedAt: now.Add(-time.Hour)}, Opts{Mode: FitEdit})
	if rf := refusal(t, err); !strings.HasPrefix(rf.Msg, msgNoGap) {
		t.Errorf("keine Minute: %q", rf.Msg)
	}
	for _, p := range []string{u, u2, u3, u4} {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, p).Scan(&n))
		if n > 1 {
			t.Errorf("%s: %d laufende Zeiten", p, n)
		}
	}
}

// Nach dem Schreiben an der Datenbank geprüft: eingepasste Zeilen liegen im gewünschten Bereich, sind mindestens
// 1 Minute lang und überschneiden nichts.
func TestFitEditNoOverlapInDB(t *testing.T) {
	e := newEnv(t)
	w := e.writer()
	type iv struct{ s, e time.Time }
	d := func(h, m int) time.Time { return e.day(1, h, m) }
	for i, c := range []struct {
		busy []iv
		want iv
	}{
		{[]iv{{d(9, 0), d(9, 30)}, {d(10, 0), d(10, 1)}}, iv{d(8, 0), d(12, 0)}},
		{[]iv{{d(8, 0), d(11, 59)}}, iv{d(8, 0), d(12, 0)}},
		{[]iv{{d(7, 0), d(8, 30)}, {d(11, 0), d(13, 0)}}, iv{d(8, 0), d(12, 0)}},
		{[]iv{{d(8, 10), d(8, 20)}, {d(8, 30), d(8, 40)}, {d(8, 50), d(9, 0)}}, iv{d(8, 0), d(9, 0)}},
		{[]iv{{e.day(2, 23, 0), e.day(2, 23, 30)}}, iv{e.day(2, 22, 0), d(1, 0)}}, // über Mitternacht
	} {
		u := e.user("fe-db" + string(rune('a'+i)))
		for _, b := range c.busy {
			e.must(e.add(u, b.s, tp(b.e)))
		}
		e.must(e.add(u, e.day(3, 6, 0), tp(e.day(3, 7, 0))))
		id := e.idAt(u, e.day(3, 6, 0))
		if _, err := e.change(w, id, u, Change{StartedAt: c.want.s, EndedAt: tp(c.want.e)}, Opts{Mode: FitEdit}); err != nil {
			t.Errorf("%d: %v", i, err)
			continue
		}
		e.fitted(id, c.want.s, c.want.e)
	}
}
