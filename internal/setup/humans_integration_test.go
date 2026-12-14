//go:build integration

package setup

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Systembenutzer (z. B. der Bildschirmschoner aus Migration 261) zählen nicht als Mensch,
// sonst startet auf einer leeren Datenbank der Einrichtungsassistent nicht.
func TestHumanUsersIgnoresSystemUsers(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	before, err := humanUsers(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, is_system_user)
		VALUES ('sys-zaehl-' || gen_random_uuid(), gen_random_uuid() || '@sys.invalid', '!', 'System', 'Zaehlung', true)
		RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, id) }()
	after, err := humanUsers(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("Systembenutzer als Mensch gezählt: %d -> %d", before, after)
	}
}
