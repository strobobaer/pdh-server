//go:build integration

package vorgnr

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

const migDir = "../../../migrations"

func adminPool(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, dsn
}

// freshDB legt eine leere Datenbank an (nur Migrationen bis maxVersion, wenn > 0) und räumt sie danach weg.
func freshDB(t *testing.T, maxVersion int) *pgxpool.Pool {
	t.Helper()
	admin, dsn := adminPool(t)
	ctx := context.Background()
	name := fmt.Sprintf("vorgnr_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Skipf("keine Datenbank anlegbar: %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) })
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dir := migDir
	if maxVersion > 0 {
		dir = t.TempDir()
		files, _ := filepath.Glob(filepath.Join(migDir, "*"))
		for _, f := range files {
			base := filepath.Base(f)
			var v int
			if _, err := fmt.Sscanf(base, "%d_", &v); err == nil && v > maxVersion {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, base), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := database.RunMigrations(ctx, pool, dir); err != nil {
		t.Fatal(err)
	}
	return pool
}

func seedBase(t *testing.T, pool *pgxpool.Pool) (user, infra string) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, first_name, last_name) VALUES ('vn','x','V','N') RETURNING id::text`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Presse', 'plant') RETURNING id::text`).Scan(&infra); err != nil {
		t.Fatal(err)
	}
	return
}

// insert legt einen Vorgang der Art an (nur die Pflichtspalten) und liefert Nummer.
func insert(t *testing.T, pool *pgxpool.Pool, a Art, user, infra, title string, createdAt time.Time) int {
	t.Helper()
	var q string
	var args []any
	switch a {
	case Stoerung:
		q, args = `INSERT INTO faults (title, created_by, created_at) VALUES ($1, $2::uuid, $3) RETURNING number`, []any{title, user, createdAt}
	case Ticket:
		q, args = `INSERT INTO tickets (title, created_by, infrastructure_id, created_at) VALUES ($1, $2::uuid, $3::uuid, $4) RETURNING number`, []any{title, user, infra, createdAt}
	case Aufgabe:
		q, args = `INSERT INTO tasks (title, created_by, created_at) VALUES ($1, $2::uuid, $3) RETURNING number`, []any{title, user, createdAt}
	case Wartung:
		q, args = `INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by, created_at) VALUES ($1, $3::uuid, now(), $2::uuid, $4) RETURNING number`, []any{title, user, infra, createdAt}
	case Projekt:
		q, args = `INSERT INTO projects (name, created_by, created_at) VALUES ($1, $2::uuid, $3) RETURNING number`, []any{title, user, createdAt}
	}
	var n int
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s anlegen: %v", a, err)
	}
	return n
}

// Vergabe je Art, getrennte Zähler, Nummern werden nach Löschen nicht wiederverwendet.
func TestNumbersPerKindSeparateAndNeverReused(t *testing.T) {
	pool := freshDB(t, 0)
	user, infra := seedBase(t, pool)
	now := time.Now()
	for _, a := range Arten {
		for want := 1; want <= 2; want++ {
			if got := insert(t, pool, a, user, infra, fmt.Sprintf("%s %d", a, want), now); got != want {
				t.Errorf("%s: Nummer %d, erwartet %d (eigener Zähler je Art)", a, got, want)
			}
		}
	}
	// Ein Ticket mehr verändert den Zähler der Störungen nicht.
	insert(t, pool, Ticket, user, infra, "noch eins", now)
	if got := insert(t, pool, Stoerung, user, infra, "f3", now); got != 3 {
		t.Errorf("Störung nach Ticket: %d, erwartet 3", got)
	}
	// Löschen gibt die Nummer nicht frei.
	if _, err := pool.Exec(context.Background(), `DELETE FROM faults WHERE number = 3`); err != nil {
		t.Fatal(err)
	}
	if got := insert(t, pool, Stoerung, user, infra, "f4", now); got != 4 {
		t.Errorf("nach Löschen: %d, erwartet 4 (nie wiederverwenden)", got)
	}
	// Eindeutig: dieselbe Nummer von Hand geht nicht.
	if _, err := pool.Exec(context.Background(), `UPDATE faults SET number = 1 WHERE number = 4`); err == nil {
		t.Error("doppelte Nummer wurde angenommen")
	}
}

// 20 gleichzeitige Anlagen ohne Doppelte und ohne Lücken (Sequenz).
func TestNumbersParallelNoDuplicates(t *testing.T) {
	pool := freshDB(t, 0)
	user, infra := seedBase(t, pool)
	var wg sync.WaitGroup
	res := make(chan int, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res <- insert(t, pool, Ticket, user, infra, fmt.Sprintf("p%d", i), time.Now())
		}(i)
	}
	wg.Wait()
	close(res)
	seen := map[int]bool{}
	for n := range res {
		if seen[n] {
			t.Errorf("Nummer %d doppelt vergeben", n)
		}
		seen[n] = true
	}
	if len(seen) != 20 {
		t.Errorf("%d verschiedene Nummern, erwartet 20", len(seen))
	}
}

// Bestand: Eine Datenbank ohne Spalte (Stand vor 447) wird nach Anlegedatum nummeriert; neue Vorgänge folgen.
func TestNumbersBackfillByCreatedAt(t *testing.T) {
	pool := freshDB(t, 446)
	ctx := context.Background()
	var user, infra string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, first_name, last_name) VALUES ('vn','x','V','N') RETURNING id::text`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Presse', 'plant') RETURNING id::text`).Scan(&infra); err != nil {
		t.Fatal(err)
	}
	day := func(d int) time.Time { return time.Date(2026, 1, d, 8, 0, 0, 0, time.UTC) }
	// absichtlich nicht in Anlegereihenfolge eingefügt
	for _, c := range []struct {
		t string
		d int
	}{{"mitte", 15}, {"neu", 28}, {"alt", 2}} {
		if _, err := pool.Exec(ctx, `INSERT INTO faults (title, created_by, created_at, updated_at) VALUES ($1, $2::uuid, $3, $3)`, c.t, user, day(c.d)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO tickets (title, created_by, infrastructure_id, created_at, updated_at) VALUES ($1, $2::uuid, $3::uuid, $4, $4)`, c.t, user, infra, day(c.d)); err != nil {
			t.Fatal(err)
		}
	}
	// gleiches Anlegedatum: die id entscheidet
	if _, err := pool.Exec(ctx, `INSERT INTO tasks (title, created_by, created_at, updated_at) VALUES ('t1', $1::uuid, $2, $2), ('t2', $1::uuid, $2, $2)`, user, day(5)); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, pool, migDir); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT title, number, updated_at = $1 AND title = 'alt' OR updated_at <> $1 FROM faults ORDER BY number`, day(2))
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for rows.Next() {
		var title string
		var n int
		var untouched bool
		if err := rows.Scan(&title, &n, &untouched); err != nil {
			t.Fatal(err)
		}
		order = append(order, fmt.Sprintf("%d:%s", n, title))
	}
	rows.Close()
	if got := strings.Join(order, " "); got != "1:alt 2:mitte 3:neu" {
		t.Errorf("Bestand der Störungen: %s", got)
	}
	// Änderungsdatum bleibt (die Nummerierung täuscht keine Änderung vor)
	var changed int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM faults WHERE updated_at <> created_at`).Scan(&changed); err != nil || changed != 0 {
		t.Errorf("updated_at verändert: %d (%v)", changed, err)
	}
	var tn []string
	trows, _ := pool.Query(ctx, `SELECT title, number FROM tasks ORDER BY number`)
	for trows.Next() {
		var title string
		var n int
		_ = trows.Scan(&title, &n)
		tn = append(tn, fmt.Sprintf("%d:%s", n, title))
	}
	trows.Close()
	if len(tn) != 2 || tn[0][0] != '1' || tn[1][0] != '2' {
		t.Errorf("Aufgaben: %v", tn)
	}
	// Leere Tabellen (Wartung, Projekte) beginnen bei 1; Bestandsarten setzen fort.
	if got := insert(t, pool, Stoerung, user, infra, "danach", time.Now()); got != 4 {
		t.Errorf("neue Störung nach Bestand: %d, erwartet 4", got)
	}
	if got := insert(t, pool, Wartung, user, infra, "w", time.Now()); got != 1 {
		t.Errorf("erster Wartungsauftrag: %d, erwartet 1", got)
	}
	// Zweiter Lauf ändert nichts (Migration schon eingespielt).
	if err := database.RunMigrations(ctx, pool, migDir); err != nil {
		t.Fatal(err)
	}
}

// Nummer des Vorgangs wird auch in den Titeln der Suche/Tafel gefunden: SQL-Ausdruck passt zu Format.
func TestSQLMatchesFormat(t *testing.T) {
	pool := freshDB(t, 0)
	user, infra := seedBase(t, pool)
	insert(t, pool, Stoerung, user, infra, "Öldruck", time.Now())
	var got string
	if err := pool.QueryRow(context.Background(), `SELECT `+SQLTitle(Stoerung, "f", "f.title")+` FROM faults f`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != Format(Stoerung, 1)+" · Öldruck" {
		t.Errorf("SQLTitle = %q", got)
	}
}
