//go:build integration

package web

// Wiederherstellung mit festgeschriebenem Lagerbuch (Inventur Paket A, FE-7, FE-16, FE-17).
// Jeder Test legt sich eine eigene Wegwerf-Datenbank an.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/ledger"
	"pdh/pkg/database"
	"pdh/pkg/testdb"
)

type restoreEnv struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	h    *Handler
}

// newRestoreEnv: leere Datenbank, Migrationen bis upTo (0 = alle); Arbeitsverzeichnis ist das
// Projektverzeichnis (reapplyMigrations liest „migrations“).
func newRestoreEnv(t *testing.T, upTo int) *restoreEnv {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	own, drop, err := testdb.CreateDatabase(ctx, dsn, "pdh_restore")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	pool, err := pgxpool.New(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	t.Chdir("../..")
	dir := "migrations"
	if upTo > 0 {
		dir = t.TempDir()
		entries, err := os.ReadDir("migrations")
		if err != nil {
			t.Fatal(err)
		}
		for _, en := range entries {
			num, _, _ := strings.Cut(en.Name(), "_")
			if v, err := strconv.Atoi(num); err != nil || v > upTo || !strings.HasSuffix(en.Name(), ".up.sql") {
				continue
			}
			sql, err := os.ReadFile(filepath.Join("migrations", en.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, en.Name()), sql, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := database.RunMigrations(ctx, pool, dir); err != nil {
		t.Fatal(err)
	}
	pool.Reset() // neue ENUM-Werte
	t.Setenv("PDH_BACKUP_DIR", t.TempDir())
	return &restoreEnv{t: t, ctx: ctx, pool: pool, h: &Handler{db: pool}}
}

func (e *restoreEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *restoreEnv) str(q string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&s); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (e *restoreEnv) want(want, q string, args ...any) {
	e.t.Helper()
	if got := e.str(q, args...); got != want {
		e.t.Errorf("%s: %q, erwartet %q", q, got, want)
	}
}

// seed: Benutzer, Lagerort, Teil.
func (e *restoreEnv) seed() (user, node, part string) {
	e.t.Helper()
	user = e.str(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ('r', 'r@x', 'x', 'R', 'R') RETURNING id::text`)
	node = e.str(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal', 'regal', $1::uuid) RETURNING id::text`, user)
	part = e.str(`INSERT INTO spare_parts (part_number, name, created_by, price) VALUES ('P1', 'Teil', $1::uuid, 2) RETURNING id::text`, user)
	return
}

func (e *restoreEnv) backup() string {
	e.t.Helper()
	_, file, err := e.h.createBackup(e.ctx, []string{backupCompDatabase}, "manual", "", "")
	if err != nil {
		e.t.Fatal(err)
	}
	return file
}

func (e *restoreEnv) restore(file string) string {
	e.t.Helper()
	notes, err := e.h.restoreBackup(e.ctx, file, []string{backupCompDatabase}, "", false)
	if err != nil {
		e.t.Fatal(err)
	}
	e.pool.Reset()
	return notes
}

// checkFrozen: alle Auslöser wieder an, Buchungen weiter festgeschrieben, Siegel stimmen.
func (e *restoreEnv) checkFrozen() ledger.Report {
	e.t.Helper()
	e.want("0", `SELECT count(*)::text FROM pg_trigger WHERE NOT tgisinternal AND tgenabled <> 'O'`)
	for _, q := range []string{`UPDATE stock_movements SET notes = 'x'`, `DELETE FROM stock_movements`, `TRUNCATE ledger_seals`} {
		if _, err := e.pool.Exec(e.ctx, q); err == nil {
			e.t.Errorf("nicht abgelehnt: %s", q)
		}
	}
	r, err := ledger.Verify(e.ctx, e.pool)
	if err != nil {
		e.t.Fatal(err)
	}
	if !r.OK() {
		e.t.Errorf("Lagerbuch nach der Wiederherstellung: %+v", r)
	}
	return r
}

const restoreTestMove = `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, created_at)
	VALUES ($1::uuid, 'in', 1, $2::int, $2::int + 1, $3::uuid, $4::uuid, now() + $5::int * INTERVAL '1 day')`

func TestRestoreFrozenLedger(t *testing.T) {
	e := newRestoreEnv(t, 0)
	user, node, part := e.seed()
	e.exec(restoreTestMove, part, 0, user, node, 0)
	session := e.str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, node, user)
	e.exec(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid)`, session, node)
	e.exec(`UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now(), cancel_reason = 'Testabbruch der Zählung' WHERE id = $1::uuid`, session, user)
	// Siegel für heute, damit die Sicherung eine Kette aus Ur- und Tagessiegel enthält
	e.exec(`INSERT INTO ledger_seals (day, rows, hash, prev_hash)
		SELECT pdh_local_day(now()), h.row_count, h.hash, b.hash FROM ledger_seals b
		 CROSS JOIN LATERAL pdh_ledger_hash(pdh_local_day_start(pdh_local_day(now())), pdh_local_day_start(pdh_local_day(now()) + 1), b.hash) h
		 WHERE b.kind = 'base'`)
	file := e.backup()
	e.exec(restoreTestMove, part, 1, user, node, 2) // nach der Sicherung gebucht (Tag noch offen)

	notes := e.restore(file)
	if !strings.Contains(notes, "Siegel bis") {
		t.Errorf("Hinweis fehlt: %s", notes)
	}
	e.want("1", `SELECT count(*)::text FROM stock_movements`)
	e.want("INV-"+e.str(`SELECT pdh_fiscal_year(now())`)+"-0001 cancelled", `SELECT number || ' ' || status::text FROM inventory_sessions`)
	r := e.checkFrozen()
	today := e.str(`SELECT pdh_local_day(now())::text`)
	if len(r.Restores) != 1 || r.Restores[0].BackupDay != today || r.Restores[0].RestoreDay != today || r.Restores[0].SealedUntil != today || r.Until != today {
		t.Fatalf("Ereignis: %+v", r)
	}

	// Der Verlauf der Wiederherstellungen bleibt, auch wenn die Sicherung ihn noch nicht kennt
	e.restore(file)
	if r := e.checkFrozen(); len(r.Restores) != 2 {
		t.Fatalf("Ereignisse nach der zweiten Wiederherstellung: %+v", r.Restores)
	}
}

// Der Verlauf dieses Servers gewinnt: eine Zeile der Sicherung mit derselben Kennung überschreibt ihn nicht.
func TestRestoreKeepsLocalSealEvents(t *testing.T) {
	e := newRestoreEnv(t, 0)
	id := e.str(`INSERT INTO ledger_seal_events (kind, message) VALUES ('restore', 'aus der Sicherung') RETURNING id::text`)
	file := e.backup()
	execFrozen(t, e.pool, `UPDATE ledger_seal_events SET message = 'Stand dieses Servers' WHERE id = $1::uuid`, id)

	e.restore(file)
	e.want("Stand dieses Servers", `SELECT message FROM ledger_seal_events WHERE id = $1::uuid`, id)
}

// Sicherung von vor Migration 282 (ohne Nummern, Zähleinträge, Siegel) zurückspielen.
func TestRestoreBackupFromBeforeLedger(t *testing.T) {
	e := newRestoreEnv(t, 281)
	user, node, part := e.seed()
	session := func(status string) string {
		id := e.str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by, created_at, booked_by, booked_at)
			VALUES ($1::uuid, $1::uuid, $2::stocktake_status, $3::uuid, now() - INTERVAL '3 days',
			        CASE WHEN $2::text <> 'open' THEN $3::uuid END, CASE WHEN $2::text <> 'open' THEN now() - INTERVAL '3 days' END) RETURNING id::text`,
			node, status, user)
		e.exec(`INSERT INTO inventory_session_items (session_id, storage_node_id, part_id, expected_qty, counted_qty, counted_by, counted_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 4, 5, $4::uuid, now() - INTERVAL '3 days')`, id, node, part, user)
		return id
	}
	// Karte im alten Feld am Benutzer: muss als angelernte Karte zurückkommen
	e.exec(`UPDATE users SET rfid_uid = 'AB12CD34' WHERE id = $1::uuid`, user)
	booked := session("booked")
	session("cancelled")
	session("open")
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, reference, created_at)
		SELECT $1::uuid, 'inventory', 1, 4, 5, $2::uuid, $3::uuid, 'Inventur ' || left(s.id::text, 8), s.booked_at
		  FROM inventory_sessions s WHERE s.id = $4::uuid`, part, user, node, booked)
	file := e.backup()

	if err := database.RunMigrations(e.ctx, e.pool, "migrations"); err != nil {
		t.Fatal(err)
	}
	e.pool.Reset()
	// Stand nach dem Update, den die Wiederherstellung ersetzt
	other := e.str(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Neu', 'regal', $1::uuid) RETURNING id::text`, user)
	later := e.str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, other, user)
	e.exec(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid)`, later, other)

	notes := e.restore(file)
	if !strings.Contains(notes, "Sicherung von Schema 281") {
		t.Errorf("Hinweis fehlt: %s", notes)
	}
	e.want("1", `SELECT count(*)::text FROM user_cards WHERE user_id = $1::uuid AND uid_hash = pdh_card_hash('ab12cd34')`, user)
	e.want("0", `SELECT count(*)::text FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'users' AND column_name = 'rfid_uid'`)
	year := e.str(`SELECT pdh_fiscal_year(now() - INTERVAL '3 days')`)
	e.want("INV-"+year+"-0001,INV-"+year+"-0002,INV-"+year+"-0003", `SELECT string_agg(number, ',' ORDER BY number) FROM inventory_sessions`)
	e.want("3", `SELECT last::text FROM inventory_number_counters`)
	e.want("3 legacy", `SELECT count(*) || ' ' || min(source) FROM inventory_count_entries`)
	e.want("0", `SELECT count(*)::text FROM inventory_session_events x WHERE NOT EXISTS (SELECT 1 FROM inventory_sessions s WHERE s.id = x.session_id)`)
	e.want("0", `SELECT count(*)::text FROM inventory_session_nodes x WHERE NOT EXISTS (SELECT 1 FROM inventory_sessions s WHERE s.id = x.session_id)`)
	e.want(booked, `SELECT stocktake_id::text FROM stock_movements`)
	e.want("3", `SELECT count(*)::text FROM pg_attribute WHERE attrelid = 'inventory_sessions'::regclass
		AND attname IN ('fiscal_year', 'fiscal_year_end', 'seq') AND attnotnull`)
	if r := e.checkFrozen(); len(r.Restores) != 1 {
		t.Fatalf("Ereignis: %+v", r)
	}
	// das Ur-Siegel umfasst die zurückgespielten Altdaten
	e.want("true", `SELECT (rows > 0)::text FROM ledger_seals WHERE kind = 'base'`)
}

// Scheitert die Wiederherstellung mitten im Laden, bleibt alles wie es war – auch die
// Festschreibung.
func TestRestoreFailureKeepsLedgerFrozen(t *testing.T) {
	e := newRestoreEnv(t, 0)
	user, node, part := e.seed()
	e.exec(restoreTestMove, part, 0, user, node, 0)
	file := e.backup()
	// eine Prüfregel, an der das Laden der Sicherung scheitert (gilt auch bei abgeschalteten Auslösern)
	e.exec(`ALTER TABLE stock_movements ADD CONSTRAINT restore_test_fail CHECK (qty < 0) NOT VALID`)
	if _, err := e.h.restoreBackup(e.ctx, file, []string{backupCompDatabase}, "", false); err == nil {
		t.Fatal("Wiederherstellung hätte scheitern müssen")
	}
	e.pool.Reset()
	e.want("1", `SELECT count(*)::text FROM stock_movements`)
	e.want("0", `SELECT count(*)::text FROM ledger_seal_events WHERE kind = 'restore'`)
	e.checkFrozen()
}
