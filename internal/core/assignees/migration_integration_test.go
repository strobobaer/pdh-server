//go:build integration

package assignees

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// Migration 349 auf dem Stand davor: task_assignees ist noch eine Tabelle, record_assignees leer.
// Nichts geht verloren, die Reihenfolge ist die der Zuweisung, und niemand bekommt Hinweise.
func TestMigrationTakesOverExisting(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "m1"), newUser(t, tx, ctx, "m2")
	tk := newTicket(t, tx, ctx, a, b)
	var task string
	if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, created_by) VALUES ('zz', $1::uuid) RETURNING id::text`, a).Scan(&task); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP VIEW task_assignees`,
		`CREATE TABLE task_assignees (task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, user_id uuid NOT NULL REFERENCES users(id), created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (task_id, user_id))`,
		`SELECT set_config('pdh.assignee_sync', '1', true)`,
		`DELETE FROM record_assignees`,
		`SELECT set_config('pdh.assignee_sync', '', true)`,
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO task_assignees (task_id, user_id, created_at) VALUES ($1::uuid, $2::uuid, now()), ($1::uuid, $3::uuid, now() - interval '1 hour')`, task, a, b); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM record_change_queue WHERE record_id IN ($1::uuid, $2::uuid)`, task, tk); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../../migrations/349_record_assignees.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // wiederholbar
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(list(t, tx, ctx, Task, task), ","); got != b+","+a {
			t.Fatalf("Aufgabe: %s, erwartet %s,%s", got, b, a)
		}
		if got := col(t, tx, ctx, "tasks", task); got != b {
			t.Fatalf("tasks.assigned_to = %s, erwartet %s", got, b)
		}
		if got := strings.Join(list(t, tx, ctx, Ticket, tk), ","); got != b {
			t.Fatalf("Ticket: %s", got)
		}
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM record_change_queue WHERE record_id IN ($1::uuid, $2::uuid)`, task, tk).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("Übernahme erzeugt %d Änderungshinweise", n)
	}
}

// Die alten Einzelwege schreiben weiter in task_assignees (jetzt eine Sicht), auch mit ON CONFLICT.
func TestLegacyViewInsertOnConflict(t *testing.T) {
	tx, ctx := testTx(t)
	a := newUser(t, tx, ctx, "v1")
	var task string
	if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, created_by) VALUES ('zz', $1::uuid) RETURNING id::text`, a).Scan(&task); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := tx.Exec(ctx, `INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, task, a); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(list(t, tx, ctx, Task, task), ","); got != a || col(t, tx, ctx, "tasks", task) != a {
		t.Fatalf("Liste %s, Spalte %s", got, col(t, tx, ctx, "tasks", task))
	}
}

// Sicherung von vor 349: Aufgaben-Zuweisungen kommen aus db/task_assignees.csv zurück.
func TestRestoreLegacy(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "r1"), newUser(t, tx, ctx, "r2")
	var task string
	if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, created_by) VALUES ('zz', $1::uuid) RETURNING id::text`, a).Scan(&task); err != nil {
		t.Fatal(err)
	}
	csv := "task_id,user_id,created_at\n" + task + "," + a + ",2026-01-02 10:00:00+00\n" + task + "," + b + ",2026-01-01 10:00:00+00\n"
	if err := RestoreLegacy(ctx, tx, []string{"task_id", "user_id", "created_at"}, bytes.NewReader([]byte(csv))); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(list(t, tx, ctx, Task, task), ","); got != b+","+a {
		t.Fatalf("%s", got)
	}
	if got := col(t, tx, ctx, "tasks", task); got != b {
		t.Fatalf("Spalte %s", got)
	}
}
