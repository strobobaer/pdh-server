package extsync

import (
	"context"
	"testing"
	"time"
)

// bulkImport legt n importierte Störungen mit Verknüpfung, Herkunftsvermerk und je einem Kommentar an.
func (f *inFix) bulkImport(n int) {
	f.t.Helper()
	ctx := context.Background()
	tx, err := f.sf.pool.Begin(ctx)
	must(f.t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `SELECT set_config('pdh.sync_origin','1',true), set_config('pdh.sync_silent','1',true)`)
	must(f.t, err)
	_, err = tx.Exec(ctx, `
		WITH ins AS (
			INSERT INTO faults (title, status, created_by, origin)
			SELECT 'Last ' || g, 'detected'::fault_status, $2::uuid, 'sync' FROM generate_series(1, $3::int) g
			RETURNING id, title)
		, lnk AS (
			INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id)
			SELECT $1::uuid, '["' || substr(title, 6) || '"]', 'fault', id FROM ins RETURNING ref_id)
		, com AS (
			INSERT INTO fault_comments (fault_id, user_id, text)
			SELECT id, $2::uuid, 'Kommentar' FROM ins RETURNING 1)
		SELECT 1`, f.p.ID, systemUser, n)
	must(f.t, err)
	must(f.t, tx.Commit(ctx))
}

func TestPurgeThreeThousandUnderMinute(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefFault})
	const n = 3000
	before := f.count(`SELECT count(*) FROM faults WHERE origin = 'sync'`)
	f.bulkImport(n)
	ctx := context.Background()

	start := time.Now()
	items, err := SelectImports(ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
	must(t, err)
	if len(items) != n {
		t.Fatalf("ausgewählt %d statt %d", len(items), n)
	}
	dry, err := f.sf.s.PurgeImports(ctx, f.p.ID, items, PurgeOptions{Dry: true, Allowed: allowAll})
	must(t, err)
	tDry := time.Since(start)
	if len(dry.Outcomes) != n || dry.Deleted[RefFault] != n {
		t.Fatalf("Vorschau: %d Ergebnisse, %d löschbar", len(dry.Outcomes), dry.Deleted[RefFault])
	}
	start = time.Now()
	res, err := f.sf.s.PurgeImports(ctx, f.p.ID, items, PurgeOptions{Allowed: allowAll})
	must(t, err)
	tRun := time.Since(start)
	t.Logf("Vorschau %v, Löschen %v", tDry, tRun)
	if res.Deleted[RefFault] != n || f.count(`SELECT count(*) FROM faults WHERE origin = 'sync'`) != before {
		t.Fatalf("gelöscht %d", res.Deleted[RefFault])
	}
	if tDry > time.Minute || tRun > time.Minute {
		t.Fatalf("zu langsam: Vorschau %v, Löschen %v", tDry, tRun)
	}
}
