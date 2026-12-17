//go:build integration

// Kennzahlen der Bereichsübersichten (0.90.0): Labor, Prüfpflichten und Bestellungen zählen nur,
// was die Person auf der Fachseite sieht – keine fremden Abteilungen, keine Anlagen im Bau ohne
// Mitgliedschaft.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAreaStatsSight ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

func TestAreaStatsSight(t *testing.T) {
	e := newHistEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	own, foreign := e.dept("KOwn"), e.dept("KFremd")
	creator := e.user("Ka", "Creator")
	mine := e.infra("Kanlage eigen ", "", own)
	other := e.infra("Kanlage fremd ", "", foreign)
	bau := e.infra("Kanlage Bau ", "", own)
	proj := e.row("projects", `INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "KBau "+e.sfx, creator.ID)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, bau)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
	})

	value := func(typ string, u *users.User) int {
		t.Helper()
		d, ok := widgetDef(typ)
		if !ok {
			t.Fatalf("%s fehlt", typ)
		}
		ctx := context.WithValue(e.ctx, "user", u)
		req := httptest.NewRequest(http.MethodGet, "/dashboard/w/x", nil).WithContext(ctx)
		data, err := d.load(e.h, ctx, u.ID, WidgetInstance{ID: "x", Type: typ}, e.h.canFn(req))
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		s, _ := data.(statData)
		n, err := strconv.Atoi(s.Value)
		if err != nil {
			t.Fatalf("%s: Wert %q", typ, s.Value)
		}
		return n
	}
	lab := func(infra, dept string) {
		e.row("lab_orders", `INSERT INTO lab_orders (title, infrastructure_id, dept_ids, status)
			VALUES ($1, $2::uuid, ARRAY[$3::uuid], 'in_test') RETURNING id::text`, "KLab "+e.sfx, infra, dept)
	}
	obligation := func(infra string) {
		e.row("infra_obligations", `INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due)
			VALUES ($1::uuid, 'inspection', $2, CURRENT_DATE - 1) RETURNING id::text`, infra, "KPflicht "+e.sfx)
	}
	purchase := func(dept string) {
		e.exec(`UPDATE purchase_orders SET title = $2, status = 'ordered' WHERE id = $1::uuid`, e.order(dept), "KBest "+e.sfx)
	}

	cases := []struct {
		typ, perm string
		add       func(infra, dept string)
	}{
		{"stat_lab", "lab.view", lab},
		{"stat_obligations", "infrastructure.view", func(infra, _ string) { obligation(infra) }},
		{"stat_purchases", "procurement.view", func(_, dept string) { purchase(dept) }},
	}
	for _, c := range cases {
		u := e.user("Kb", c.typ)
		e.grant(u, c.perm, own)
		start := value(c.typ, u)
		c.add(other, foreign)
		if got := value(c.typ, u); got != start {
			t.Errorf("%s: fremde Abteilung mitgezählt (%d → %d)", c.typ, start, got)
		}
		if c.typ != "stat_purchases" { // Bestellungen hängen an der Abteilung, nicht an einer Anlage
			c.add(bau, own)
			if got := value(c.typ, u); got != start {
				t.Errorf("%s: Anlage im Bau mitgezählt (%d → %d)", c.typ, start, got)
			}
		}
		c.add(mine, own)
		if got := value(c.typ, u); got != start+1 {
			t.Errorf("%s: eigener Eintrag fehlt (%d → %d)", c.typ, start, got)
		}
	}
}
