package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh"
)

// Lässt sich nicht feststellen, ob Migrationen anstehen, darf der Start nicht so weitergehen, als wäre gesichert:
// Danach liefen die Migrationen ohne Sicherung.
func TestBackupBeforeUpdateUnreadableStateStops(t *testing.T) {
	old := updateBackupRetry
	updateBackupRetry = time.Millisecond
	t.Cleanup(func() { updateBackupRetry = old })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, "postgres://niemand@127.0.0.1:1/nichts?sslmode=disable&connect_timeout=2")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	err = BackupBeforeUpdate(ctx, pool, "abc", pdh.Migrations())
	if err == nil || !strings.Contains(err.Error(), "Datenbankstand nicht lesbar") {
		t.Fatalf("Abbruch mit klarer Meldung erwartet, bekommen: %v", err)
	}
}
