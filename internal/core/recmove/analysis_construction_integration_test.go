//go:build integration

package recmove

import (
	"context"
	"strings"
	"testing"
)

// Beim Umwandeln geht eine Analyse, die Fälle an einer Anlage im Bau nennt, nicht in den Verlauf über.
func TestAnalysisTextConstruction(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	one := func(sql string, args ...any) (s string) {
		if err := tx.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}
	uid := one(`SELECT id::text FROM users LIMIT 1`)
	free := one(`INSERT INTO infrastructure (name, type) VALUES ('wege frei', 'plant') RETURNING id::text`)
	bau := one(`INSERT INTO infrastructure (name, type) VALUES ('wege bau', 'plant') RETURNING id::text`)
	fault := func(infra string) string {
		return one(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ('x', 'low', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, infra, uid)
	}
	src, other := fault(free), fault(bau)
	one(`INSERT INTO fault_analyses (fault_id, summary, possible_causes, steps, similar_faults, confidence)
		VALUES ($1::uuid, 'WEGTEXT', '[]', '[]', jsonb_build_array(jsonb_build_object('id', $2::text)), 0.5) RETURNING id::text`, src, other)
	if s, err := analysisText(ctx, tx, src); err != nil || !strings.Contains(s, "WEGTEXT") {
		t.Fatalf("ohne Bau: %q %v", s, err)
	}
	project := one(`INSERT INTO projects (name, created_by) VALUES ('wege', $1::uuid) RETURNING id::text`, uid)
	one(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = now() WHERE id = $1::uuid RETURNING id::text`, bau, project)
	if s, err := analysisText(ctx, tx, src); err != nil || s != "" {
		t.Errorf("mit Anlage im Bau: %q %v", s, err)
	}
}
