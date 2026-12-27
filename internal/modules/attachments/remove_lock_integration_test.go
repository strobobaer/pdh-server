//go:build integration

// Zwischen „nennt noch jemand die Datei?“ und dem Löschen darf keine neue Zeile dazukommen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run RemoveUnusedFile ./internal/modules/attachments/
package attachments

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRemoveUnusedFileWaitsForCopyIntegration(t *testing.T) {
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
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	rel := "zz-" + sfx + "/kopie.txt"
	full := filepath.Join(UploadDir, rel)
	must(os.MkdirAll(filepath.Dir(full), 0o755))
	must(os.WriteFile(full, []byte("x"), 0o644))
	var uid string
	must(pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ('rl'||$1::text, 'rl'||$1::text||'@x', 'x', 'R', 'L', '', '') RETURNING id::text`, sfx).Scan(&uid))
	t.Cleanup(func() {
		_ = os.RemoveAll(filepath.Dir(full))
		_ = os.Remove(UploadDir) // nur wenn leer
		_, _ = pool.Exec(context.Background(), `DELETE FROM attachments WHERE filepath = $1`, rel)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, uid)
	})

	// Eine Kopie ist eingetragen, aber noch nicht festgeschrieben.
	tx, err := pool.Begin(ctx)
	must(err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by)
		VALUES ('help', pdh_uuid_v7(), 'kopie.txt', $1, $2::uuid)`, rel, uid)
	must(err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		RemoveUnusedFile(ctx, pool, rel)
	}()
	select {
	case <-done:
		t.Error("Löschen hat nicht auf die Kopie gewartet")
	case <-time.After(700 * time.Millisecond):
	}
	must(tx.Commit(ctx))
	<-done
	if _, err := os.Stat(full); err != nil {
		t.Errorf("Datei gelöscht, obwohl die Kopie sie nennt: %v", err)
	}
}
