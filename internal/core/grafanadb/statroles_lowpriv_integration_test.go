//go:build integration

package grafanadb

import (
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Übliche systemd-Installation: Der Datenbankbenutzer des PDH darf keine Rollen anlegen, die Leserollen
// hat der Datenbank-Administrator angelegt (scripts/install-grafana.sh). Das PDH vergibt dann nur die
// Leserechte auf seine Schemata und scheitert nicht an den Rolleneinstellungen.
func TestStatReadersWithoutCreateRole(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	const owner, dbName = "pdh_test_lowpriv", "pdh_test_lowpriv"
	exec := func(p *pgxpool.Pool, q string) {
		t.Helper()
		if _, err := p.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	drop := func() {
		_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+dbName+` WITH (FORCE)`)
		_, _ = admin.Exec(ctx, `DROP ROLE IF EXISTS `+owner)
	}
	drop()
	t.Cleanup(drop)
	exec(admin, `CREATE ROLE `+owner+` LOGIN PASSWORD 'test' NOCREATEROLE`)
	exec(admin, `CREATE DATABASE `+dbName+` OWNER `+owner)
	for _, role := range []string{StatRole, PersonRole, LoadRole} {
		exec(admin, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '`+role+`') THEN CREATE ROLE `+role+` LOGIN; END IF; END $$`)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.User, u.Path = url.UserPassword(owner, "test"), "/"+dbName
	low, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(low.Close)
	exec(low, `CREATE SCHEMA stat; CREATE VIEW stat.probe AS SELECT 1 AS n`)
	exec(low, `CREATE SCHEMA stat_person; CREATE VIEW stat_person.probe AS SELECT 1 AS n`)
	exec(low, `CREATE SCHEMA stat_load; CREATE VIEW stat_load.probe AS SELECT 1 AS n`)

	if err := EnsureStatReaders(ctx, low, "geheim-123"); err != nil {
		t.Fatalf("ohne CREATEROLE: %v", err)
	}
	for _, r := range [][2]string{{StatRole, "stat.probe"}, {PersonRole, "stat_person.probe"}, {LoadRole, "stat_load.probe"}} {
		var ok bool
		if err := low.QueryRow(ctx, `SELECT has_table_privilege($1, $2, 'SELECT')`, r[0], r[1]).Scan(&ok); err != nil || !ok {
			t.Errorf("%s darf %s nicht lesen (%v)", r[0], r[1], err)
		}
	}
}
