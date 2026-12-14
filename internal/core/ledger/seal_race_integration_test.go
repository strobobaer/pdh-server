//go:build integration

package ledger

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Eine Buchung, die beim Siegeln noch nicht festgeschrieben ist, darf das Siegel nicht ungültig
// machen: Schreiber halten die Siegelsperre geteilt, der Siegellauf wartet auf sie.
func TestSealWaitsForOpenBooking(t *testing.T) {
	pool := sealDB(t)
	ctx := context.Background()
	one := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	user := one(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ('s', 's@x', 'x', 'S', 'S') RETURNING id::text`)
	node := one(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal', 'regal', $1::uuid) RETURNING id::text`, user)
	part := one(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ('P1', 'Teil', $1::uuid) RETURNING id::text`, user)
	const ins = `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, created_at)
		VALUES ($1::uuid, 'in', 1, 0, 1, $2::uuid, $3::uuid, pdh_local_day_start(pdh_local_day(now()) + $4::int) + INTERVAL '12 hours')`

	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx) //nolint:errcheck
	if _, err := writer.Exec(ctx, ins, part, user, node, 0); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := sealBefore(ctx, pool, one(`SELECT (pdh_local_day(now()) + 1)::text`))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Siegellauf hat nicht auf die offene Buchung gewartet (%v)", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r, err := Verify(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() {
		t.Fatalf("Siegel passt nicht: %+v", r)
	}

	// Rückdatieren in einen versiegelten Tag oder in den Zeitraum des Ur-Siegels: abgelehnt
	for _, offset := range []int{0, -1, -400} {
		if _, err := pool.Exec(ctx, ins, part, user, node, offset); err == nil || !strings.Contains(err.Error(), "versiegelt") {
			t.Errorf("Buchung mit Tagesversatz %d: %v", offset, err)
		}
	}
}
