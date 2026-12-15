package extsync

import (
	"context"
	"testing"
)

func newUUID(t *testing.T, f *storeFixture) string {
	t.Helper()
	var id string
	must(t, f.pool.QueryRow(context.Background(), `SELECT pdh_uuid_v7()::text`).Scan(&id))
	return id
}

func TestPurgeStoreRoundTrip(t *testing.T) {
	f := newInFix(t, fixOpt{})
	ctx := context.Background()
	id, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, ProfileName: f.p.Name, UserID: systemUser,
		Reason: "Test", Selection: `{"kinds":["ticket"]}`, Refetch: true})
	must(t, err)
	t.Cleanup(func() { _, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM sync_purges WHERE id = $1::uuid`, id) })
	must(t, f.sf.s.AddPurgeItems(ctx, id, []PurgeItemRow{{Kind: "ticket", RefID: newUUID(t, f.sf), ForeignKey: "7",
		Title: "Lager", Result: "geloescht"}}))
	must(t, f.sf.s.FinishPurge(ctx, id, "fertig", "", map[string]int{"ticket": 1}, map[string]int{}))
	// Das Protokoll überlebt das Löschen des Profils.
	must(t, f.sf.s.DeleteProfile(ctx, f.p.ID))
	got, err := f.sf.s.Purges(ctx, f.p.ID, 10)
	must(t, err)
	if len(got) != 1 || got[0].State != "fertig" || got[0].Deleted["ticket"] != 1 || !got[0].Refetch {
		t.Fatalf("Protokoll: %+v", got)
	}
	items, err := f.sf.s.PurgeItems(ctx, id)
	must(t, err)
	if len(items) != 1 || items[0].ForeignKey != "7" {
		t.Fatalf("Vorgänge: %+v", items)
	}
}

func TestPurgeOnlyOneRunning(t *testing.T) {
	f := newInFix(t, fixOpt{})
	ctx := context.Background()
	id, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, Reason: "a"})
	must(t, err)
	t.Cleanup(func() { _, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM sync_purges WHERE id = $1::uuid`, id) })
	if _, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, Reason: "b"}); err == nil {
		t.Fatal("zweiter laufender Auftrag angenommen")
	}
}

func TestSyncRunsAcceptPurgeDirection(t *testing.T) {
	f := newInFix(t, fixOpt{})
	if _, err := f.sf.s.StartRun(context.Background(), f.p.ID, DirPurge); err != nil {
		t.Fatalf("Richtung loeschen: %v", err)
	}
}
