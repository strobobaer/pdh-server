//go:build integration

package timecheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	sfx  string
	loc  *time.Location
	old  pgx.Tx // während legacy: die Transaktion ohne Auslöser (add schreibt dort hinein)
}

func newEnv(t *testing.T) *env {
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
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, ctx: ctx, pool: pool, sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", ""), loc: loc}
}

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) user(name string) string {
	e.t.Helper()
	var uid string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, is_system_user)
		VALUES ($1::text, $1::text || '@x', 'x', 'T', 'U', 'viewer', '', '', false) RETURNING id::text`, name+e.sfx).Scan(&uid))
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `ALTER TABLE time_entries ENABLE TRIGGER trg_time_hard_rules`)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	return uid
}

// day: Uhrzeit h:m an dem Tag vor offset Tagen, in Ortszeit.
func (e *env) day(offset, h, m int) time.Time {
	n := time.Now().In(e.loc).AddDate(0, 0, -offset)
	return time.Date(n.Year(), n.Month(), n.Day(), h, m, 0, 0, e.loc)
}

// add legt eine Buchung an; ended darf nil sein (laufend).
func (e *env) add(uid string, started time.Time, ended *time.Time) error {
	var q interface {
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	} = e.pool
	if e.old != nil {
		q = e.old
	}
	_, err := q.Exec(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, $3, 0)`, uid, started, ended)
	return err
}

func tp(t time.Time) *time.Time { return &t }

func refusal(t *testing.T, err error) *database.Refusal {
	t.Helper()
	var rf *database.Refusal
	if err == nil || !errors.As(database.Refused(err), &rf) {
		t.Fatalf("erwartet eine Ablehnung (Refusal), bekommen: %v", err)
	}
	return rf
}

func TestTriggerEndBeforeStart(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-eb")
	s := time.Now().Add(-2 * time.Hour)
	rf := refusal(t, e.add(u, s, tp(s.Add(-time.Hour))))
	if rf.Msg != "Das Ende liegt vor dem Beginn." {
		t.Errorf("Text: %q", rf.Msg)
	}
}

func TestTriggerFuture(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-fu")
	rf := refusal(t, e.add(u, time.Now().Add(6*time.Minute), nil))
	if rf.Msg != "Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen." {
		t.Errorf("Text: %q", rf.Msg)
	}
	s := time.Now().Add(-time.Hour)
	if err := e.add(u, s, tp(time.Now().Add(4*time.Minute))); err != nil {
		t.Errorf("Ende in 4 Minuten muss angenommen werden: %v", err)
	}
}

func TestTriggerOverlap(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-ov")
	e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
	rf := refusal(t, e.add(u, e.day(1, 10, 30), tp(e.day(1, 11, 30))))
	if !strings.HasPrefix(rf.Msg, "Die Zeit überschneidet sich mit einer anderen Buchung derselben Person von ") || !strings.Contains(rf.Msg, "10:00") {
		t.Errorf("Text: %q", rf.Msg)
	}
	if err := e.add(u, e.day(1, 11, 0), tp(e.day(1, 12, 0))); err != nil {
		t.Errorf("11:00-12:00 (halboffen) muss angenommen werden: %v", err)
	}
	if err := e.add(u, e.day(1, 9, 0), tp(e.day(1, 10, 0))); err != nil {
		t.Errorf("09:00-10:00 muss angenommen werden: %v", err)
	}
}

func TestTriggerRunningOccupies(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-run")
	e.must(e.add(u, e.day(1, 8, 0), nil))
	now := time.Now()
	rf := refusal(t, e.add(u, now.Add(-time.Hour), tp(now.Add(-30*time.Minute))))
	if !strings.Contains(rf.Msg, "laufenden Zeit derselben Person seit") {
		t.Errorf("Text: %q", rf.Msg)
	}
	if err := e.add(u, e.day(1, 7, 0), tp(e.day(1, 8, 0))); err != nil {
		t.Errorf("gestern 07:00-08:00 muss angenommen werden: %v", err)
	}
	refusal(t, e.add(u, now.Add(-10*time.Minute), nil))
}

func TestTriggerWorkSession(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-ws")
	now := time.Now()
	var sid string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at)
		VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2) RETURNING id::text`, u, now.Add(-time.Hour)).Scan(&sid))
	rf := refusal(t, e.add(u, now.Add(-30*time.Minute), tp(now)))
	if !strings.Contains(rf.Msg, "laufenden Arbeit am Terminal seit") {
		t.Errorf("Text: %q", rf.Msg)
	}
	// vergessen: älter als 18 Stunden belegt nichts
	_, err := e.pool.Exec(e.ctx, `UPDATE work_sessions SET started_at = $2 WHERE id = $1::uuid`, sid, now.Add(-19*time.Hour))
	e.must(err)
	if err := e.add(u, now.Add(-30*time.Minute), tp(now)); err != nil {
		t.Errorf("vergessene Arbeit darf nichts belegen: %v", err)
	}
	// beendete Arbeit belegt nichts
	_, err = e.pool.Exec(e.ctx, `UPDATE work_sessions SET started_at = $2, ended_at = $3 WHERE id = $1::uuid`, sid, now.Add(-3*time.Hour), now.Add(-2*time.Hour))
	e.must(err)
	if err := e.add(u, now.Add(-170*time.Minute), tp(now.Add(-125*time.Minute))); err != nil {
		t.Errorf("beendete Arbeit darf nichts belegen: %v", err)
	}
}

func TestTriggerOtherPersonFree(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("zt-pa"), e.user("zt-pb")
	e.must(e.add(a, e.day(1, 10, 0), tp(e.day(1, 11, 0))))
	if err := e.add(b, e.day(1, 10, 0), tp(e.day(1, 11, 0))); err != nil {
		t.Errorf("andere Person muss frei sein: %v", err)
	}
}

func TestTriggerLegacyRowUntouched(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-lg")
	e.must(e.add(u, e.day(2, 9, 0), tp(e.day(2, 10, 0)))) // Platzhalter, damit der Test nicht leer startet
	e.legacy(func() {
		e.must(e.add(u, e.day(1, 10, 0), tp(e.day(1, 11, 0))))   // A
		e.must(e.add(u, e.day(1, 10, 30), tp(e.day(1, 11, 30)))) // B überschneidet A
		e.must(e.add(u, e.day(1, 15, 0), tp(e.day(1, 14, 0))))   // C Ende vor Beginn
	})

	for _, set := range []string{
		`description = 'x'`,
		`activity_id = NULL`,
		`infrastructure_id = NULL`,
		`started_at = started_at`,
	} {
		_, err := e.pool.Exec(e.ctx, `UPDATE time_entries SET `+set+` WHERE user_id = $1::uuid AND started_at >= $2`, u, e.day(1, 0, 0))
		if err != nil {
			t.Errorf("Altzeilen: %s muss gehen: %v", set, err)
		}
	}
	_, err := e.pool.Exec(e.ctx, `UPDATE time_entries SET ended_at = ended_at + interval '1 minute'
		WHERE user_id = $1::uuid AND started_at = $2`, u, e.day(1, 10, 30))
	refusal(t, err)
}

func TestTriggerOvernightText(t *testing.T) {
	e := newEnv(t)
	re := regexp.MustCompile(`von (Mo|Di|Mi|Do|Fr|Sa|So) \d\d\.\d\d\. 22:00 bis (Mo|Di|Mi|Do|Fr|Sa|So) \d\d\.\d\d\. 01:00`)
	// Beginn 22:00 und Ende 01:00 des Folgetags als Ortszeit gebildet, nicht „+3 h“ – so stimmt der Text auch in den
	// Nächten der Zeitumstellung (02:00 gibt es am 29.03. nicht). Vorgestern 22:00 bis gestern 01:00 liegt immer ganz
	// in der Vergangenheit, auch kurz nach Mitternacht; dazu die beiden Umstellungsnächte 2026 (29.03. und 25.10.).
	y := e.day(2, 0, 0)
	for i, d := range []time.Time{y, time.Date(2026, 3, 28, 0, 0, 0, 0, e.loc), time.Date(2026, 10, 24, 0, 0, 0, 0, e.loc)} {
		u := e.user(fmt.Sprintf("zt-on%d", i))
		at := func(day, h, m int) time.Time { return time.Date(d.Year(), d.Month(), d.Day()+day, h, m, 0, 0, e.loc) }
		e.must(e.add(u, at(0, 22, 0), tp(at(1, 1, 0))))
		rf := refusal(t, e.add(u, at(0, 23, 0), tp(at(0, 23, 30))))
		if !re.MatchString(rf.Msg) {
			t.Errorf("%s: Text nennt nicht beide Tage: %q", d.Format("02.01."), rf.Msg)
		}
	}
}

func TestTriggerSerializesPerPerson(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-se")
	ins := func(tx pgx.Tx, from, to time.Time) error {
		_, err := tx.Exec(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, $3, 0)`, u, from, to)
		return err
	}
	tx1, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx1.Rollback(e.ctx)
	e.must(ins(tx1, e.day(1, 10, 0), e.day(1, 11, 0)))

	var wg sync.WaitGroup
	var err2 error
	pid := make(chan int, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		tx2, err := e.pool.Begin(e.ctx)
		if err != nil {
			err2 = err
			pid <- 0
			return
		}
		defer tx2.Rollback(e.ctx)
		var p int
		if err2 = tx2.QueryRow(e.ctx, `SELECT pg_backend_pid()`).Scan(&p); err2 != nil {
			pid <- 0
			return
		}
		pid <- p
		if err2 = ins(tx2, e.day(1, 10, 30), e.day(1, 11, 30)); err2 != nil {
			return
		}
		err2 = tx2.Commit(e.ctx)
	}()
	// F15 (C4.w2): warten, bis tx2 wirklich an einer Sperre steht (nicht nur gestartet ist)
	p := <-pid
	if p == 0 {
		wg.Wait()
		t.Fatalf("zweite Transaktion: %v", err2)
	}
	// G7: tx2 muss genau an tx1 hängen (pg_blocking_pids), nicht nur irgendwo auf eine Sperre warten
	pid1 := int32(tx1.Conn().PgConn().PID())
	waiting := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT $1::int = ANY(pg_blocking_pids($2::int))`, pid1, p).Scan(&waiting))
		if waiting {
			break
		}
	}
	if !waiting {
		t.Fatal("die zweite Transaktion wartet nicht auf die Sperre der ersten (gleiche Person)")
	}
	e.must(tx1.Commit(e.ctx))
	wg.Wait()
	refusal(t, err2)
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&n))
	if n != 1 {
		t.Errorf("genau eine Zeile erwartet, %d", n)
	}
}

func TestTimeAdminPermission(t *testing.T) {
	e := newEnv(t)
	var cat string
	e.must(e.pool.QueryRow(e.ctx, `SELECT category FROM permissions WHERE key = 'timetracking.admin'`).Scan(&cat))
	if cat != "Zeiterfassung" {
		t.Errorf("Kategorie: %q", cat)
	}
	var manage, admin bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT
		EXISTS (SELECT 1 FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
		         WHERE r.key = 'admin' AND p.key = 'system.manage_roles' AND rp.department_id IS NULL),
		EXISTS (SELECT 1 FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
		         WHERE r.key = 'admin' AND p.key = 'timetracking.admin' AND rp.department_id IS NULL)`).Scan(&manage, &admin))
	if manage && !admin {
		t.Error("Rolle admin hat system.manage_roles überall, aber nicht timetracking.admin")
	}
}

// F7 (Schlussprüfung): Unter REPEATABLE READ oder SERIALIZABLE prüfte der Auslöser nach dem Warten auf die Sperre
// der Person gegen den alten Schnappschuss – eine gleichzeitige Buchung bliebe unsichtbar. Er lehnt deshalb jede
// Änderung der Zeiten ab, die nicht unter READ COMMITTED läuft; nur Text, Anlage oder Tätigkeit bleiben frei.
func TestTriggerOnlyReadCommitted(t *testing.T) {
	e := newEnv(t)
	u := e.user("zt-iso")
	ins := func(iso pgx.TxIsoLevel, from time.Time) error {
		tx, err := e.pool.BeginTx(e.ctx, pgx.TxOptions{IsoLevel: iso})
		if err != nil {
			return err
		}
		defer tx.Rollback(context.Background())
		if _, err := tx.Exec(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'ticket', gen_random_uuid(), 'iso', $2, $3, 0)`, u, from, from.Add(10*time.Minute)); err != nil {
			return err
		}
		return tx.Commit(e.ctx)
	}
	base := e.day(1, 8, 0)
	for i, iso := range []pgx.TxIsoLevel{pgx.RepeatableRead, pgx.Serializable} {
		rf := refusal(t, ins(iso, base.Add(time.Duration(i)*time.Hour)))
		if !strings.Contains(rf.Msg, "READ COMMITTED") {
			t.Errorf("%s: Text %q", iso, rf.Msg)
		}
	}
	e.must(ins(pgx.ReadCommitted, base.Add(3*time.Hour)))
	// Text einer Buchung ändern geht unter jeder Stufe; die Zeit ändern nur unter READ COMMITTED
	upd := func(iso pgx.TxIsoLevel, q string) error {
		tx, err := e.pool.BeginTx(e.ctx, pgx.TxOptions{IsoLevel: iso})
		if err != nil {
			return err
		}
		defer tx.Rollback(context.Background())
		if _, err := tx.Exec(e.ctx, q, u); err != nil {
			return err
		}
		return tx.Commit(e.ctx)
	}
	e.must(upd(pgx.RepeatableRead, `UPDATE time_entries SET description = 'neu' WHERE user_id = $1::uuid`))
	refusal(t, upd(pgx.RepeatableRead, `UPDATE time_entries SET ended_at = ended_at - interval '1 minute' WHERE user_id = $1::uuid`))
	e.must(upd(pgx.ReadCommitted, `UPDATE time_entries SET ended_at = ended_at - interval '1 minute' WHERE user_id = $1::uuid`))
}
