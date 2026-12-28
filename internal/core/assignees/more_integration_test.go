//go:build integration

package assignees

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// newRecords: je ein Datensatz der Arten aus Paket 2, Hauptperson = assigned.
func newRecords(t *testing.T, tx pgx.Tx, ctx context.Context, by, assigned string) map[string]string {
	t.Helper()
	out := map[string]string{}
	var a any
	if assigned != "" {
		a = assigned
	}
	one := func(kind, q string, args ...any) string {
		t.Helper()
		var id string
		if err := tx.QueryRow(ctx, q, args...).Scan(&id); err != nil {
			t.Fatal(kind, err)
		}
		return id
	}
	infra := one("infra", `INSERT INTO infrastructure (name, type) VALUES ('zz-as', 'plant') RETURNING id::text`)
	reason := one("reason", `SELECT id::text FROM setup_reasons LIMIT 1`)
	out[MaintPlan] = one(MaintPlan, `INSERT INTO maintenance_plans (name, infrastructure_id, created_by, assigned_to) VALUES ('zz', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, infra, by, a)
	out[Maintenance] = one(Maintenance, `INSERT INTO maintenance_tasks (title, infrastructure_id, created_by, assigned_to, due_date) VALUES ('zz', $1::uuid, $2::uuid, $3::uuid, now()) RETURNING id::text`, infra, by, a)
	out[Setup] = one(Setup, `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, assigned_to)
		VALUES ($1::uuid, now(), $2::uuid, 'manual', 'running', 60, 5, $3::uuid, $4::uuid) RETURNING id::text`, infra, reason, by, a)
	out[Project] = one(Project, `INSERT INTO projects (name, created_by, assigned_to) VALUES ('zz', $1::uuid, $2::uuid) RETURNING id::text`, by, a)
	out[ITAsset] = one(ITAsset, `INSERT INTO it_assets (name, type, created_by, assigned_to) VALUES ('zz', 'other', $1::uuid, $2::uuid) RETURNING id::text`, by, a)
	return out
}

func mustExec(t *testing.T, tx pgx.Tx, ctx context.Context, q string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(ctx, q, args...); err != nil {
		t.Fatal(q, err)
	}
}

// Alle neuen Arten: Spalte und Liste bleiben gleich, Einzelwege tauschen nur die Hauptperson,
// beim Löschen bleibt nichts zurück.
func TestMoreKindsColumnAndList(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "k1"), newUser(t, tx, ctx, "k2"), newUser(t, tx, ctx, "k3")
	for kind, id := range newRecords(t, tx, ctx, a, a) {
		table := tables[kind]
		if got := list(t, tx, ctx, kind, id); len(got) != 1 || got[0] != a {
			t.Fatalf("%s nach dem Anlegen: %v", kind, got)
		}
		if _, err := Set(ctx, tx, kind, id, []string{b, c}, a); err != nil {
			t.Fatal(kind, err)
		}
		if got := col(t, tx, ctx, table, id); got != b {
			t.Fatalf("%s: Spalte %s, erwartet %s", kind, got, b)
		}
		mustExec(t, tx, ctx, `UPDATE `+table+` SET assigned_to = $2::uuid WHERE id = $1::uuid`, id, a)
		if got := strings.Join(list(t, tx, ctx, kind, id), ","); got != a+","+c {
			t.Fatalf("%s nach Einzelzuweisung: %s", kind, got)
		}
		mustExec(t, tx, ctx, `UPDATE `+table+` SET assigned_to = NULL WHERE id = $1::uuid`, id)
		if got := col(t, tx, ctx, table, id); got != c {
			t.Fatalf("%s: nach dem Leeren rückt niemand nach (%s)", kind, got)
		}
		mustExec(t, tx, ctx, `DELETE FROM `+table+` WHERE id = $1::uuid`, id)
		if got := list(t, tx, ctx, kind, id); len(got) != 0 {
			t.Fatalf("%s: Reste nach dem Löschen %v", kind, got)
		}
	}
}

func TestShortNameMaintenance(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "s1"), newUser(t, tx, ctx, "s2")
	id := newRecords(t, tx, ctx, a, a)[Maintenance]
	if _, err := Set(ctx, tx, "maintenance", id, []string{a, b}, a); err != nil {
		t.Fatal(err)
	}
	if got := list(t, tx, ctx, Maintenance, id); len(got) != 2 {
		t.Fatalf("Liste %v", got)
	}
	var yes bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_tasks m WHERE m.id = $1::uuid AND `+Cond("maintenance", "m", "$2::uuid")+`)`, id, b).Scan(&yes); err != nil || !yes {
		t.Fatalf("Cond: %v %v", yes, err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'maintenance_task' AND ref_id = $1::uuid AND field_name = 'assignees'`, id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("Verlauf %d %v", n, err)
	}
	if Supported("kvp") || Supported("downtime") {
		t.Fatal("KVP und Stillstand haben keine Zuständigen-Liste")
	}
}

// Plan → Auftrag: die Hauptperson des Auftrags bleibt, die weiteren aktiven des Plans kommen dahinter.
func TestCopyOthers(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c, d := newUser(t, tx, ctx, "o1"), newUser(t, tx, ctx, "o2"), newUser(t, tx, ctx, "o3"), newUser(t, tx, ctx, "o4")
	r := newRecords(t, tx, ctx, a, b)
	if _, err := Set(ctx, tx, MaintPlan, r[MaintPlan], []string{a, b, c, d}, a); err != nil {
		t.Fatal(err)
	}
	mustExec(t, tx, ctx, `UPDATE users SET active = false WHERE id = $1::uuid`, d)
	for i := 0; i < 2; i++ { // zweimal: nichts doppelt
		if err := CopyOthers(ctx, tx, MaintPlan, r[MaintPlan], Maintenance, r[Maintenance]); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(list(t, tx, ctx, Maintenance, r[Maintenance]), ","); got != b+","+c {
		t.Fatalf("Auftrag: %s, erwartet %s", got, b+","+c)
	}
	if got := col(t, tx, ctx, "maintenance_tasks", r[Maintenance]); got != b {
		t.Fatalf("Hauptperson %s", got)
	}
}

func TestChangeQueueMoreKinds(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "q1"), newUser(t, tx, ctx, "q2")
	count := func(id string) (n int) {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'assignees'`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for kind, id := range newRecords(t, tx, ctx, a, a) {
		if n := count(id); n != 0 {
			t.Fatalf("%s: %d Hinweise nach dem Anlegen", kind, n)
		}
		if _, err := Set(ctx, tx, kind, id, []string{a, b}, a); err != nil {
			t.Fatal(err)
		}
		want := 0
		if kind == Project || kind == Maintenance {
			want = 1
		}
		if n := count(id); n != want {
			t.Fatalf("%s: %d Hinweise, erwartet %d", kind, n, want)
		}
	}
}

func TestProjectPeopleHasAllAssignees(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "p1"), newUser(t, tx, ctx, "p2"), newUser(t, tx, ctx, "p3")
	id := newRecords(t, tx, ctx, a, a)[Project]
	if _, err := Set(ctx, tx, Project, id, []string{a, b}, a); err != nil {
		t.Fatal(err)
	}
	var yes bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM project_people WHERE project_id = $1::uuid AND user_id = $2::uuid)`, id, b).Scan(&yes); err != nil || !yes {
		t.Fatalf("project_people ohne weitere Zuständige: %v %v", yes, err)
	}
	mustExec(t, tx, ctx, `INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, id, c)
	if got := list(t, tx, ctx, Project, id); len(got) != 2 {
		t.Fatalf("Mitglied wurde Zuständiger: %v", got)
	}
}

// Migration 544 auf dem Stand davor: nichts geht verloren, wiederholbar, ohne Hinweise; eine
// schon gepflegte Liste bleibt, wie sie ist.
func TestMigration544(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "n1"), newUser(t, tx, ctx, "n2")
	r := newRecords(t, tx, ctx, a, b)
	var ids []string
	for _, id := range r {
		ids = append(ids, id)
	}
	mustExec(t, tx, ctx, `SELECT set_config('pdh.assignee_sync', '1', true)`)
	mustExec(t, tx, ctx, `DELETE FROM record_assignees WHERE ref_id = ANY($1::uuid[])`, ids)
	mustExec(t, tx, ctx, `SELECT set_config('pdh.assignee_sync', '', true)`)
	mustExec(t, tx, ctx, `DELETE FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, ids)
	sql, err := os.ReadFile("../../../migrations/544_record_assignees_more.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	want := b
	for i := 1; i <= 2; i++ {
		mustExec(t, tx, ctx, string(sql))
		for kind, id := range r {
			if got := strings.Join(list(t, tx, ctx, kind, id), ","); got != want {
				t.Fatalf("Lauf %d, %s: %s, erwartet %s", i, kind, got, want)
			}
			if got := col(t, tx, ctx, tables[kind], id); got != b {
				t.Fatalf("Lauf %d, %s: Spalte %s", i, kind, got)
			}
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, ids).Scan(&n); err != nil || n != 0 {
			t.Fatalf("Lauf %d erzeugt %d Hinweise %v", i, n, err)
		}
		if i == 1 { // von Hand gepflegte Liste vor dem zweiten Lauf
			for kind, id := range r {
				if _, err := Set(ctx, tx, kind, id, []string{b, a}, a); err != nil {
					t.Fatal(err)
				}
			}
			mustExec(t, tx, ctx, `DELETE FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, ids)
			want = b + "," + a
		}
	}
}

// Migration 547 auf dem Stand davor: Termine behalten ihre Hauptperson; nicht von Hand besetzte bekommen
// auch die weiteren aktiven Zuständigen des Plans. Wiederholbar, ohne Hinweise.
func TestMigration547(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "v1"), newUser(t, tx, ctx, "v2"), newUser(t, tx, ctx, "v3")
	plan := newRecords(t, tx, ctx, a, a)[MaintPlan]
	if _, err := Set(ctx, tx, MaintPlan, plan, []string{a, b, c}, a); err != nil {
		t.Fatal(err)
	}
	mustExec(t, tx, ctx, `UPDATE users SET active = false WHERE id = $1::uuid`, c)
	visit := func(day, state string, hand bool) string {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO maintenance_visits (plan_id, calc_day, day, assigned_to, state, staff_manual)
			VALUES ($1::uuid, $2::date, $2::date, $3::uuid, $4, $5) RETURNING id::text`, plan, day, a, state, hand).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	want := map[string]string{visit("2030-01-01", "planned", false): a + "," + b, visit("2030-02-01", "planned", true): a, visit("2030-03-01", "ordered", false): a}
	mustExec(t, tx, ctx, `SELECT set_config('pdh.assignee_sync', '1', true)`)
	mustExec(t, tx, ctx, `DELETE FROM record_assignees WHERE ref_type = 'maintenance_visit'`)
	mustExec(t, tx, ctx, `SELECT set_config('pdh.assignee_sync', '', true)`)
	sql, err := os.ReadFile("../../../migrations/547_visit_assignees.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		mustExec(t, tx, ctx, string(sql))
		for id, w := range want {
			if got := strings.Join(list(t, tx, ctx, Visit, id), ","); got != w || col(t, tx, ctx, "maintenance_visits", id) != a {
				t.Fatalf("Lauf %d: %s, erwartet %s", i, got, w)
			}
		}
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM record_change_queue WHERE module = 'maintenance_visit'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("Hinweise: %d %v", n, err)
	}
}

// SetMain: nur die Hauptperson wechselt, die weiteren bleiben; leer entfernt ausdrücklich alle.
func TestSetMainKeepsOthers(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "s1"), newUser(t, tx, ctx, "s2"), newUser(t, tx, ctx, "s3")
	tk := newTicket(t, tx, ctx, a, a)
	step := func(user string, want ...string) {
		t.Helper()
		if _, err := SetMain(ctx, tx, Ticket, tk, user, a); err != nil {
			t.Fatal(err)
		}
		if got := list(t, tx, ctx, Ticket, tk); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("SetMain: %v, erwartet %v", got, want)
		}
	}
	if _, err := Set(ctx, tx, Ticket, tk, []string{a, b}, a); err != nil {
		t.Fatal(err)
	}
	step(a, a, b)
	step(c, c, b)
	step(b, b)
	step("")
	step(a, a)
}
