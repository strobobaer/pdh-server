//go:build integration

// Generalüberholung: Die eben angelegte Wartung wird nach einer gescheiterten Verbindung nur entfernt, wenn
// inzwischen nichts darauf gebucht und kein Projekt mit ihr verbunden ist.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "OverhaulDropNew" ./internal/web/
package web

import (
	"context"
	"testing"

	"pdh/internal/modules/maintenance"
)

func TestOverhaulDropNewKeepsBookedIntegration(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, maint: maintenance.NewService(maintenance.NewRepository(e.pool))}
	uid := e.id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Gue', 'Drop', '', '') RETURNING id::text`, "odn"+e.sfx)
	infra := e.id(`INSERT INTO infrastructure (name, type) VALUES ('Drop '||$1::text, 'plant') RETURNING id::text`, e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE infrastructure_id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	task := func() string {
		return e.id(`INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
			VALUES ('Drop', 'preventive', $1::uuid, 'medium', 'open', NOW(), $2::uuid) RETURNING id::text`, infra, uid)
	}
	exists := func(id string) bool {
		return e.id(`SELECT count(*)::text FROM maintenance_tasks WHERE id = $1::uuid`, id) == "1"
	}

	booked := task()
	e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'maintenance', $2::uuid, 'x', now() - interval '2 hours', now() - interval '1 hour', 60) RETURNING id::text`, uid, booked)
	h.overhaulDropNew(e.ctx, booked)
	if !exists(booked) {
		t.Error("Wartung mit gebuchter Zeit entfernt")
	}

	linked := task()
	e.id(`INSERT INTO projects (name, created_by, infrastructure_id, overhaul_task_id)
		VALUES ('Drop', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, uid, infra, linked)
	h.overhaulDropNew(e.ctx, linked)
	if !exists(linked) {
		t.Error("verbundene Wartung entfernt")
	}

	free := task()
	h.overhaulDropNew(e.ctx, free)
	if exists(free) {
		t.Error("freie neue Wartung nicht entfernt")
	}
}
