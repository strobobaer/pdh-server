//go:build integration

package web

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// K1: holdConstruction belegt eine Verbindung für die Sitzungssperre; Prüfung und Schreiben holen sich
// weitere. Mit einem kleinen Pool und mehreren gleichzeitigen Änderungen darf das nicht verklemmen
// (alle Verbindungen warten auf die Sperre, der Inhaber findet keine freie).
func TestConstructionFinal3HoldNoDeadlock(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	h := &Handler{db: pool}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := h.holdConstruction(ctx)
			if err != nil {
				errs <- err
				return
			}
			defer release()
			var n int
			// Prüfung und Schreiben unter der Sperre brauchen eine weitere Verbindung
			if err := pool.QueryRow(ctx, `SELECT 1`).Scan(&n); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Leitungsänderung hängt oder scheitert mit kleinem Pool: %v", err)
	}
}
