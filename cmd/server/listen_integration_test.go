//go:build integration

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// Der gemerkte Port steht in app_settings; am Spiegel (readOnly) wird nicht geschrieben.
func TestDBPortStoreIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := &database.DB{Pool: pool}
	if err := database.RunMigrations(ctx, db.Pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	st := dbPortStore{db: db}
	for _, p := range []int{9001, 9002, 9002} {
		st.save(p)
		if got := st.load(); got != p {
			t.Fatalf("gemerkt: %d statt %d", got, p)
		}
	}
	dbPortStore{db: db, readOnly: true}.save(9003)
	if got := st.load(); got != 9002 {
		t.Fatalf("Spiegel hat geschrieben: %d", got)
	}
}
