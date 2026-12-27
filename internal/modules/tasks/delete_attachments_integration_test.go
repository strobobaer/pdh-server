//go:build integration

// Endgültiges Löschen einer Aufgabe nimmt ihre Anhänge mit (Zeile und Datei); eine Datei, die noch eine
// andere Zeile nennt, bleibt liegen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DeleteAttachments ./internal/modules/tasks/
package tasks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/modules/attachments"
)

func TestDeleteAttachmentsWithTaskIntegration(t *testing.T) {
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
	id := func(q string, args ...any) string {
		t.Helper()
		var v string
		must(pool.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	uid := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ('an'||$1::text, 'an'||$1::text||'@x', 'x', 'A', 'N', '', '') RETURNING id::text`, sfx)
	newTask := func() string {
		return id(`INSERT INTO tasks (title, description, priority, status, created_by)
			VALUES ('Anhang '||$1::text, 'x', 'medium', 'open', $2::uuid) RETURNING id::text`, sfx, uid)
	}
	gone, other := newTask(), newTask()

	// Die Dateien liegen wie im Betrieb unter uploads (relativ zum Arbeitsverzeichnis).
	dir := filepath.Join(attachments.UploadDir, "zz-"+sfx)
	must(os.MkdirAll(dir, 0o755))
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
		_ = os.Remove(attachments.UploadDir) // nur wenn leer
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM attachments WHERE ref_id IN ($1::uuid, $2::uuid)`, gone, other)
		_, _ = pool.Exec(bg, `DELETE FROM tasks WHERE id IN ($1::uuid, $2::uuid)`, gone, other)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	file := func(name string) string {
		must(os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644))
		return "zz-" + sfx + "/" + name
	}
	repoA := attachments.NewRepository(pool)
	attach := func(task, rel string) {
		must(repoA.Save(ctx, &attachments.Attachment{RefType: "task", RefID: task, Filename: filepath.Base(rel),
			Filepath: rel, Mimetype: "text/plain", SizeBytes: 1, CreatedBy: uid}))
	}
	own, shared := file("eigen.txt"), file("geteilt.txt")
	attach(gone, own)
	attach(gone, shared)
	attach(other, shared)

	rows := func(task string) string {
		return id(`SELECT count(*)::text FROM attachments WHERE ref_type = 'task' AND ref_id = $1::uuid`, task)
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(attachments.UploadDir, rel))
		return err == nil
	}

	must(NewRepository(pool).Delete(ctx, gone))
	if n := rows(gone); n != "0" {
		t.Errorf("Zeilen der gelöschten Aufgabe = %s, soll 0", n)
	}
	if exists(own) {
		t.Error("Datei der gelöschten Aufgabe liegt noch da")
	}
	if !exists(shared) {
		t.Error("geteilte Datei wurde gelöscht, obwohl eine andere Aufgabe sie nennt")
	}
	if n := rows(other); n != "1" {
		t.Errorf("Zeilen der anderen Aufgabe = %s, soll 1", n)
	}
}
