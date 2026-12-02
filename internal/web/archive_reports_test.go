package web

import (
	"net/http/httptest"
	"testing"
	"time"

	"pdh/internal/modules/ruesten"
	"pdh/internal/modules/stillstand"
)

// archivedSetup legt eine abgeschlossene Rüstzeit (30 min) an und archiviert sie.
func (f *setupFx) archivedSetup(infra string) string {
	f.t.Helper()
	now := time.Now()
	e, err := f.store.Create(f.ctx, ruesten.ManualInput{InfraID: infra, ReasonID: f.reason(), StartedAt: now.Add(-2 * time.Hour), EndedAt: ptrTime(now.Add(-90 * time.Minute))}, f.user())
	f.must(err)
	_, err = f.pool.Exec(f.ctx, `UPDATE setup_times SET archived_at = now() WHERE id = $1::uuid`, e.ID)
	f.must(err)
	return e.ID
}

func TestSetupReportCountsArchived(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("ar")
	id := f.archivedSetup(infra)
	since := time.Now().Add(-24 * time.Hour)
	agg, err := f.h.setupAggregate(f.ctx, []string{infra}, since, "setup")
	f.must(err)
	n := 0
	for _, a := range agg {
		n += a.Count
	}
	if n != 1 {
		t.Fatalf("Auswertung: %+v", agg)
	}
	ents, err := f.h.setupReportEntries(f.ctx, []string{infra}, since, "setup", func(string) string { return "" })
	f.must(err)
	if len(ents) != 1 || ents[0].ID != id {
		t.Fatalf("Einzelzeiten: %+v", ents)
	}
}

func TestDowntimeStatsCountArchived(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("dt")
	f.t.Cleanup(func() { f.pool.Exec(f.ctx, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, infra) })
	_, err := f.pool.Exec(f.ctx, `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin, archived_at)
		VALUES ($1::uuid, 'Test', now() - interval '2 hours', now() - interval '1 hour', 'manual', now())`, infra)
	f.must(err)
	st := stillstand.NewStore(f.pool)
	since := time.Now().Add(-24 * time.Hour)
	ivs, err := st.IntervalsSince(f.ctx, []string{infra}, since)
	f.must(err)
	if len(ivs) != 1 {
		t.Fatalf("Intervalle: %+v", ivs)
	}
	rs, err := st.StatsByReason(f.ctx, []string{infra}, since)
	f.must(err)
	if len(rs) != 1 || rs[0].Count != 1 {
		t.Fatalf("je Grund: %+v", rs)
	}
}

func TestInfraHistoryShowsArchivedSetup(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("ih")
	id := f.archivedSetup(infra)
	req := httptest.NewRequest("GET", "/infrastructure/"+infra+"/history", nil)
	res, err := f.h.loadInfraHistory(f.ctx, req, infra, infraHistoryFilter{Modules: []string{"setup"}, IncludeChildren: true}, 50)
	f.must(err)
	if len(res.Entries) != 1 || res.Entries[0].ID != id {
		t.Fatalf("Historie: %+v", res.Entries)
	}
}
