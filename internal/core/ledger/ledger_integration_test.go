//go:build integration

package ledger

// Tagessiegel gegen eine eigene Wegwerf-Datenbank (die Siegel lassen sich nie wieder entfernen).

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
	"pdh/pkg/testdb"
)

func sealDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	own, drop, err := testdb.CreateDatabase(ctx, dsn, "pdh_seal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	pool, err := pgxpool.New(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestSealAndVerify(t *testing.T) {
	pool := sealDB(t)
	ctx := context.Background()
	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	day := func(offset int) string {
		return str(`SELECT (pdh_local_day(now()) + $1::int)::text`, offset)
	}
	// Eingriff, wie ihn nur jemand mit Datenbankrechten kann
	tamper := func(q string, args ...any) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	verify := func() Report {
		t.Helper()
		r, err := Verify(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// Frische Datenbank: nur das Ur-Siegel, bis gestern ist nichts nachzuholen
	if n, err := Seal(ctx, pool); err != nil || n != 0 {
		t.Fatalf("Seal: %d, %v", n, err)
	}
	if r := verify(); !r.OK() || r.Since != day(-1) || r.Until != day(-1) {
		t.Fatalf("Bericht: %+v", r)
	}

	user := str(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ('s', 's@x', 'x', 'S', 'S') RETURNING id::text`)
	node := str(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal', 'regal', $1::uuid) RETURNING id::text`, user)
	part := str(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ('P1', 'Teil', $1::uuid) RETURNING id::text`, user)
	move := func(offset, before, after int) string {
		return str(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, created_at)
			VALUES ($1::uuid, 'in', 1, $2::int, $3::int, $4::uuid, $5::uuid, pdh_local_day_start(pdh_local_day(now()) + $6::int) + INTERVAL '12 hours') RETURNING id::text`,
			part, before, after, user, node, offset)
	}
	m0 := move(0, 0, 1)
	move(2, 1, 2)

	// „Heute“ in drei Tagen: heute, morgen und übermorgen werden in Reihenfolge nachgeholt
	n, err := sealBefore(ctx, pool, day(3))
	if err != nil || n != 3 {
		t.Fatalf("Nachlauf: %d, %v", n, err)
	}
	if got := str(`SELECT string_agg(rows::text, ',' ORDER BY day) FROM ledger_seals WHERE kind = 'day'`); got != "1,0,1" {
		t.Fatalf("Zeilen je Tag: %s", got)
	}
	if got := str(`SELECT bool_and(s.prev_hash = p.hash)::text FROM ledger_seals s JOIN ledger_seals p ON p.day = s.day - 1`); got != "true" {
		t.Fatal("Kette nicht verbunden")
	}
	if n, err := sealBefore(ctx, pool, day(3)); err != nil || n != 0 {
		t.Fatalf("zweiter Lauf: %d, %v", n, err)
	}
	if r := verify(); !r.OK() || r.Until != day(2) {
		t.Fatalf("Bericht: %+v", r)
	}

	// Geänderte Zeile: genau dieser Tag weicht ab (die Kette rechnet mit den gespeicherten Werten)
	tamper(`UPDATE stock_movements SET qty = 99 WHERE id = $1::uuid`, m0)
	if r := verify(); r.OK() || !slices.Equal(r.Deviating, []string{day(0)}) || len(r.Missing) != 0 {
		t.Fatalf("Eingriff: %+v", r)
	}
	tamper(`UPDATE stock_movements SET qty = 1 WHERE id = $1::uuid`, m0)
	// Entferntes Siegel: der Tag fehlt
	tamper(`DELETE FROM ledger_seals WHERE day = $1::date`, day(1))
	if r := verify(); r.OK() || !slices.Equal(r.Missing, []string{day(1)}) || len(r.Deviating) != 0 {
		t.Fatalf("fehlendes Siegel: %+v", r)
	}
	// Ohne Ur-Siegel ist nichts belegt
	tamper(`DELETE FROM ledger_seals`)
	if r := verify(); r.OK() || !r.NoBase {
		t.Fatalf("ohne Ur-Siegel: %+v", r)
	}
	if _, err := Seal(ctx, pool); err == nil {
		t.Fatal("ohne Ur-Siegel darf nicht versiegelt werden")
	}
}

func TestVerifyNamesRestores(t *testing.T) {
	pool := sealDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO ledger_seal_events (kind, message, details)
		VALUES ('restore', 'Sicherung wiederhergestellt', '{"backup_day":"2026-01-02","restore_day":"2026-01-05"}')`); err != nil {
		t.Fatal(err)
	}
	r, err := Verify(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Restores) != 1 || r.Restores[0].BackupDay != "2026-01-02" || r.Restores[0].RestoreDay != "2026-01-05" {
		t.Fatalf("Wiederherstellungen: %+v", r.Restores)
	}
}
