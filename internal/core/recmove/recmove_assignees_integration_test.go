//go:build integration

package recmove

import (
	"context"
	"strings"
	"testing"

	"pdh/internal/core/assignees"
)

// Mehrere Zuständige beim Umwandeln: Ticket und Störung behalten die Liste samt Reihenfolge,
// ebenso die Rüstzeit; der Stillstand hat keine Zuständigen und bekommt alle Namen in den Vermerk.
func TestConvertKeepsAllAssignees(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	var ids []string
	for _, first := range []string{"Anna", "Bert"} {
		var id string
		s := suffix()
		must(t, pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role)
			VALUES ($1::text, $1::text || '@example.org', 'x', $2, $3, 'viewer') RETURNING id::text`, "rm-"+first+s, first, "Umzug"+s).Scan(&id))
		ids = append(ids, id)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `UPDATE users SET active = false WHERE id = $1::uuid`, id)
		})
	}
	ticket := func() string {
		tid := newTicket(t, pool, infra, "Zu zweit "+suffix(), "open")
		tx, err := pool.Begin(ctx)
		must(t, err)
		defer tx.Rollback(ctx)
		_, err = assignees.Set(ctx, tx, assignees.Ticket, tid, ids, systemUser)
		must(t, err)
		must(t, tx.Commit(ctx))
		return tid
	}

	res := convert(t, pool, Request{FromKind: "ticket", FromID: ticket(), ToKind: "fault", ActorID: systemUser, Need: map[string]string{"infrastructure_id": infra}})
	if res.NewID == "" {
		t.Fatalf("Störung: %+v", res)
	}
	got, err := assignees.List(ctx, pool, assignees.Fault, res.NewID)
	must(t, err)
	if strings.Join(got, ",") != strings.Join(ids, ",") {
		t.Errorf("Zuständige der Störung: %v, erwartet %v", got, ids)
	}

	res = convert(t, pool, Request{FromKind: "ticket", FromID: ticket(), ToKind: "setup", ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-03T06:00:00Z", "closed_at": "2026-11-03T06:45:00Z", "setup_reason_id": setupReason(t, pool)}})
	if res.NewID == "" {
		t.Fatalf("Rüstzeit: %+v", res)
	}
	got, err = assignees.List(ctx, pool, assignees.Setup, res.NewID)
	must(t, err)
	if strings.Join(got, ",") != strings.Join(ids, ",") {
		t.Errorf("Zuständige der Rüstzeit: %v, erwartet %v", got, ids)
	}

	// Rüstzeit → Ticket: Liste zieht wieder mit
	back := convert(t, pool, Request{FromKind: "setup", FromID: res.NewID, ToKind: "ticket", ActorID: systemUser})
	if back.NewID == "" {
		t.Fatalf("Ticket: %+v", back)
	}
	got, err = assignees.List(ctx, pool, assignees.Ticket, back.NewID)
	must(t, err)
	if strings.Join(got, ",") != strings.Join(ids, ",") {
		t.Errorf("Zuständige des Tickets: %v, erwartet %v", got, ids)
	}

	// Stillstand kennt keine Zuständigen: alle Namen im Vermerk
	down := convert(t, pool, Request{FromKind: "ticket", FromID: ticket(), ToKind: "downtime", ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-04T06:00:00Z", "closed_at": "2026-11-04T06:45:00Z"}})
	if down.NewID == "" {
		t.Fatalf("Stillstand: %+v", down)
	}
	if n := count(t, pool, `SELECT count(*) FROM record_history WHERE ref_type = 'downtime' AND ref_id = $1::uuid AND message LIKE '%Zuständig: Anna %, Bert %'`, down.NewID); n != 1 {
		t.Errorf("Vermerk mit beiden Namen fehlt (%d)", n)
	}
}
