//go:build integration

package web

import (
	"net/netip"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAuthNetsIntegration(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, jwtSecret: "test-geheim"}
	cleanup := func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM net_segments WHERE name LIKE 'ZZ-%'`)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, keyAuthCardsTailnetOnly)
		h.forgetAuthNets()
	}
	cleanup()
	t.Cleanup(cleanup)

	// ohne Einstellung: leer, nicht gestört
	if cfg := h.authNets(e.ctx); cfg.Broken || cfg.AnyInside() || cfg.AnyCards() {
		t.Fatalf("leer erwartet: %+v", cfg)
	}

	e.must(execErr(e, `INSERT INTO net_segments (name, subnet, counts_inside) VALUES ('ZZ-Büro', '10.99.20.0/24', true)`))
	e.must(execErr(e, `INSERT INTO net_segments (name, subnet, extra_subnets, cards_allowed) VALUES ('ZZ-Halle', '10.99.30.0/24', '{"fd99:30::/64"}', true)`))
	h.forgetAuthNets()
	cfg := h.authNets(e.ctx)
	if cfg.Broken {
		t.Fatal("gestört")
	}
	has := func(list []namedPrefix, p, name string) bool {
		for _, np := range list {
			if np.P == netip.MustParsePrefix(p) && np.Name == name {
				return true
			}
		}
		return false
	}
	if !has(cfg.Inside, "10.99.20.0/24", "ZZ-Büro") {
		t.Errorf("Inside: %+v", cfg.Inside)
	}
	if !has(cfg.Cards, "10.99.30.0/24", "ZZ-Halle") || !has(cfg.Cards, "fd99:30::/64", "ZZ-Halle") {
		t.Errorf("Cards: %+v", cfg.Cards)
	}
	if cfg.TailnetOnly {
		t.Error("TailnetOnly ohne Einstellung")
	}

	// Zwischenspeicher: eine Änderung wirkt erst nach forgetAuthNets
	e.must(h.setAppSetting(e.ctx, keyAuthCardsTailnetOnly, "1"))
	if h.authNets(e.ctx).TailnetOnly {
		t.Error("Zwischenspeicher nicht beachtet")
	}
	h.forgetAuthNets()
	if !h.authNets(e.ctx).TailnetOnly {
		t.Error("TailnetOnly nicht gelesen")
	}
	if o := classifyOrigin(netip.MustParseAddr("10.99.30.5"), viaDirect, h.authNets(e.ctx)); !o.CardNet || o.Inside {
		t.Errorf("Halle: %+v", o)
	}

	// ein unlesbarer Bereich macht die anderen Netze nicht unwirksam und weitet nichts aus
	e.must(execErr(e, `INSERT INTO net_segments (name, subnet, counts_inside) VALUES ('ZZ-Kaputt', 'kaputt', true)`))
	e.must(execErr(e, `INSERT INTO net_segments (name, subnet, counts_inside) VALUES ('ZZ-Weit', '10.0.0.0/4', true)`))
	h.forgetAuthNets()
	cfg = h.authNets(e.ctx)
	if cfg.Broken || !has(cfg.Inside, "10.99.20.0/24", "ZZ-Büro") {
		t.Errorf("Büro fehlt: %+v", cfg)
	}
	for _, np := range cfg.Inside {
		if np.Name == "ZZ-Kaputt" || np.Name == "ZZ-Weit" {
			t.Errorf("unzulässiger Bereich übernommen: %+v", np)
		}
	}
	if o := classifyOrigin(netip.MustParseAddr("10.5.5.5"), viaDirect, cfg); o.Inside {
		t.Errorf("geweitet: %+v", o)
	}
	if o := classifyOrigin(netip.MustParseAddr("10.99.20.5"), viaDirect, cfg); !o.Inside || o.Net != "ZZ-Büro" {
		t.Errorf("Büro: %+v", o)
	}
}

// Ein angehaktes Netz ohne Bereich weitet „innerhalb“ nicht auf alle privaten Adressen aus.
func TestAuthNetsFlagWithoutRangeIntegration(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, jwtSecret: "test-geheim"}
	cleanup := func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM net_segments WHERE name LIKE 'ZZ-%'`)
		h.forgetAuthNets()
	}
	cleanup()
	t.Cleanup(cleanup)
	e.must(execErr(e, `INSERT INTO net_segments (name, subnet, counts_inside) VALUES ('ZZ-Leer', '', true)`))
	h.forgetAuthNets()
	cfg := h.authNets(e.ctx)
	if !cfg.InsideBad || !cfg.AnyInside() {
		t.Fatalf("InsideBad erwartet: %+v", cfg)
	}
	if o := classifyOrigin(netip.MustParseAddr("10.10.20.5"), viaDirect, cfg); o.Inside {
		t.Errorf("geweitet: %+v", o)
	}
}

// Ein Datenbankfehler ergibt Broken: nichts ist innen.
func TestAuthNetsBrokenIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	e := newATEnv(t)
	pool, err := pgxpool.New(e.ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool.Close() // geschlossen: jede Abfrage scheitert
	h := &Handler{db: pool, jwtSecret: "test-geheim"}
	cfg := h.authNets(e.ctx)
	if !cfg.Broken {
		t.Fatalf("Broken erwartet: %+v", cfg)
	}
	if o := classifyOrigin(netip.MustParseAddr("10.10.20.5"), viaDirect, cfg); o.Inside || o.CardNet || o.Zone() != "aussen" {
		t.Errorf("gestört ist nie innen: %+v", o)
	}
}

func execErr(e *atEnv, q string) error {
	_, err := e.pool.Exec(e.ctx, q)
	return err
}
