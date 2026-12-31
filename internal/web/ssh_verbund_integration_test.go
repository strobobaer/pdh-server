//go:build integration

// SSH im Verbund gegen eine echte Datenbank: Merker in app_settings über einen Rollentausch hinweg, Cloudflare als Attrappe.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestSSHDB ./internal/web/
package web

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/sshnode"
)

// sshDBDuo: wie sshDuo, aber mit gespeicherten Einstellungen in der Datenbank.
func sshDBDuo(t *testing.T) (*Handler, *sshFakeCF, *sshNote, *haAt) {
	t.Helper()
	e := newATEnv(t)
	clean := func() {
		if _, err := e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE 'ssh.cf.%'`); err != nil {
			t.Error(err)
		}
	}
	clean()
	t.Cleanup(clean)
	h, f, n, _ := sshTestHandler(t)
	h.db, h.rbac = e.pool, e.rb
	at := &haAt{node: "a", term: 5, role: "aktiv"}
	sshDuoOn(h, at)
	h.sshWatchOnce(context.Background())
	if h.sshGet(context.Background(), sshKeySwept) != "a:5" {
		t.Fatal("erste Amtszeit nicht nachgesehen")
	}
	return h, f, n, at
}

func sshDBEnable(t *testing.T, h *Handler) {
	t.Helper()
	if _, err := h.sshEnable(context.Background(), "", "Prüfung", sshEnableIn{Host: "ssh.firma.de", Emails: "admin@firma.de", Duration: "1h", ConfirmCluster: true, Verify: func() error { return nil }}); err != nil {
		t.Fatal(err)
	}
}

func TestSSHDBSwap(t *testing.T) {
	ctx := context.Background()
	h, f, _, at := sshDBDuo(t)
	sshDBEnable(t, h)
	if sv, err := h.sshLoadE(ctx); err != nil || !sv.Open() || sv.Binding() != "a:5" || sv.AppID == "" {
		t.Fatalf("%+v %v", sv, err)
	}
	// Abgabe scheitert an Cloudflare, der Nachfolger schließt mit demselben Datenbankstand.
	f.fail["DELETE app"] = true
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 502 {
		t.Fatal(w.Code, w.Body)
	}
	if sv, _ := h.sshLoadE(ctx); sv.Closing == "" || !sv.AppMade || sv.IngressAdded || sv.DNSAdded {
		t.Fatalf("Zwischenstand nicht gespeichert: %+v", sv)
	}
	delete(f.fail, "DELETE app")
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	sshWantGone(t, f, "nach der Übernahme")
	if sv, err := h.sshLoadE(ctx); err != nil || sv.Active() || sv.Closing != "" || h.sshGet(ctx, sshKeySwept) != "b:6" || h.sshGet(ctx, sshKeyClosedAt) == "" {
		t.Fatalf("%+v %v", sv, err)
	}
}

// Die Datenbank des Nachfolgers kannte den Zugang nicht; ein bloßes SSH-Ziel von Hand wird nur gemeldet.
func TestSSHDBSweepAndRest(t *testing.T) {
	ctx := context.Background()
	h, f, _, at := sshDBDuo(t)
	sshPlant(f, "a.firma.de")
	sshPlant(f, "b.firma.de")
	sshPlant(f, "hand.firma.de")
	f.mu.Lock()
	f.records, f.apps = f.records[:2], f.apps[:2] // von „hand“ bleibt nur das Ziel im Tunnel
	f.mu.Unlock()
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(ctx)
	if a, r, i := f.state(); a+r != 0 || i != 1 {
		t.Fatal(a, r, i)
	}
	if sv, err := h.sshLoadE(ctx); err != nil || sv.Active() || sv.Rest != "hand.firma.de" {
		t.Fatalf("%+v %v", sv, err)
	}
	f.mu.Lock()
	f.ingress = nil
	f.mu.Unlock()
	h.sshWatchOnce(ctx)
	if sv, _ := h.sshLoadE(ctx); sv.Rest != "" {
		t.Fatalf("%+v", sv)
	}
}

// Datenbank weg beim Abgeben: Fehler melden, nicht „nichts offen“; danach schließt der nächste Aufruf.
func TestSSHDBGiveWithoutDatabase(t *testing.T) {
	h, f, _, _ := sshDBDuo(t)
	sshDBEnable(t, h)
	live := h.db
	dead, err := pgxpool.New(context.Background(), live.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	dead.Close()
	h.db = dead
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 503 {
		t.Fatal(w.Code, w.Body)
	}
	h.db = live
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	sshWantGone(t, f, "sobald lesbar")
}
