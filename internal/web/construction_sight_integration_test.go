//go:build integration

package web

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// Der Lader liest Anlagen im Bau, Projekte und Personen aus den Sichten der Migration 258.
func TestLoadConstructionSnapshotIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // erst nach dem Aufräumen (t.Cleanup läuft rückwärts)
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	newUser := func(name string) string {
		return str(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', 'T', $1, 'admin', '', '') RETURNING id::text`, name+sfx)
	}
	creator, member := newUser("cs1"), newUser("cs2")
	project := str(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Snap "+sfx, creator)
	halle := str(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "SnapHalle "+sfx)
	linie := str(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "SnapLinie "+sfx, halle)
	presse := str(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "SnapPresse "+sfx, linie)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = ANY($1::uuid[])`, []string{halle, linie, presse})
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{presse, linie, halle})
		_, _ = pool.Exec(c, `DELETE FROM projects WHERE id = $1::uuid`, project)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{creator, member})
	})
	if _, err := pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: pool}
	snap, err := h.loadConstructionSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.Infra[halle]; ok {
		t.Error("Anlage über dem Kennzeichen darf nicht im Bau sein")
	}
	for _, id := range []string{linie, presse} {
		if in := snap.Infra[id]; in.ProjectID != project || in.RootID != linie {
			t.Errorf("%s: %+v", id, in)
		}
	}
	if !snap.People[project][creator] || !snap.People[project][member] || len(snap.People[project]) != 2 {
		t.Errorf("Personen = %v", snap.People[project])
	}
	if snap.Lead[project] != creator || snap.Name[project] != "Snap "+sfx {
		t.Errorf("Lead/Name = %q / %q", snap.Lead[project], snap.Name[project])
	}
}
