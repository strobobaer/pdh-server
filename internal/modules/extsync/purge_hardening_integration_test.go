package extsync

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPurgeStaleRunningDoesNotBlock(t *testing.T) {
	f := newInFix(t, fixOpt{})
	ctx := context.Background()
	var stale string
	must(t, f.sf.pool.QueryRow(ctx, `INSERT INTO sync_purges (profile_id, profile_name, user_name, reason, state, started_at)
		VALUES ($1::uuid, 'alt', 'x', 'alt', 'laufend', now() - interval '3 hours') RETURNING id::text`, f.p.ID).Scan(&stale))
	t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM sync_purges WHERE profile_id = $1::uuid`, f.p.ID)
	})
	id, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, Reason: "neu"})
	if err != nil {
		t.Fatalf("hängender Eintrag sperrt: %v", err)
	}
	old, err := f.sf.s.PurgeByID(ctx, stale)
	must(t, err)
	if old.State != "abgebrochen" || old.FinishedAt == nil {
		t.Fatalf("alter Eintrag: %+v", old)
	}
	// AbortPurge: schließt den laufenden Eintrag ab, einen fertigen nicht mehr
	must(t, f.sf.s.AbortPurge(ctx, id, "Absturz"))
	cur, _ := f.sf.s.PurgeByID(ctx, id)
	if cur.State != "fehlgeschlagen" || cur.Message != "Absturz" {
		t.Fatalf("abgeschlossen: %+v", cur)
	}
	must(t, f.sf.s.AbortPurge(ctx, id, "zweites Mal"))
	cur, _ = f.sf.s.PurgeByID(ctx, id)
	if cur.Message != "Absturz" {
		t.Fatalf("fertiger Eintrag überschrieben: %+v", cur)
	}
	// ohne Altersgrenze (kein Auftrag läuft mehr)
	id2, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, Reason: "noch einer"})
	must(t, err)
	n, err := f.sf.s.AbortPurges(ctx, 0, "Neustart")
	must(t, err)
	if n < 1 {
		t.Fatalf("abgebrochen: %d", n)
	}
	if p, _ := f.sf.s.PurgeByID(ctx, id2); p.State != "abgebrochen" {
		t.Fatalf("Zustand %q", p.State)
	}
}

func TestPurgeWritesProtocolPerRecord(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket})
	for i := int64(1); i <= 3; i++ {
		f.row(i, "M", "hoch", "offen")
	}
	f.run(RunOptions{})
	ctx := context.Background()
	pid, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, Reason: "t"})
	must(t, err)
	t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM sync_purges WHERE id = $1::uuid`, pid)
	})
	var seen []int
	_, err = f.sf.s.PurgeImports(ctx, f.p.ID, f.selectAll(), PurgeOptions{Allowed: allowAll, OnOutcome: func(o PurgeOutcome) {
		must(t, f.sf.s.AddPurgeItem(ctx, pid, PurgeItemRow{Kind: o.Item.Kind, RefID: o.Item.ID, ForeignKey: o.Item.ForeignKey, Result: o.Result}))
		items, _ := f.sf.s.PurgeItems(ctx, pid)
		seen = append(seen, len(items))
	}})
	must(t, err)
	if fmt.Sprint(seen) != "[1 2 3]" {
		t.Fatalf("Protokoll wächst nicht je Vorgang: %v", seen)
	}
}

func TestPurgeRefusedForeignKeyKeeps(t *testing.T) {
	keep := func(reason string, edited []string) *PurgeOutcome { return &PurgeOutcome{Result: PurgeKept, Reason: reason} }
	wrapped := fmt.Errorf("löschen: %w", &pgconn.PgError{Code: "23503", Message: "fk"})
	out, _, _, err := purgeRefused(PurgeItem{Kind: RefTicket}, wrapped, keep)
	if err != nil || out == nil || out.Reason != KeepStillUsed {
		t.Fatalf("23503: %v %+v", err, out)
	}
	if _, _, _, err := purgeRefused(PurgeItem{Kind: RefTicket}, errors.New("anderer Fehler"), keep); err == nil {
		t.Fatal("anderer Fehler muss abbrechen")
	}
}
