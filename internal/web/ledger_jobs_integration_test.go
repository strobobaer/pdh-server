//go:build integration

package web

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Nachlauf Protokolle (FE-9): jede abgeschlossene Inventur bekommt ihr Protokoll genau einmal;
// Inventuren von vor der Festschreibung nur auf Knopfdruck (FE-34).
func TestStocktakeProtocolFollowUp(t *testing.T) {
	e := newRestoreEnv(t, 0)
	user, node, _ := e.seed()
	session := func() string {
		return e.str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, node, user)
	}
	book := func(id string) {
		e.exec(`UPDATE inventory_sessions SET status = 'booked', booked_by = $2::uuid, booked_at = now() WHERE id = $1::uuid`, id, user)
	}
	session() // offen
	booked := session()
	book(booked)
	cancelled := session()
	e.exec(`UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now(), cancel_reason = 'Testabbruch der Zählung' WHERE id = $1::uuid`, cancelled, user)
	reversed := session()
	book(reversed)
	e.exec(`UPDATE inventory_sessions SET status = 'reversed', reversed_by = $2::uuid, reversed_at = now(), reversed_reason = 'Teststorno der Inventur' WHERE id = $1::uuid`, reversed, user)
	legacy := session() // vor der Festschreibung gebucht: Ereignis mit Kennzeichen wie aus der Migration
	e.exec(`INSERT INTO inventory_session_events (session_id, kind, details) VALUES ($1::uuid, 'booked', '{"legacy": true}')`, legacy)

	ctx := context.Background()
	if made, failed := e.h.runStocktakeProtocols(ctx); made != 0 || failed != 0 {
		t.Fatalf("ohne PDF-Erzeugung: %d/%d", made, failed)
	}
	broken := true
	e.h.stocktakeProtocol = func(ctx context.Context, tx pgx.Tx, id, kind string) error {
		if _, err := tx.Exec(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by, doc_kind, sha256)
			VALUES ('stocktake', $1::uuid, 'p.pdf', 'stocktake/p.pdf', 'application/pdf', 1, $2::uuid, $3, repeat('a', 64))`, id, user, kind); err != nil {
			return err
		}
		if broken && id == cancelled {
			return errors.New("PDF kaputt")
		}
		return nil
	}
	docs := func() string {
		return e.str(`SELECT COALESCE(string_agg(ref_id::text || ' ' || doc_kind, ',' ORDER BY ref_id, doc_kind), '') FROM attachments`)
	}
	// ein Fehler hält die anderen nicht auf und hinterlässt nichts Halbes
	if made, failed := e.h.runStocktakeProtocols(ctx); made != 3 || failed != 1 {
		t.Fatalf("erster Lauf: %d/%d %s", made, failed, docs())
	}
	broken = false
	if made, failed := e.h.runStocktakeProtocols(ctx); made != 1 || failed != 0 {
		t.Fatalf("zweiter Lauf: %d/%d", made, failed)
	}
	want := e.str(`SELECT string_agg(x, ',' ORDER BY x) FROM unnest(ARRAY[$1::text || ' stocktake_protocol', $2::text || ' stocktake_protocol',
		$3::text || ' stocktake_protocol', $3::text || ' stocktake_reversal']) x`, booked, cancelled, reversed)
	if got := docs(); got != want {
		t.Fatalf("Anhänge: %s, erwartet %s", got, want)
	}
	if made, err := e.h.ensureStocktakeProtocol(ctx, booked, stocktakeDocProtocol); made || err != nil {
		t.Fatalf("doppelt erzeugt: %v %v", made, err)
	}
}

// Siegellauf: nicht am Spiegel und nicht während der Wartungssperre.
func TestLedgerSealJob(t *testing.T) {
	e := newRestoreEnv(t, 0)
	ctx := context.Background()
	// ein nachzuholender Tag: Ur-Siegel liegt zwei Tage zurück
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, q := range []string{`SET LOCAL session_replication_role = replica`, `UPDATE ledger_seals SET day = day - 2 WHERE kind = 'base'`} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	e.h.mlock.locked = true
	if e.h.runLedgerSeal(ctx) {
		t.Error("lief trotz Wartungssperre")
	}
	e.h.mlock.locked = false
	e.h.SetMirror(MirrorInfo{On: true})
	if e.h.runLedgerSeal(ctx) {
		t.Error("lief am Spiegel")
	}
	e.want("1", `SELECT count(*)::text FROM ledger_seals`)
	e.h.SetMirror(MirrorInfo{})
	if !e.h.runLedgerSeal(ctx) {
		t.Fatal("kein Lauf")
	}
	e.want("3", `SELECT count(*)::text FROM ledger_seals`)
}
