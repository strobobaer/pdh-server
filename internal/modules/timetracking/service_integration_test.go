//go:build integration

// Zeiterfassung über die Schreibstelle timecheck (Zeit 1, Aufgabe 4).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/modules/timetracking -count=1
package timetracking

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/timecheck"
	"pdh/pkg/appsettings"
	"pdh/pkg/database"
)

type svcEnv struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	sfx  string
	svc  *Service
}

func newSvcEnv(t *testing.T) *svcEnv {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	return &svcEnv{t: t, ctx: ctx, pool: pool, sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", ""),
		svc: NewService(NewRepository(pool))}
}

func (e *svcEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *svcEnv) user(name string) string {
	e.t.Helper()
	var uid string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, is_system_user)
		VALUES ($1::text, $1::text || '@x', 'x', 'T', 'U', 'viewer', '', '', false) RETURNING id::text`, name+e.sfx).Scan(&uid))
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	return uid
}

// uuid: Kennung eines echten Tickets – gebucht wird nur auf Vorgänge, die es gibt (TargetGone).
func (e *svcEnv) uuid() string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `WITH u AS (INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			SELECT x, x || '@x', 'x', 'T', 'U', 'viewer', '', '' FROM (SELECT 'zz-tk-' || gen_random_uuid()) y(x) RETURNING id)
		INSERT INTO tickets (title, created_by) SELECT 'zz Zeitprüfung', id FROM u RETURNING id::text`).Scan(&id))
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `WITH t AS (DELETE FROM tickets WHERE id = $1::uuid RETURNING created_by) DELETE FROM users WHERE id IN (SELECT created_by FROM t)`, id) })
	return id
}

// add legt eine Buchung direkt an (ended nil = laufend) und liefert ihre Kennung.
func (e *svcEnv) add(uid, refID string, started time.Time, ended *time.Time, desc string) string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', $2::uuid, $3, $4, $5, CASE WHEN $5::timestamptz IS NULL THEN NULL ELSE 0 END) RETURNING id::text`,
		uid, refID, desc, started, ended).Scan(&id))
	return id
}

type svcRow struct {
	end  *time.Time
	dur  *int
	desc string
}

func (e *svcEnv) row(id string) svcRow {
	e.t.Helper()
	var r svcRow
	e.must(e.pool.QueryRow(e.ctx, `SELECT ended_at, duration_min, COALESCE(description, '') FROM time_entries WHERE id = $1::uuid`, id).
		Scan(&r.end, &r.dur, &r.desc))
	return r
}

func (e *svcEnv) running(uid string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, uid).Scan(&n))
	return n
}

// regular setzt die Regelarbeitszeit und stellt den alten Zustand wieder her (nicht parallel).
func (e *svcEnv) regular(minutes string) {
	e.t.Helper()
	var old string
	err := e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes).Scan(&old)
	had := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		e.t.Fatal(err)
	}
	_, err = e.pool.Exec(e.ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, appsettings.KeyTimeRegularDayMinutes, minutes)
	e.must(err)
	e.t.Cleanup(func() {
		bg := context.Background()
		if had {
			_, _ = e.pool.Exec(bg, `UPDATE app_settings SET value = $2 WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes, old)
		} else {
			_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes)
		}
	})
}

func startIn(refID string) *CreateEntryInput {
	return &CreateEntryInput{RefType: RefTicket, RefID: refID, Description: "Ticket bearbeiten"}
}

// Start auf Vorgang B bei laufender Zeit auf A: A endet, B läuft.
func TestServiceStartStopsRunning(t *testing.T) {
	e := newSvcEnv(t)
	u := e.user("ts-stop")
	a := e.add(u, e.uuid(), time.Now().Add(-time.Hour), nil, "A")
	b := e.uuid()
	got, res, err := e.svc.StartWith(e.ctx, startIn(b), u, timecheck.Opts{})
	e.must(err)
	if got == nil || got.RefID != b || got.EndedAt != nil || res.Running {
		t.Fatalf("neue Zeit: %+v, Result %+v", got, res)
	}
	if len(res.Stopped) != 1 || res.Stopped[0].ID != a || res.Stopped[0].Stale {
		t.Fatalf("Stopped: %+v", res.Stopped)
	}
	if r := e.row(a); r.end == nil || r.dur == nil || *r.dur < 59 || *r.dur > 61 {
		t.Errorf("A nicht beendet: %+v", r)
	}
	if e.running(u) != 1 {
		t.Errorf("laufend %d, erwartet 1", e.running(u))
	}
}

// Zweimal Start auf dieselbe Zeit – nacheinander und gleichzeitig: genau eine laufende Zeile.
func TestServiceStartTwiceSameRef(t *testing.T) {
	e := newSvcEnv(t)
	u := e.user("ts-twice")
	ref := e.uuid()
	first, r1, err := e.svc.StartWith(e.ctx, startIn(ref), u, timecheck.Opts{})
	e.must(err)
	second, r2, err := e.svc.StartWith(e.ctx, startIn(ref), u, timecheck.Opts{})
	e.must(err)
	if r1.Running || !r2.Running || r2.ID != first.ID || second == nil || second.ID != first.ID || len(r2.Stopped) != 0 {
		t.Fatalf("nacheinander: erste %+v, zweite %+v / %+v", r1, r2, second)
	}
	if r := e.row(first.ID); r.end != nil {
		t.Errorf("laufende Zeit wurde beendet: %+v", r)
	}
	if e.running(u) != 1 {
		t.Errorf("nacheinander: laufend %d", e.running(u))
	}

	// gleichzeitig (Doppelklick)
	u2 := e.user("ts-twice2")
	ref2 := e.uuid()
	var wg sync.WaitGroup
	results := make([]timecheck.Result, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i], errs[i] = e.svc.StartWith(e.ctx, startIn(ref2), u2, timecheck.Opts{})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("gleichzeitig %d: %v", i, err)
		}
	}
	if results[0].Running == results[1].Running || results[0].ID != results[1].ID {
		t.Errorf("gleichzeitig: genau einer soll Running haben, gleiche ID: %+v / %+v", results[0], results[1])
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid`, u2).Scan(&n))
	if n != 1 || e.running(u2) != 1 {
		t.Errorf("gleichzeitig: %d Zeilen, %d laufend; erwartet 1 und 1", n, e.running(u2))
	}
}

// Manuell über eine vorhandene Buchung: Ablehnung.
func TestServiceManualOverlap(t *testing.T) {
	e := newSvcEnv(t)
	u := e.user("ts-man")
	s := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)
	end := s.Add(time.Hour)
	e.add(u, e.uuid(), s, &end, "vorhanden")
	in := startIn(e.uuid())
	in.StartedAt, in.EndedAt = s.Add(30*time.Minute), ptr(end.Add(30*time.Minute))
	got, _, err := e.svc.StartWith(e.ctx, in, u, timecheck.Opts{})
	var rf *database.Refusal
	if !errors.As(err, &rf) || got != nil {
		t.Fatalf("erwartet Ablehnung, bekommen %v / %+v", err, got)
	}
	if !strings.Contains(rf.Msg, "deiner Buchung von") {
		t.Errorf("Text: %q", rf.Msg)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&n))
	if n != 1 {
		t.Errorf("%d Zeilen, erwartet 1", n)
	}
	// manuell ohne Überschneidung, bei laufender Zeit davor: nichts wird beendet
	run := e.add(u, e.uuid(), time.Now().Add(-30*time.Minute), nil, "läuft")
	in2 := startIn(e.uuid())
	in2.StartedAt, in2.EndedAt = s.Add(-2*time.Hour), ptr(s.Add(-time.Hour))
	if _, res, err := e.svc.StartWith(e.ctx, in2, u, timecheck.Opts{}); err != nil || len(res.Stopped) != 0 {
		t.Fatalf("manuell: %v, %+v", err, res)
	}
	if e.row(run).end != nil {
		t.Error("manuelle Buchung hat die laufende Zeit beendet")
	}
}

// Stopp liefert das Ergebnis; zweimal → ErrNotRunning; fremd → ErrEntryNotFound.
func TestServiceStopReturnsResult(t *testing.T) {
	e := newSvcEnv(t)
	u, other := e.user("ts-sr"), e.user("ts-sr-x")
	id := e.add(u, e.uuid(), time.Now().Add(-90*time.Minute), nil, "läuft")
	if _, err := e.svc.StopWith(e.ctx, id, other, time.Time{}); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("fremd: %v", err)
	}
	if e.row(id).end != nil {
		t.Fatal("fremder Stopp hat beendet")
	}
	res, err := e.svc.StopWith(e.ctx, id, u, time.Time{})
	e.must(err)
	if res.ID != id || res.Minutes < 89 || res.Minutes > 91 || res.Skipped || res.EndedAt == nil {
		t.Errorf("Result: %+v", res)
	}
	if r := e.row(id); r.dur == nil || *r.dur != res.Minutes {
		t.Errorf("Zeile: %+v", r)
	}
	if _, err := e.svc.StopWith(e.ctx, id, u, time.Time{}); !errors.Is(err, timecheck.ErrNotRunning) {
		t.Errorf("zweimal: %v", err)
	}
	if err := e.svc.Stop(e.ctx, e.uuid(), u, time.Time{}); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("unbekannt: %v", err)
	}
}

// Vergessene laufende Zeit (seit 3 Tagen): ein neuer Start bucht nur die Regelarbeitszeit, mit Vermerk.
func TestServiceStartStaleRunning(t *testing.T) {
	e := newSvcEnv(t)
	e.regular("480")
	u := e.user("ts-stale")
	old := e.add(u, e.uuid(), time.Now().Add(-72*time.Hour), nil, "Montage")
	_, res, err := e.svc.StartWith(e.ctx, startIn(e.uuid()), u, timecheck.Opts{})
	e.must(err)
	if len(res.Stopped) != 1 || res.Stopped[0].ID != old || !res.Stopped[0].Stale || res.Stopped[0].Minutes != 480 {
		t.Fatalf("Stopped: %+v", res.Stopped)
	}
	r := e.row(old)
	if r.dur == nil || *r.dur != 480 || !strings.Contains(r.desc, timecheck.StaleNote) {
		t.Errorf("alte Zeit: %+v", r)
	}
}

// Dieselbe vergessene Zeit von Hand gestoppt: volle Dauer, kein Vermerk.
func TestServiceStopStaleFull(t *testing.T) {
	e := newSvcEnv(t)
	e.regular("480")
	u := e.user("ts-stalefull")
	old := e.add(u, e.uuid(), time.Now().Add(-72*time.Hour), nil, "Montage")
	res, err := e.svc.StopWith(e.ctx, old, u, time.Time{})
	e.must(err)
	if res.Minutes < 72*60-1 || res.Minutes > 72*60+1 {
		t.Errorf("Minuten %d, erwartet rund %d", res.Minutes, 72*60)
	}
	if r := e.row(old); strings.Contains(r.desc, timecheck.StaleNote) || r.desc != "Montage" {
		t.Errorf("Vermerk bei Stopp von Hand: %q", r.desc)
	}
}

// Ändern und Löschen: eigene ja, fremde nur mit isAdmin; die Archivprüfung bleibt vor dem Start.
func TestServiceUpdateDeleteOwner(t *testing.T) {
	e := newSvcEnv(t)
	u, other := e.user("ts-ud"), e.user("ts-ud-x")
	s := time.Now().Add(-5 * time.Hour).Truncate(time.Minute)
	end := s.Add(time.Hour)
	id := e.add(u, e.uuid(), s, &end, "alt")
	in := &UpdateEntryInput{Description: "neu", StartedAt: s, EndedAt: ptr(s.Add(90 * time.Minute))}
	if err := e.svc.Update(e.ctx, id, other, false, in); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("fremd ändern: %v", err)
	}
	e.must(e.svc.Update(e.ctx, id, other, true, in))
	if r := e.row(id); r.desc != "neu" || r.dur == nil || *r.dur != 90 {
		t.Errorf("geändert: %+v", r)
	}
	// leerer Text: Beschreibung bleibt
	e.must(e.svc.Update(e.ctx, id, u, false, &UpdateEntryInput{StartedAt: s, EndedAt: &end}))
	if r := e.row(id); r.desc != "neu" || *r.dur != 60 {
		t.Errorf("Text leer: %+v", r)
	}
	// Ende vor Beginn → Ablehnung
	var rf *database.Refusal
	if err := e.svc.Update(e.ctx, id, u, false, &UpdateEntryInput{StartedAt: s, EndedAt: ptr(s.Add(-time.Minute))}); !errors.As(err, &rf) {
		t.Errorf("Ende vor Beginn: %v", err)
	}
	if err := e.svc.Delete(e.ctx, id, other, false); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("fremd löschen: %v", err)
	}
	e.must(e.svc.Delete(e.ctx, id, other, true))
	if err := e.svc.Delete(e.ctx, id, u, false); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("nochmal löschen: %v", err)
	}
	// Archivprüfung vor dem Start
	blocked := errors.New("archiviert")
	e.svc.SetRecordGuard(func(context.Context, string, string) error { return blocked })
	if _, _, err := e.svc.StartWith(e.ctx, startIn(e.uuid()), u, timecheck.Opts{}); !errors.Is(err, blocked) {
		t.Errorf("Archivprüfung: %v", err)
	}
}

// Der WorkStopper läuft in der Transaktion nach StopRunning; afterCommit erst nach dem Commit und
// nur, wenn angelegt wurde.
func TestServiceWorkStopper(t *testing.T) {
	e := newSvcEnv(t)
	u := e.user("ts-ws")
	var calls, after int
	e.svc.SetWorkStopper(func(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (*timecheck.Stopped, func(), error) {
		calls++
		return &timecheck.Stopped{ID: "w1", Work: true}, func() { after++ }, nil
	})
	_, res, err := e.svc.StartWith(e.ctx, startIn(e.uuid()), u, timecheck.Opts{})
	e.must(err)
	if calls != 1 || after != 1 || len(res.Stopped) != 1 || !res.Stopped[0].Work {
		t.Fatalf("Aufrufe %d, danach %d, Stopped %+v", calls, after, res.Stopped)
	}
	// Ablehnung beim Anlegen: kein afterCommit
	in := startIn(e.uuid())
	in.StartedAt = time.Now().Add(time.Hour)
	if _, _, err := e.svc.StartWith(e.ctx, in, u, timecheck.Opts{}); err == nil {
		t.Fatal("Zukunft angenommen")
	}
	if after != 1 {
		t.Errorf("afterCommit trotz Ablehnung: %d", after)
	}
}

func ptr(t time.Time) *time.Time { return &t }

// F9: Ein Start mit einem Beginn mehr als 5 Minuten in der Zukunft wird abgelehnt – auch wenn auf demselben
// Vorgang schon eine Zeit läuft (vorher kam die laufende Zeit ohne Prüfung der Eingabe zurück).
func TestServiceStartFutureRefusedWhileRunning(t *testing.T) {
	e := newSvcEnv(t)
	u := e.user("ts-fut")
	ref := e.uuid()
	run := e.add(u, ref, time.Now().Add(-time.Hour), nil, "läuft")
	in := startIn(ref)
	in.StartedAt = time.Now().Add(time.Hour)
	_, res, err := e.svc.StartWith(e.ctx, in, u, timecheck.Opts{})
	var ref2 *database.Refusal
	if !errors.As(err, &ref2) || !strings.Contains(err.Error(), "Zukunft") {
		t.Fatalf("Beginn in der Zukunft: err %v, Result %+v – erwartet Ablehnung", err, res)
	}
	if r := e.row(run); r.end != nil {
		t.Errorf("laufende Zeit beendet: %+v", r)
	}
	// ohne Vorgang mit laufender Zeit: ebenso abgelehnt, nichts angelegt
	in2 := startIn(e.uuid())
	in2.StartedAt = time.Now().Add(time.Hour)
	if _, _, err := e.svc.StartWith(e.ctx, in2, u, timecheck.Opts{}); !errors.As(err, &ref2) {
		t.Fatalf("ohne laufende Zeit: err %v, erwartet Ablehnung", err)
	}
	if e.running(u) != 1 {
		t.Errorf("laufend %d, erwartet 1 (die alte)", e.running(u))
	}
}
