package web

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/extsync"
)

// Ein Absturz im Auftrag lässt den Protokolleintrag nicht auf „laufend“ stehen.
func TestPurgeJobPanicClosesEntry(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 2)
	h.purgeBackupHook = func(context.Context, string, bool) (string, string, error) { panic("Testabsturz") }
	st := runPurge(t, h, id, nil)
	if st.Err == "" || !strings.Contains(st.Err, "interner Fehler") {
		t.Fatalf("Absturz nicht gemeldet: %+v", st)
	}
	last := lastPurge(t, h, id)
	if last.State == "laufend" || last.FinishedAt == nil {
		t.Fatalf("Eintrag hängt: %+v", last)
	}
	// und der nächste Auftrag ist nicht gesperrt
	h.purgeBackupHook = func(context.Context, string, bool) (string, string, error) { return "r", "s.zip", nil }
	st = runPurge(t, h, id, nil)
	if st.Err != "" || countImports(t, h, id) != 0 {
		t.Fatalf("Folgeauftrag gesperrt: %+v", st)
	}
}

// Ein Eintrag „laufend“ aus einem früheren Prozess sperrt keinen neuen Auftrag.
func TestPurgeJobIgnoresOrphanRunning(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 1)
	if _, err := h.db.Exec(context.Background(), `INSERT INTO sync_purges (profile_id, profile_name, user_name, reason, state)
		VALUES ($1::uuid, 'x', 'x', 'x', 'laufend')`, id); err != nil {
		t.Fatal(err)
	}
	st := runPurge(t, h, id, nil)
	if st.Err != "" || countImports(t, h, id) != 0 {
		t.Fatalf("Rest sperrt: %+v", st)
	}
}

func TestPurgeReasonTooLong(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 1)
	err := h.purgeStart(purgeRequest{ProfileID: id, Reason: strings.Repeat("ä", 301), Fingerprint: "x"})
	if err == nil || !strings.Contains(err.Error(), "zu lang") {
		t.Fatalf("zu langer Grund: %v", err)
	}
	if err := h.purgeStart(purgeRequest{ProfileID: id, Reason: strings.Repeat("ä", 300), Fingerprint: "x"}); err != nil {
		t.Fatalf("300 Zeichen: %v", err)
	}
	waitPurge(t, h, id)
}

// Dateien gelöschter Anhänge: nur innerhalb von uploads und nur, wenn keine andere Zeile sie nennt.
func TestPurgeRemoveFileLimits(t *testing.T) {
	h, _ := purgeTestHandler(t)
	ctx := context.Background()
	dir := filepath.Join(attachments.UploadDir, "ztest-purge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	alone, shared := write("a.txt"), write("b.txt")
	outside := filepath.Join(t.TempDir(), "draussen.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := func(p string) string { r, _ := filepath.Rel(attachments.UploadDir, p); return filepath.ToSlash(r) }
	var ticket string
	if err := h.db.QueryRow(ctx, `INSERT INTO tickets (title, status, created_by) VALUES ('Datei', 'open'::ticket_status, $1::uuid) RETURNING id::text`, pdhSystemUserID).Scan(&ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ('ticket', $1::uuid, 'b.txt', $2, $3::uuid)`,
		ticket, rel(shared), pdhSystemUserID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = h.db.Exec(ctx, `DELETE FROM attachments WHERE ref_id = $1::uuid`, ticket)
		_, _ = h.db.Exec(ctx, `DELETE FROM tickets WHERE id = $1::uuid`, ticket)
	})
	purgeRemoveFile(ctx, h.db, rel(alone))
	purgeRemoveFile(ctx, h.db, rel(shared))
	rr, _ := filepath.Rel(attachments.UploadDir, outside)
	purgeRemoveFile(ctx, h.db, rr)
	purgeRemoveFile(ctx, h.db, "../../etc/passwd")
	if _, err := os.Stat(alone); !os.IsNotExist(err) {
		t.Error("freie Datei nicht entfernt")
	}
	if _, err := os.Stat(shared); err != nil {
		t.Error("geteilte Datei entfernt")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("Datei außerhalb des Upload-Ordners entfernt")
	}
}

var _ = extsync.PurgeKept
