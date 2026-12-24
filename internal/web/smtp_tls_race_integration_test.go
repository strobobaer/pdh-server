//go:build integration

package web

import (
	"context"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// smtpReadHook ruft after genau einmal nach der Abfrage der gespeicherten Wahl auf (das Ergebnis ist dann schon
// vom Server gelesen, aber noch nicht übernommen) – so liegt eine Speicherung sicher „dazwischen“.
type smtpReadHook struct {
	armed atomic.Bool
	after func()
}

type smtpHookKey struct{}

func (s *smtpReadHook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if d.SQL == `SELECT value FROM app_settings WHERE key = $1` && len(d.Args) == 1 && d.Args[0] == keySMTPInsecure {
		return context.WithValue(ctx, smtpHookKey{}, true)
	}
	return ctx
}

func (s *smtpReadHook) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(smtpHookKey{}) != nil && s.armed.CompareAndSwap(true, false) {
		s.after()
	}
}

func smtpTestPool(t *testing.T, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(context.Background(), pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	clean := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key IN ($1, $2, $3)`, keySMTPInsecure, keySMTPHistory, keySMTPAdopted)
	}
	clean()
	t.Cleanup(clean)
	return pool
}

// Wird gespeichert, während gerade gelesen wird, darf der alte Wert nicht als frisch gelten.
func TestSMTPTLSSaveDuringLoad(t *testing.T) {
	ctx := context.Background()
	hook := &smtpReadHook{}
	h := &Handler{db: smtpTestPool(t, hook)}
	if err := h.smtpSet(ctx, "on", "aus", "test"); err != nil {
		t.Fatal(err)
	}
	hook.after = func() {
		if err := h.smtpSet(ctx, "off", "an", "test"); err != nil {
			t.Error(err)
		}
	}
	hook.armed.Store(true)
	h.smtpInsecureAuth(false) // liest „on“, währenddessen wird „off“ gespeichert
	if hook.armed.Load() {
		t.Fatal("Abfrage wurde nicht erkannt")
	}
	if h.smtpInsecureAuth(false) {
		t.Fatal("nach dem Speichern gilt noch der alte Wert „ungeprüft“")
	}
}

// Der Hinweis „übernommen aus PDH_SMTP_INSECURE“ gilt nur, bis jemand die Prüfung selbst schaltet.
func TestSMTPTLSAdoptedHintEndsWithManualChoice(t *testing.T) {
	ctx := context.Background()
	h := &Handler{db: smtpTestPool(t, nil)}
	if !h.smtpInsecureAuth(true) || !h.smtpCard(ctx).Adopted {
		t.Fatal("Übernahme fehlt")
	}
	for _, v := range []string{"off", "on"} {
		if err := h.smtpSet(ctx, v, "von Hand", "test"); err != nil {
			t.Fatal(err)
		}
	}
	if h.smtpCard(ctx).Adopted {
		t.Fatal("Hinweis „übernommen“ steht trotz eigener Wahl")
	}
}
