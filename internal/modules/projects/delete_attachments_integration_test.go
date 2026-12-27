//go:build integration

// Ein gelöschtes Projekt nimmt seine Anhänge mit (Zeile und Datei); scheitert das Löschen, bleibt alles.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DeleteAttachments ./internal/modules/projects/
package projects

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/modules/attachments"
)

func TestDeleteAttachmentsWithProjectIntegration(t *testing.T) {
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
		VALUES ('ap'||$1::text, 'ap'||$1::text||'@x', 'x', 'A', 'P', '', '') RETURNING id::text`, sfx)
	pid := id(`INSERT INTO projects (id, name, created_by) VALUES (pdh_uuid_v7(), 'AP '||$1::text, $2::uuid) RETURNING id::text`, sfx, uid)
	infra := id(`INSERT INTO infrastructure (name, type, construction_project_id, construction_since) VALUES ('AP '||$1::text, 'plant', $2::uuid, now()) RETURNING id::text`, sfx, pid)

	dir := filepath.Join(attachments.UploadDir, "zz-"+sfx)
	must(os.MkdirAll(dir, 0o755))
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
		_ = os.Remove(attachments.UploadDir) // nur wenn leer
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM attachments WHERE ref_id = $1::uuid`, pid)
		_, _ = pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
		_, _ = pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, pid)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	rel := "zz-" + sfx + "/plan.txt"
	must(os.WriteFile(filepath.Join(attachments.UploadDir, rel), []byte("x"), 0o644))
	must(attachments.NewRepository(pool).Save(ctx, &attachments.Attachment{RefType: "project", RefID: pid, Filename: "plan.txt",
		Filepath: rel, Mimetype: "text/plain", SizeBytes: 1, CreatedBy: uid}))
	rows := func() string {
		return id(`SELECT count(*)::text FROM attachments WHERE ref_type = 'project' AND ref_id = $1::uuid`, pid)
	}
	repo := NewRepository(pool)

	// Anlage im Bau: nichts gelöscht, auch der Anhang nicht.
	if err := repo.Delete(ctx, pid); !errors.Is(err, ErrHasConstruction) {
		t.Fatalf("Löschen mit Anlage im Bau: %v", err)
	}
	if _, err := os.Stat(filepath.Join(attachments.UploadDir, rel)); err != nil || rows() != "1" {
		t.Fatalf("abgelehntes Löschen hat den Anhang angefasst: %v, Zeilen %s", err, rows())
	}

	_, err = pool.Exec(ctx, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, infra)
	must(err)
	must(repo.Delete(ctx, pid))
	if n := rows(); n != "0" {
		t.Errorf("Zeilen des gelöschten Projekts = %s, soll 0", n)
	}
	if _, err := os.Stat(filepath.Join(attachments.UploadDir, rel)); !os.IsNotExist(err) {
		t.Error("Datei des gelöschten Projekts liegt noch da")
	}
}
