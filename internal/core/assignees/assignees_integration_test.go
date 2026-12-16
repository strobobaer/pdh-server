//go:build integration

package assignees

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

func testTx(t *testing.T) (pgx.Tx, context.Context) {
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
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx, ctx
}

func newUser(t *testing.T, tx pgx.Tx, ctx context.Context, n string) string {
	t.Helper()
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role)
		VALUES ($1::text, $1::text || '@zz.test', 'x', $1, 'Test', 'technician') RETURNING id::text`, "zz-as-"+n).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func newTicket(t *testing.T, tx pgx.Tx, ctx context.Context, by, assigned string) string {
	t.Helper()
	var id string
	var a any
	if assigned != "" {
		a = assigned
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tickets (title, created_by, assigned_to) VALUES ('zz', $1::uuid, $2::uuid) RETURNING id::text`, by, a).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func col(t *testing.T, tx pgx.Tx, ctx context.Context, table, id string) string {
	t.Helper()
	var s *string
	if err := tx.QueryRow(ctx, `SELECT assigned_to::text FROM `+table+` WHERE id = $1::uuid`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return *s
}

func list(t *testing.T, tx pgx.Tx, ctx context.Context, refType, id string) []string {
	t.Helper()
	l, err := List(ctx, tx, refType, id)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestSetKeepsColumnAsMain(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "a"), newUser(t, tx, ctx, "b"), newUser(t, tx, ctx, "c")
	tk := newTicket(t, tx, ctx, a, "")
	ch, err := Set(ctx, tx, Ticket, tk, []string{b, c, a, b, ""}, a)
	if err != nil {
		t.Fatal(err)
	}
	if got := col(t, tx, ctx, "tickets", tk); got != b {
		t.Fatalf("assigned_to = %s, will %s", got, b)
	}
	if len(ch.Added) != 3 || len(ch.After) != 3 {
		t.Fatalf("Change: %+v", ch)
	}
	ch, err = Set(ctx, tx, Ticket, tk, []string{c, b}, a)
	if err != nil {
		t.Fatal(err)
	}
	if got := col(t, tx, ctx, "tickets", tk); got != c {
		t.Fatalf("assigned_to = %s, will %s", got, c)
	}
	if l := list(t, tx, ctx, Ticket, tk); len(l) != 2 || l[0] != c || l[1] != b || len(ch.Removed) != 1 {
		t.Fatalf("Liste: %v %+v", l, ch)
	}
	if _, err := Set(ctx, tx, Ticket, tk, nil, a); err != nil {
		t.Fatal(err)
	}
	if got := col(t, tx, ctx, "tickets", tk); got != "" || len(list(t, tx, ctx, Ticket, tk)) != 0 {
		t.Fatalf("assigned_to = %s, will leer", got)
	}
}

func TestColumnWriteKeepsHandAdded(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "a"), newUser(t, tx, ctx, "b"), newUser(t, tx, ctx, "c")
	tk := newTicket(t, tx, ctx, a, b)
	if l := list(t, tx, ctx, Ticket, tk); len(l) != 1 || l[0] != b {
		t.Fatalf("Anlegen: %v", l)
	}
	if _, err := Set(ctx, tx, Ticket, tk, []string{b, c}, a); err != nil {
		t.Fatal(err)
	}
	// Abgleich oder älterer Weg ersetzt nur den Hauptzuständigen
	if _, err := tx.Exec(ctx, `UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, tk, a); err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Ticket, tk); len(l) != 2 || l[0] != a || l[1] != c || col(t, tx, ctx, "tickets", tk) != a {
		t.Fatalf("nach Spaltenwrite: %v (will a, c)", l)
	}
	// Spalte auf eine schon mitzuständige Person: rückt nach vorn
	if _, err := tx.Exec(ctx, `UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, tk, c); err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Ticket, tk); len(l) != 1 || l[0] != c {
		t.Fatalf("nach Vorrücken: %v (will c)", l)
	}
	// Spalte leeren entfernt nur den Hauptzuständigen; der nächste rückt nach
	if _, err := Set(ctx, tx, Ticket, tk, []string{c, a}, a); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE tickets SET assigned_to = NULL WHERE id = $1::uuid`, tk); err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Ticket, tk); len(l) != 1 || l[0] != a || col(t, tx, ctx, "tickets", tk) != a {
		t.Fatalf("nach NULL: %v col %s", l, col(t, tx, ctx, "tickets", tk))
	}
}

func TestLimitsAndUsers(t *testing.T) {
	tx, ctx := testTx(t)
	a := newUser(t, tx, ctx, "a")
	tk := newTicket(t, tx, ctx, a, "")
	var many []string
	for i := 0; i < Max+1; i++ {
		many = append(many, newUser(t, tx, ctx, "m"+string(rune('a'+i))))
	}
	const none = "00000000-0000-4000-8000-000000000001"
	if _, err := Set(ctx, tx, Ticket, tk, many, a); err != ErrTooMany {
		t.Fatalf("zu viele: %v", err)
	}
	if _, err := Set(ctx, tx, Ticket, tk, []string{none}, a); err != ErrUnknownUser {
		t.Fatalf("unbekannt: %v", err)
	}
	if _, err := Set(ctx, tx, Ticket, none, []string{a}, a); err != ErrNotFound {
		t.Fatalf("Vorgang: %v", err)
	}
	if _, err := Set(ctx, tx, "project", tk, []string{a}, a); err != ErrUnknownRef {
		t.Fatalf("Art: %v", err)
	}
}

func TestTaskViewCompatAndCleanup(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "a"), newUser(t, tx, ctx, "b")
	var task string
	if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, created_by) VALUES ('zz', $1::uuid) RETURNING id::text`, a).Scan(&task); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, task, b); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, task, a); err != nil {
		t.Fatal(err)
	}
	if got := col(t, tx, ctx, "tasks", task); got != b {
		t.Fatalf("tasks.assigned_to = %s, will %s", got, b)
	}
	if l := list(t, tx, ctx, Task, task); len(l) != 2 {
		t.Fatalf("Liste: %v", l)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM task_assignees WHERE task_id = $1::uuid AND user_id = $2::uuid`, task, b); err != nil {
		t.Fatal(err)
	}
	if got := col(t, tx, ctx, "tasks", task); got != a {
		t.Fatalf("nach Entfernen: %s", got)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tasks WHERE id = $1::uuid`, task); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM record_assignees WHERE ref_id = $1::uuid`, task).Scan(&n); err != nil || n != 0 {
		t.Fatalf("Reste: %d %v", n, err)
	}
}
