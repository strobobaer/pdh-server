package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/it"
	"pdh/internal/modules/projects"
)

// Widgets der Bereiche (0.90.0 Paket 2b): Stillstände, Rüstzeiten, Projekte, Labor,
// Prüfpflichten, IT und Bestellungen.

var areaWidgets = []struct{ typ, perm string }{
	{"list_downtimes", "downtime.view|downtime.edit"},
	{"list_setups", "setup.view"},
	{"list_projects", "projects.view"},
	{"list_lab", "lab.view"},
	{"list_lab_flow", "lab.view"},
	{"list_obligations", "infrastructure.view|infrastructure.edit|infrastructure.obligations"},
	{"list_it", "it.view|it.edit"},
	{"list_purchases", "procurement.view"},
}

func TestAreaWidgetsInCatalog(t *testing.T) {
	for _, w := range areaWidgets {
		d, ok := widgetDef(w.typ)
		if !ok {
			t.Errorf("%s fehlt im Katalog", w.typ)
			continue
		}
		if d.Perm != w.perm || d.Category != catLists || d.Refresh == 0 || d.Empty == "" {
			t.Errorf("%s: Recht %q, Kategorie %q, Aktualisierung %d, Leertext %q", w.typ, d.Perm, d.Category, d.Refresh, d.Empty)
		}
	}
}

// „a|b“: eines der Rechte genügt – wie bei den Menüeinträgen der Fachseiten.
func TestWidgetPermAlternatives(t *testing.T) {
	has := func(p string) bool { return p == "it.edit" }
	for perm, want := range map[string]bool{"": true, "it.edit": true, "it.view|it.edit": true, "it.view": false, "it.view|lab.view": false} {
		if got := widgetPermOK(perm, has); got != want {
			t.Errorf("%q: %v", perm, got)
		}
	}
}

// Jede Listen-Kachel zeigt ihre Zeilen; ohne Einträge steht ein passender Satz da.
func TestAreaWidgetBodies(t *testing.T) {
	items := []listItem{{Icon: "ti-point", Title: "Zeile eins", Sub: "Unterzeile", URL: "/x/1", Badge: "fällig", BadgeClass: "b-red"}}
	types := []string{"list_gauges"} // Bestand: blieb leer, weil die Vorlage die Art nicht kannte
	for _, w := range areaWidgets {
		types = append(types, w.typ)
	}
	for _, typ := range types {
		d, ok := widgetDef(typ)
		if !ok {
			t.Errorf("%s fehlt", typ)
			continue
		}
		out := renderWidgetBody(t, widgetBody{Def: d, Data: items})
		for _, want := range []string{`href="/x/1"`, "Zeile eins", "Unterzeile", "badge b-red"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: %q fehlt in %s", typ, want, out)
			}
		}
		empty := renderWidgetBody(t, widgetBody{Def: d, Data: []listItem(nil)})
		want := d.Empty
		if want == "" {
			want = "Nichts offen"
		}
		if !strings.Contains(empty, want) {
			t.Errorf("%s leer: %q fehlt in %s", typ, want, empty)
		}
	}
}

// areaItems lädt ein Widget so wie DashboardWidgetWeb und liefert Titel und Unterzeilen.
func (e *histEnv) areaItems(typ string, u *users.User) string {
	e.t.Helper()
	d, ok := widgetDef(typ)
	if !ok {
		e.t.Fatalf("%s fehlt", typ)
	}
	uid, ctx := "", e.ctx
	req := httptest.NewRequest(http.MethodGet, "/dashboard/w/x", nil)
	if u != nil {
		uid = u.ID
		ctx = context.WithValue(ctx, "user", u)
		req = req.WithContext(ctx)
	}
	data, err := d.load(e.h, ctx, uid, WidgetInstance{ID: "x", Type: typ}, e.h.canFn(req))
	if err != nil {
		e.t.Fatalf("%s: %v", typ, err)
	}
	items, _ := data.([]listItem)
	var b strings.Builder
	for _, i := range items {
		b.WriteString(i.Title + " | " + i.Sub + " | " + i.URL + "\n")
	}
	return b.String()
}

// Jedes Widget zeigt nur, was die Person auf der Fachseite sieht: Gäste und Personen ohne
// Recht nichts, mit Recht in einer Abteilung nur deren Einträge.
func TestAreaWidgetsRights(t *testing.T) {
	e := newHistEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	e.h.it = it.NewService(it.NewRepository(e.pool))
	own, foreign := e.dept("WOwn"), e.dept("WFremd")
	creator := e.user("Wa", "Creator")
	mine := e.infra("Wanlage eigen ", "", own)
	other := e.infra("Wanlage fremd ", "", foreign)

	// je Art ein Eintrag in der eigenen („SICHT“) und in der fremden Abteilung („FREMD“)
	seed := func(mark, infra, dept string) {
		title := mark + " " + e.sfx
		e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin, created_by)
			VALUES ($1::uuid, $2, now() - interval '1 hour', 'manual', $3::uuid) RETURNING id::text`, infra, title, creator.ID)
		e.row("setup_times", `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, note)
			VALUES ($1::uuid, now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'running', 120, 15, $2::uuid, $3) RETURNING id::text`, infra, creator.ID, title)
		e.row("projects", `INSERT INTO projects (name, status, infrastructure_id, created_by)
			VALUES ($1, 'active', $2::uuid, $3::uuid) RETURNING id::text`, title, infra, creator.ID)
		e.row("lab_orders", `INSERT INTO lab_orders (title, infrastructure_id, dept_ids, status)
			VALUES ($1, $2::uuid, ARRAY[$3::uuid], 'in_test') RETURNING id::text`, title, infra, dept)
		// wartet noch auf das Labor (list_lab_flow)
		e.row("lab_orders", `INSERT INTO lab_orders (title, infrastructure_id, dept_ids, status)
			VALUES ($1, $2::uuid, ARRAY[$3::uuid], 'applied') RETURNING id::text`, title, infra, dept)
		e.row("infra_obligations", `INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due)
			VALUES ($1::uuid, 'inspection', $2, CURRENT_DATE - 1) RETURNING id::text`, infra, title)
		e.row("it_assets", `INSERT INTO it_assets (name, type, status, infrastructure_id, created_by)
			VALUES ($1, 'server', 'maintenance', $2::uuid, $3::uuid) RETURNING id::text`, title, infra, creator.ID)
		order := e.order(dept)
		e.exec(`UPDATE purchase_orders SET title = $2, status = 'ordered' WHERE id = $1::uuid`, order, title)
	}
	seed("SICHT", mine, own)
	seed("FREMD", other, foreign)

	// welche Zeile den Eintrag erkennen lässt (Rüstzeiten zeigen die Anlage, nicht die Notiz)
	marks := func(typ string) (string, string) {
		if typ == "list_setups" {
			return "Wanlage eigen " + e.sfx, "Wanlage fremd " + e.sfx
		}
		return "SICHT " + e.sfx, "FREMD " + e.sfx
	}

	nobody := e.user("Wb", "Nobody")
	for _, w := range areaWidgets {
		visible, hidden := marks(w.typ)
		for who, u := range map[string]*users.User{"Gast": nil, "ohne Recht": nobody} {
			if got := e.areaItems(w.typ, u); strings.Contains(got, visible) || strings.Contains(got, hidden) {
				t.Errorf("%s: %s sieht Einträge:\n%s", w.typ, who, got)
			}
		}
		u := e.user("Wc", strings.ReplaceAll(w.typ, "_", ""))
		e.grant(u, strings.Split(w.perm, "|")[0], own)
		got := e.areaItems(w.typ, u)
		if !strings.Contains(got, visible) {
			t.Errorf("%s: eigene Abteilung fehlt:\n%s", w.typ, got)
		}
		if strings.Contains(got, hidden) {
			t.Errorf("%s: fremde Abteilung sichtbar:\n%s", w.typ, got)
		}
		// nur die Kennung ohne angemeldete Person in der Anfrage: nichts
		d, _ := widgetDef(w.typ)
		data, err := d.load(e.h, e.ctx, u.ID, WidgetInstance{ID: "x", Type: w.typ}, func(string) bool { return true })
		if items, _ := data.([]listItem); err != nil || len(items) != 0 {
			t.Errorf("%s: ohne Anmeldung %d Einträge (%v)", w.typ, len(items), err)
		}
	}
}

// Jede Kachel zeigt nur Laufendes bzw. Offenes: Beendetes und Abgeschlossenes fehlt.
func TestAreaWidgetsOnlyOpen(t *testing.T) {
	e := newHistEnv(t)
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	e.h.it = it.NewService(it.NewRepository(e.pool))
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	dept := e.dept("WDone")
	creator := e.user("Wd", "Creator")
	plant := e.infra("Wanlage fertig ", "", dept)
	title := "FERTIG " + e.sfx
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin, created_by)
		VALUES ($1::uuid, $2, now() - interval '2 hours', now() - interval '1 hour', 'manual', $3::uuid) RETURNING id::text`, plant, title, creator.ID)
	e.row("setup_times", `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid) RETURNING id::text`, plant, creator.ID)
	e.row("projects", `INSERT INTO projects (name, status, infrastructure_id, created_by)
		VALUES ($1, 'completed', $2::uuid, $3::uuid) RETURNING id::text`, title, plant, creator.ID)
	e.row("lab_orders", `INSERT INTO lab_orders (title, infrastructure_id, dept_ids, status)
		VALUES ($1, $2::uuid, ARRAY[$3::uuid], 'done') RETURNING id::text`, title, plant, dept)
	e.row("infra_obligations", `INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due)
		VALUES ($1::uuid, 'inspection', $2, CURRENT_DATE + 300) RETURNING id::text`, plant, title)
	e.row("it_assets", `INSERT INTO it_assets (name, type, status, infrastructure_id, created_by)
		VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`, title, plant, creator.ID)
	order := e.order(dept)
	e.exec(`UPDATE purchase_orders SET title = $2, status = 'closed' WHERE id = $1::uuid`, order, title)

	u := e.user("We", "Reader")
	granted := map[string]bool{} // mehrere Kacheln teilen sich ein Recht
	for _, w := range areaWidgets {
		if p := strings.Split(w.perm, "|")[0]; !granted[p] {
			granted[p] = true
			e.grant(u, p, dept)
		}
	}
	for _, w := range areaWidgets {
		if got := e.areaItems(w.typ, u); strings.Contains(got, e.sfx) {
			t.Errorf("%s zeigt Erledigtes:\n%s", w.typ, got)
		}
	}
}