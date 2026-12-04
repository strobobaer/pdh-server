package archive

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/appsettings"
	"pdh/pkg/database"
)

// Der Systembenutzer aus Migration 072 dient als Ersteller der Testdaten.
const systemUser = "00000000-0000-4000-8000-00000000d0d1"

// Alle Tests laufen in einer Transaktion, die am Ende zurückgerollt wird, und mit
// einem „heute“ im Jahr 2000: der Lauf trifft so nur die eigenen Testzeilen und
// nie Daten anderer Tests in der gemeinsamen Labor-Datenbank.
var testNow = time.Date(2000, 6, 1, 3, 0, 0, 0, time.UTC)

func testPool(t *testing.T) *pgxpool.Pool {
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
	return pool
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testTx(t *testing.T) pgx.Tx {
	t.Helper()
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	must(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func ago(days int) time.Time { return testNow.Add(-time.Duration(days) * 24 * time.Hour) }

// newDone legt einen erledigten Eintrag der Art an, abgeschlossen „days“ Tage vor testNow.
func newDone(t *testing.T, tx pgx.Tx, kind string, days int) string {
	t.Helper()
	ctx := context.Background()
	closed := ago(days)
	start := closed.Add(-time.Hour)
	var infra, id string
	must(t, tx.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('archiv-test', 'plant') RETURNING id::text`).Scan(&infra))
	var err error
	switch kind {
	case "ticket":
		err = tx.QueryRow(ctx, `INSERT INTO tickets (title, status, infrastructure_id, created_by, created_at, resolved_at, updated_at)
			VALUES ('Archiv', 'resolved', $1::uuid, $2::uuid, $3, $4, $4) RETURNING id::text`, infra, systemUser, start, closed).Scan(&id)
	case "fault":
		err = tx.QueryRow(ctx, `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, created_at, detected_at, resolved_at, updated_at)
			VALUES ('Archiv', 'x', 'medium', 'closed', $1::uuid, $2::uuid, $3, $3, $4, $4) RETURNING id::text`, infra, systemUser, start, closed).Scan(&id)
	case "task":
		err = tx.QueryRow(ctx, `INSERT INTO tasks (title, status, infrastructure_id, created_by, created_at, resolved_at, updated_at)
			VALUES ('Archiv', 'resolved', $1::uuid, $2::uuid, $3, $4, $4) RETURNING id::text`, infra, systemUser, start, closed).Scan(&id)
	case "maintenance_task":
		err = tx.QueryRow(ctx, `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, completed_at, created_by, updated_at)
			VALUES ('Archiv', 'preventive', $1::uuid, 'medium', 'done', $3, $3, $2::uuid, $3) RETURNING id::text`, infra, systemUser, closed).Scan(&id)
	case "setup":
		err = tx.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, updated_at)
			VALUES ($1::uuid, $3, $4, (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid, $4) RETURNING id::text`,
			infra, systemUser, start, closed).Scan(&id)
	case "downtime":
		err = tx.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by)
			VALUES ($1::uuid, $3, $4, 'manual', $2::uuid) RETURNING id::text`, infra, systemUser, start, closed).Scan(&id)
	default:
		t.Fatalf("unbekannte Art %q", kind)
	}
	must(t, err)
	// Im PDH erledigt zum Abschluss: der Auslöser setzt sonst die wirkliche Uhrzeit,
	// die Tests rechnen mit einem „heute“ im Jahr 2000.
	_, err = tx.Exec(ctx, `UPDATE `+Kinds[kind].Table+` SET closed_seen_at = $2 WHERE id = $1::uuid`, id, closed)
	must(t, err)
	return id
}

func archivedAt(t *testing.T, tx pgx.Tx, kind, id string) *time.Time {
	t.Helper()
	var at *time.Time
	must(t, tx.QueryRow(context.Background(), `SELECT archived_at FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&at))
	return at
}

var allKinds = []string{"ticket", "fault", "task", "maintenance_task", "setup", "downtime"}

func TestKindsComplete(t *testing.T) {
	for _, k := range allKinds {
		kd, ok := Kinds[k]
		if !ok || kd.Key != k || kd.Table == "" || kd.HistoryRef == "" || kd.DoneCond == "" || kd.ClosedExpr == "" {
			t.Errorf("Art %q unvollständig: %+v", k, kd)
		}
		if appsettings.ArchiveDaysKeys[k] == "" {
			t.Errorf("Art %q ohne Einstellung der Archiv-Tage", k)
		}
	}
	if len(Kinds) != len(allKinds) || len(appsettings.ArchiveDaysKeys) != len(allKinds) {
		t.Errorf("Kinds hat %d Einträge, erwartet %d", len(Kinds), len(allKinds))
	}
}

func TestDueArchivesAfterDays(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			old := newDone(t, tx, kind, 11)
			young := newDone(t, tx, kind, 9)
			n, err := Due(ctx, tx, kind, 10, testNow, systemUser)
			must(t, err)
			if n != 1 {
				t.Fatalf("archiviert = %d, erwartet 1", n)
			}
			if at := archivedAt(t, tx, kind, old); at == nil || !at.Equal(testNow) {
				t.Fatalf("11 Tage alter Eintrag: archived_at = %v, erwartet %v", at, testNow)
			}
			if at := archivedAt(t, tx, kind, young); at != nil {
				t.Fatalf("9 Tage alter Eintrag archiviert: %v", at)
			}
			var by *string
			must(t, tx.QueryRow(ctx, `SELECT archived_by::text FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, old).Scan(&by))
			if by == nil || *by != systemUser {
				t.Fatalf("archived_by = %v, erwartet Systembenutzer", by)
			}
			var hist int
			must(t, tx.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid
				AND message = 'Automatisch archiviert' AND created_by = $3::uuid`, Kinds[kind].HistoryRef, old, systemUser).Scan(&hist))
			if hist != 1 {
				t.Fatalf("Verlaufseinträge = %d, erwartet 1", hist)
			}
			arch, err := Archived(ctx, tx, kind, old)
			must(t, err)
			if !arch {
				t.Fatal("Archived meldet den archivierten Eintrag nicht")
			}
			arch, err = Archived(ctx, tx, kind, young)
			must(t, err)
			if arch {
				t.Fatal("Archived meldet einen nicht archivierten Eintrag")
			}
		})
	}
}

// Erledigt ohne resolved_at (Status „geschlossen“ ohne Abschlusszeit, z. B. verworfene
// Aufgabe): die Frist zählt ab updated_at.
func TestDueClosedWithoutResolvedAt(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"ticket", "fault", "task"} {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			old := newDone(t, tx, kind, 11)
			young := newDone(t, tx, kind, 9)
			for _, id := range []string{old, young} {
				_, err := tx.Exec(ctx, `UPDATE `+Kinds[kind].Table+` SET status = 'closed', resolved_at = NULL WHERE id = $1::uuid`, id)
				must(t, err)
			}
			n, err := Due(ctx, tx, kind, 10, testNow, systemUser)
			must(t, err)
			if n != 1 {
				t.Fatalf("archiviert = %d, erwartet 1", n)
			}
			if at := archivedAt(t, tx, kind, old); at == nil {
				t.Fatal("geschlossen ohne resolved_at, 11 Tage alt: nicht archiviert")
			}
			if at := archivedAt(t, tx, kind, young); at != nil {
				t.Fatalf("geschlossen ohne resolved_at, 9 Tage alt: archiviert %v", at)
			}
		})
	}
}

func TestDueZeroNever(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	id := newDone(t, tx, "ticket", 400)
	for _, days := range []int{0, -1} {
		n, err := Due(ctx, tx, "ticket", days, testNow, systemUser)
		must(t, err)
		if n != 0 {
			t.Fatalf("Tage %d: archiviert = %d, erwartet 0", days, n)
		}
	}
	if at := archivedAt(t, tx, "ticket", id); at != nil {
		t.Fatalf("mit 0 Tagen archiviert: %v", at)
	}
}

func TestDueRespectsUnarchivedAt(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			recent := newDone(t, tx, kind, 30)
			older := newDone(t, tx, kind, 30)
			_, err := tx.Exec(ctx, `UPDATE `+Kinds[kind].Table+` SET unarchived_at = $2 WHERE id = $1::uuid`, recent, ago(2))
			must(t, err)
			_, err = tx.Exec(ctx, `UPDATE `+Kinds[kind].Table+` SET unarchived_at = $2 WHERE id = $1::uuid`, older, ago(11))
			must(t, err)
			n, err := Due(ctx, tx, kind, 10, testNow, systemUser)
			must(t, err)
			if n != 1 {
				t.Fatalf("archiviert = %d, erwartet 1", n)
			}
			if at := archivedAt(t, tx, kind, recent); at != nil {
				t.Fatalf("vor 2 Tagen zurückgeholt und schon wieder archiviert: %v", at)
			}
			if at := archivedAt(t, tx, kind, older); at == nil {
				t.Fatal("vor 11 Tagen zurückgeholt, aber nicht archiviert")
			}
		})
	}
}

func TestDueSilent(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newDone(t, tx, kind, 20)
			// Das Anlegen selbst stellt einen Hinweis „created“ ein – gezählt wird nur, was der Lauf hinzufügt.
			queued := func() int {
				var q int
				must(t, tx.QueryRow(ctx, `SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid`, id).Scan(&q))
				return q
			}
			before := queued()
			n, err := Due(ctx, tx, kind, 10, testNow, systemUser)
			must(t, err)
			if n != 1 {
				t.Fatalf("archiviert = %d, erwartet 1", n)
			}
			if q := queued() - before; q != 0 {
				t.Fatalf("Änderungshinweise durch den Lauf = %d, erwartet 0", q)
			}
			// Die Einstellung gilt nur während des Laufs, danach wie vorher.
			var silent string
			must(t, tx.QueryRow(ctx, `SELECT COALESCE(current_setting('pdh.sync_silent', true), '')`).Scan(&silent))
			if silent == "1" {
				t.Fatal("pdh.sync_silent bleibt nach dem Lauf gesetzt")
			}
		})
	}
}

func TestDueKeepsUpdatedAt(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"ticket", "fault", "task", "maintenance_task", "setup"} {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newDone(t, tx, kind, 20)
			var before, after time.Time
			must(t, tx.QueryRow(ctx, `SELECT updated_at FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&before))
			_, err := Due(ctx, tx, kind, 10, testNow, systemUser)
			must(t, err)
			must(t, tx.QueryRow(ctx, `SELECT updated_at FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&after))
			if !after.Equal(before) {
				t.Fatalf("updated_at geändert: %v → %v", before, after)
			}
		})
	}
}

func TestDueSkipsOpen(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newDone(t, tx, kind, 40)
			// Wieder öffnen: alter Abschluss bleibt stehen, der Eintrag ist aber offen.
			var reopen string
			switch kind {
			case "ticket":
				reopen = `UPDATE tickets SET status = 'open' WHERE id = $1::uuid`
			case "fault":
				reopen = `UPDATE faults SET status = 'in_progress' WHERE id = $1::uuid`
			case "task":
				reopen = `UPDATE tasks SET status = 'open' WHERE id = $1::uuid`
			case "maintenance_task":
				reopen = `UPDATE maintenance_tasks SET status = 'open' WHERE id = $1::uuid`
			case "setup":
				reopen = `UPDATE setup_times SET status = 'running', ended_at = NULL WHERE id = $1::uuid`
			case "downtime":
				reopen = `UPDATE downtimes SET ended_at = NULL WHERE id = $1::uuid`
			}
			_, err := tx.Exec(ctx, reopen, id)
			must(t, err)
			n, err := Due(ctx, tx, kind, 10, testNow, systemUser)
			must(t, err)
			if n != 0 {
				t.Fatalf("archiviert = %d, erwartet 0", n)
			}
			if at := archivedAt(t, tx, kind, id); at != nil {
				t.Fatalf("offener Eintrag archiviert: %v", at)
			}
		})
	}
}

func TestDueSkipsAlreadyArchived(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	id := newDone(t, tx, "fault", 40)
	first := ago(35)
	_, err := tx.Exec(ctx, `UPDATE faults SET archived_at = $2 WHERE id = $1::uuid`, id, first)
	must(t, err)
	n, err := Due(ctx, tx, "fault", 10, testNow, systemUser)
	must(t, err)
	if n != 0 {
		t.Fatalf("archiviert = %d, erwartet 0", n)
	}
	if at := archivedAt(t, tx, "fault", id); at == nil || !at.Equal(first) {
		t.Fatalf("archived_at überschrieben: %v", at)
	}
}

func TestUnknownKind(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	if _, err := Due(ctx, tx, "kvp", 10, testNow, systemUser); err == nil {
		t.Fatal("Due mit unbekannter Art ohne Fehler")
	}
	if _, err := Archived(ctx, tx, "kvp", systemUser); err == nil {
		t.Fatal("Archived mit unbekannter Art ohne Fehler")
	}
}

func TestMigration248Rights(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	want := map[string]string{
		"tickets.reopen":     "Tickets",
		"faults.reopen":      "Störungen",
		"tasks.reopen":       "Aufgaben & Projekte",
		"maintenance.reopen": "Wartung",
		"setup.reopen":       "Infrastruktur & Anlagen",
		"downtime.reopen":    "Infrastruktur & Anlagen",
	}
	for key, cat := range want {
		var got string
		must(t, pool.QueryRow(ctx, `SELECT category FROM permissions WHERE key = $1`, key).Scan(&got))
		if got != cat {
			t.Errorf("%s: Kategorie %q, erwartet %q", key, got, cat)
		}
		for _, role := range []string{"admin", "manager"} {
			var n int
			must(t, pool.QueryRow(ctx, `SELECT count(*) FROM role_permissions rp
				JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
				WHERE r.key = $1 AND p.key = $2`, role, key).Scan(&n))
			if n != 1 {
				t.Errorf("%s fehlt bei Rolle %s", key, role)
			}
		}
	}
}
