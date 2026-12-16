package web

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// purgeTestHandler: Handler mit Runner (nicht gestartet), Sicherungs- und Rechte-Attrappe.
func purgeTestHandler(t *testing.T) (*Handler, string) {
	t.Helper()
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)
	h.syncRunner = extsync.NewRunner(extsync.RunnerConfig{Store: h.syncStore()})
	h.purgeAllowedHook = func(purgeActor, string, bool, extsync.PurgeItem) bool { return true }
	h.purgeBackupHook = func(context.Context, string, bool) (string, string, error) { return "run", "sicherung.zip", nil }
	return h, id
}

// seedImports legt n importierte Tickets mit Verknüpfung an.
func seedImports(t *testing.T, h *Handler, profileID string, n int) []string {
	t.Helper()
	ctx := context.Background()
	var ids []string
	for i := 1; i <= n; i++ {
		var id string
		if err := h.db.QueryRow(ctx, `INSERT INTO tickets (title, status, created_by, origin) VALUES ($1, 'open'::ticket_status, $2::uuid, 'sync') RETURNING id::text`,
			fmt.Sprintf("Import %d %s", i, profileID[:8]), pdhSystemUserID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1::uuid, $2, 'ticket', $3::uuid)`,
			profileID, extsync.EncodeKey([]string{fmt.Sprint(i)}), id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_links WHERE ref_id = $1::uuid`, id)
			_, _ = h.db.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, id)
		}
		_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_purges WHERE profile_id = $1::uuid`, profileID)
	})
	return ids
}

func countImports(t *testing.T, h *Handler, profileID string) int {
	t.Helper()
	items, err := extsync.SelectImports(context.Background(), h.db, extsync.PurgeFilter{ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	return len(items)
}

func waitPurge(t *testing.T, h *Handler, profileID string) purgeJob {
	t.Helper()
	for i := 0; i < 600; i++ {
		if j, ok := h.purgeJobs.get(profileID); ok && j.Finished {
			return j
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("Auftrag wird nicht fertig")
	return purgeJob{}
}

// runPurge: Vorschau, dann Ausführung mit deren Fingerabdruck; liefert den Zustand der Ausführung.
func runPurge(t *testing.T, h *Handler, profileID string, mutate func(*purgeRequest)) purgeJob {
	t.Helper()
	req := purgeRequest{ProfileID: profileID, Dry: true, Actor: purgeActor{UserID: pdhSystemUserID, Role: "admin", Name: "Test"}, Refetch: true}
	if err := h.purgeStart(req); err != nil {
		t.Fatalf("Vorschau: %v", err)
	}
	prev := waitPurge(t, h, profileID)
	if prev.Err != "" {
		t.Fatalf("Vorschau: %s", prev.Err)
	}
	req.Dry, req.Fingerprint, req.Reason = false, prev.Fingerprint, "Test"
	if mutate != nil {
		mutate(&req)
	}
	if err := h.purgeStart(req); err != nil {
		t.Fatalf("Ausführung: %v", err)
	}
	return waitPurge(t, h, profileID)
}

func lastPurge(t *testing.T, h *Handler, profileID string) extsync.Purge {
	t.Helper()
	list, err := h.syncStore().Purges(context.Background(), profileID, 5)
	if err != nil || len(list) == 0 {
		t.Fatalf("kein Protokoll: %v", err)
	}
	return list[0]
}

func TestPurgeJobBackupFails(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 3)
	h.purgeBackupHook = func(context.Context, string, bool) (string, string, error) {
		return "", "", errors.New("Platte voll")
	}
	st := runPurge(t, h, id, nil)
	if st.Err == "" || countImports(t, h, id) != 3 {
		t.Fatalf("trotz gescheiterter Sicherung gelöscht: %+v", st)
	}
	if p := syncGet(t, h, id); p.State == extsync.StateHalted {
		t.Fatal("Profil angehalten, obwohl nichts gelöscht wurde")
	}
	if last := lastPurge(t, h, id); last.State != "fehlgeschlagen" || !strings.Contains(last.Message, "Sicherung") {
		t.Fatalf("Protokoll: %+v", last)
	}
}

func TestPurgeJobMirrorAndMaintenance(t *testing.T) {
	h, id := purgeTestHandler(t)
	ids := seedImports(t, h, id, 5)
	// 1. Spiegel
	runner := h.syncRunner
	h.syncRunner = nil
	if err := h.purgeStart(purgeRequest{ProfileID: id, Dry: true}); err == nil || !strings.Contains(err.Error(), "Spiegel") {
		t.Fatalf("am Spiegel: %v", err)
	}
	h.syncRunner = runner
	// 2. Wartungssperre beim Start
	h.mlock.mu.Lock()
	h.mlock.locked = true
	h.mlock.mu.Unlock()
	if err := h.purgeStart(purgeRequest{ProfileID: id, Dry: true}); err == nil {
		t.Fatal("in der Wartung gestartet")
	}
	h.mlock.mu.Lock()
	h.mlock.locked = false
	h.mlock.mu.Unlock()
	// 3. Wartung beginnt nach dem 2. von 5 Vorgängen
	n := 0
	h.purgeAllowedHook = func(purgeActor, string, bool, extsync.PurgeItem) bool {
		n++
		if n == 2 {
			h.mlock.mu.Lock()
			h.mlock.locked = true
			h.mlock.mu.Unlock()
		}
		return true
	}
	t.Cleanup(func() {
		h.mlock.mu.Lock()
		h.mlock.locked = false
		h.mlock.mu.Unlock()
	})
	req := purgeRequest{ProfileID: id, Dry: true, Actor: purgeActor{UserID: pdhSystemUserID, Role: "admin"}}
	if err := h.purgeStart(req); err != nil {
		t.Fatal(err)
	}
	prev := waitPurge(t, h, id)
	// Die Vorschau ruft die Rechteprüfung ebenfalls; die Sperre beginnt dort schon – für die
	// Ausführung zurücknehmen und erst im zweiten Vorgang wieder setzen.
	h.mlock.mu.Lock()
	h.mlock.locked = false
	h.mlock.mu.Unlock()
	n = 0
	req.Dry, req.Fingerprint, req.Reason = false, prev.Fingerprint, "Test"
	if err := h.purgeStart(req); err != nil {
		t.Fatal(err)
	}
	st := waitPurge(t, h, id)
	if st.Err == "" {
		t.Fatalf("keine Meldung beim Abbruch: %+v", st)
	}
	left := 0
	for _, tid := range ids {
		var c int
		_ = h.db.QueryRow(context.Background(), `SELECT count(*) FROM tickets WHERE id = $1::uuid`, tid).Scan(&c)
		left += c
	}
	if left != 3 {
		t.Fatalf("erwartet 2 gelöscht, 3 übrig – übrig %d", left)
	}
	if last := lastPurge(t, h, id); last.State != "abgebrochen" || !strings.Contains(last.Message, "nach 2 von 5") {
		t.Fatalf("Protokoll: %+v", last)
	}
	if p := syncGet(t, h, id); p.State != extsync.StateHalted {
		t.Fatalf("Profil: %s", p.State)
	}
}

func TestPurgeJobFingerprintChanged(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 2)
	called := false
	h.purgeBackupHook = func(context.Context, string, bool) (string, string, error) {
		called = true
		return "r", "x.zip", nil
	}
	st := runPurge(t, h, id, func(r *purgeRequest) { r.Fingerprint = "alt" })
	if st.Err == "" || !strings.Contains(st.Err, "seit der Vorschau geändert") {
		t.Fatalf("Ausführung trotz anderer Vorschau: %+v", st)
	}
	if called || countImports(t, h, id) != 2 {
		t.Fatal("Sicherung angelegt oder gelöscht")
	}
}

func TestPurgeJobOrderBackupBeforeHalt(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 2)
	h.purgeBackupHook = func(ctx context.Context, _ string, _ bool) (string, string, error) {
		if p, err := h.syncStore().GetProfile(ctx, id); err != nil || p.State == extsync.StateHalted {
			t.Errorf("Profil beim Sichern schon angehalten: %v", err)
		}
		return "r", "vorher.zip", nil
	}
	st := runPurge(t, h, id, nil)
	if st.Err != "" {
		t.Fatal(st.Err)
	}
	p := syncGet(t, h, id)
	if p.State != extsync.StateHalted || p.TestDryAt != nil {
		t.Fatalf("Profil: %s %v", p.State, p.TestDryAt)
	}
	last := lastPurge(t, h, id)
	if last.BackupName != "vorher.zip" || last.State != "fertig" {
		t.Fatalf("Protokoll: %+v", last)
	}
	if last.Deleted["ticket"] != 2 {
		t.Fatalf("Zahlen: %v", last.Deleted)
	}
	var n int
	_ = h.db.QueryRow(context.Background(), `SELECT count(*) FROM sync_runs WHERE profile_id = $1::uuid AND direction = 'loeschen'`, id).Scan(&n)
	if n != 1 {
		t.Fatalf("sync_runs: %d", n)
	}
}

func TestPurgeJobOnlyOneAtATime(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 2)
	gate := make(chan struct{})
	h.purgeAllowedHook = func(purgeActor, string, bool, extsync.PurgeItem) bool { <-gate; return true }
	if err := h.purgeStart(purgeRequest{ProfileID: id, Dry: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.purgeStart(purgeRequest{ProfileID: "11111111-1111-4111-8111-111111111111", Dry: true}); err == nil {
		t.Fatal("zweiter Auftrag angenommen")
	}
	close(gate)
	waitPurge(t, h, id)
}

func TestPurgeNeedsReason(t *testing.T) {
	h, id := purgeTestHandler(t)
	if err := h.purgeStart(purgeRequest{ProfileID: id, Fingerprint: "x"}); err == nil || !strings.Contains(err.Error(), "Grund") {
		t.Fatalf("ohne Grund: %v", err)
	}
}

// TestPurgeRealBackup: ohne Attrappe entsteht eine echte Sicherung der Art „imports“ (braucht pg_dump).
func TestPurgeRealBackup(t *testing.T) {
	if _, err := exec.LookPath("pg_dump"); err != nil {
		t.Skip("pg_dump nicht gefunden")
	}
	h, id := purgeTestHandler(t)
	h.purgeBackupHook = nil
	t.Setenv("PDH_BACKUP_DIR", t.TempDir())
	seedImports(t, h, id, 1)
	st := runPurge(t, h, id, nil)
	if st.Err != "" {
		t.Fatalf("Ausführung: %s", st.Err)
	}
	var n int
	if err := h.db.QueryRow(context.Background(), `SELECT count(*) FROM backup_runs WHERE kind = 'imports' AND status = 'ok' AND file_name = $1`,
		lastPurge(t, h, id).BackupName).Scan(&n); err != nil || n != 1 {
		t.Fatalf("backup_runs: %d %v", n, err)
	}
}
