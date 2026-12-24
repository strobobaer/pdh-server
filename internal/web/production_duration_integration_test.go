//go:build integration

// Produktionszeit an Stillständen und Vorgängen, aus der Datenbank gelesen.
package web

import (
	"testing"
	"time"
)

func TestProductionDurationRecords(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	e := newATEnv(t)
	hall := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'building') RETURNING id::text`, "PDHalle"+e.sfx)
	t.Cleanup(func() { e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, hall) })
	h := &Handler{db: e.pool}
	uid := e.id(`INSERT INTO users (username, password_hash, first_name, last_name) VALUES ($1, 'x', 'PD', 'Test') RETURNING id::text`, "pd"+e.sfx)
	t.Cleanup(func() { e.pool.Exec(e.ctx, `DELETE FROM users WHERE id = $1::uuid`, uid) })
	// Fr 09.01.2026 13:00 bis Mo 12.01.2026 09:00 (Ortszeit): 90 + 120 Minuten nach Vorgabe
	fault := e.id(`INSERT INTO faults (title, infrastructure_id, detected_at, resolved_at, status, created_by)
		VALUES ($1, $2::uuid, '2026-01-09 13:00+01', '2026-01-12 09:00+01', 'resolved', $3::uuid) RETURNING id::text`, "PD"+e.sfx, hall, uid)
	t.Cleanup(func() { e.pool.Exec(e.ctx, `DELETE FROM faults WHERE id = $1::uuid`, fault) })
	d := h.recordDurationFor(e.ctx, "fault", fault)
	if d == nil || d.Production != "3 Std. 30 Min." || d.Clock != "68 Std. 0 Min." {
		t.Fatalf("Störung: %+v", d)
	}
	if got := h.recordDurationFor(e.ctx, "maintenance_task", fault); got != nil {
		t.Errorf("andere Art: %+v", got)
	}
	end := at("2026-01-12T09:00:00+01:00")
	entries := []downtimeEntry{{InfraID: hall, Start: at("2026-01-09T13:00:00+01:00"), End: &end}}
	h.fillProduction(e.ctx, entries)
	if !entries[0].HasProd || entries[0].ProdDuration() != "3 Std. 30 Min." {
		t.Errorf("Stillstand: %v %q", entries[0].HasProd, entries[0].ProdDuration())
	}
}
