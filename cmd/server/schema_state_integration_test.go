//go:build integration

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh"
	"pdh/internal/web"
	"pdh/pkg/database"
	"pdh/pkg/testdb"
)

// Frische Datenbank: nichts zu sichern, die Migrationen laufen. Danach der Stand an einer echten Datenbank:
// passt, Datenbank voraus, Datenbank hinterher, nicht lesbar.
func TestSchemaStateIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	own, drop, err := testdb.CreateDatabase(ctx, dsn, "zz_schemastand")
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	pool, err := pgxpool.New(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := web.BackupBeforeUpdate(ctx, pool, "abc", pdh.Migrations()); err != nil {
		t.Fatalf("frische Datenbank: %v", err)
	}
	if err := database.RunMigrationsFS(ctx, pool, pdh.Migrations()); err != nil {
		t.Fatal(err)
	}
	want := func(name string, s schemaState) {
		t.Helper()
		if got, err := loadSchemaState(ctx, pool); err != nil || got != s {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	want("passt", schemaState{})
	exec(`INSERT INTO schema_migrations (version, name, checksum) VALUES (9999, '9999_neu.up.sql', 'x')`)
	want("voraus", schemaState{Ahead: true})
	exec(`DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations WHERE version < 9999)`)
	want("voraus und Lücke", schemaState{Ahead: true, Behind: true})
	exec(`DELETE FROM schema_migrations WHERE version = 9999`)
	want("hinterher", schemaState{Behind: true})
	pool.Close()
	if s, err := loadSchemaState(ctx, pool); err == nil {
		t.Errorf("nicht lesbar: %+v ohne Fehler", s)
	}
}
