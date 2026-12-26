//go:build integration

package web

// Folgepaket der Ansichtsrechte (docs/superpowers/notes/2026-12-26-ansichtsrechte-stand.md):
// Rüstzeiten/Stillstände, Menü und Übersichten, Titel in Zeiten und Lager, Zahlen je Kategorie.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"pdh/pkg/testdb"
)

// stops: je drei Rüstzeiten bzw. Stillstände – an A, an B und an der Anlage ohne Abteilung.
func (e *viewScopeEnv) stops(kind string) map[string]string {
	e.t.Helper()
	q := `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', 'manual', $2::uuid) RETURNING id::text`
	if kind == setupRef {
		q = `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
			VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons LIMIT 1), 'manual', 'done', 60, 10, $2::uuid) RETURNING id::text`
	}
	out := map[string]string{}
	for name, infra := range map[string]string{"A": e.infraA, "B": e.infraB, "ohne": e.infraNo} {
		out[name] = e.one(q, infra, e.creator)
	}
	return out
}

// Rüstzeiten und Stillstände folgen der Regel der Vorgänge: Ansichtsrecht in der Abteilung (bearbeiten
// zählt), sonst beteiligt – bei Stillständen auch die Anlagenverantwortlichen.
func TestViewScopeSetupAndDowntime(t *testing.T) {
	e := newViewScopeEnv(t)
	for _, c := range []struct{ kind, view, edit, part string }{
		{setupRef, "setup.view", "setup.edit", "assigned_to"},
		{"downtime", "downtime.view", "downtime.edit", "ended_by"},
	} {
		recs := e.stops(c.kind)
		check := func(name, role, want string, prepare ...func(uid string)) {
			t.Helper()
			uid := e.user(c.kind+name, role)
			for _, f := range prepare {
				f(uid)
			}
			if got := e.seen(uid, role, c.kind, recs); got != want {
				t.Errorf("%s %s: sieht %q, erwartet %q", c.kind, name, got, want)
			}
		}
		check("nurA", e.role(c.kind+"a", "", c.view+"@"+e.depA), "A,ohne")
		check("bearbeitenB", e.role(c.kind+"e", "", c.edit+"@"+e.depB), "B,ohne")
		check("ohne", e.role(c.kind+"n", ""), "")
		part := e.role(c.kind+"p", "")
		check("beteiligt", part, "B", func(uid string) {
			e.exec(`UPDATE `+scopeTables[c.kind].table+` SET `+c.part+` = $1::uuid WHERE id = $2::uuid`, uid, recs["B"])
		})
		if c.kind == "downtime" { // Anlagenverantwortliche: Sicht, keine Rechte
			var uidResp string
			check("verantwortlich", part, "B", func(uid string) {
				uidResp = uid
				e.exec(`UPDATE infrastructure SET responsible_to = $1::uuid WHERE id = $2::uuid`, uid, e.infraB)
			})
			if e.h.recordInvolved(e.ctx, uidResp, c.kind, recs["B"]) {
				t.Error("verantwortlich: die Verantwortung für die Anlage darf keine Beteiligung für Rechte sein")
			}
			e.exec(`UPDATE infrastructure SET responsible_to = NULL WHERE id = $1::uuid`, e.infraB)
		}
	}
}

// Wer nur beteiligt ist oder nur bearbeiten darf, bekommt Menüpunkt, Kacheln und Listen wie bei den
// Vorgangslisten; wer keinen Vorgang sieht, nicht.
func TestViewScopeMenuFollowsSight(t *testing.T) {
	e := newViewScopeEnv(t)
	recs := e.records("fault")
	none := e.role("menuleer", "")
	other := e.user("menufremd", none)
	part := e.user("menubeteiligt", none)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = $2::uuid`, part, recs["B"])
	if !e.h.canFn(e.request(part, none, http.MethodGet, "/x"))("faults.view") {
		t.Error("beteiligt: die Kachel der Störungen fehlt")
	}
	if e.h.canFn(e.request(other, none, http.MethodGet, "/x"))("faults.view") {
		t.Error("ohne Recht und Beteiligung: keine Kachel")
	}
	if e.h.canFn(e.request(part, none, http.MethodGet, "/x"))("tickets.view") {
		t.Error("beteiligt an einer Störung: keine Ticket-Kachel")
	}
}

// Titel fremder Vorgänge stehen nicht in Zeitbuchungen, Lagerbewegungen erkennen Beteiligte und das
// Verbot, Zahlen je Kategorie zählen nur Sichtbares.
func TestViewScopeTitlesAndCounts(t *testing.T) {
	e := newViewScopeEnv(t)
	recs := e.records("fault")
	roleA := e.role("titela", "", "faults.view@"+e.depA, "timetracking.view_all", "inventory.view")
	viewer := e.user("titelsieht", roleA)
	worker := e.user("titelbucht", e.role("titelleer", ""))
	for name, v := range map[string][2]string{"A": {recs["A"], "1 hour"}, "B": {recs["B"], "2 hours"}} {
		id, ago := v[0], v[1]
		e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, pending)
			VALUES ($1::uuid, 'fault', $2::uuid, $3, now() - $4::interval, now() - $4::interval + interval '30 minutes', 30, false)`, worker, id, "Geheim"+name+" "+e.sfx, ago)
	}
	r := e.request(viewer, roleA, http.MethodGet, "/time?range=week")
	f := timeFilterFrom(r.URL.Query(), nil)
	if err := e.h.timeScope(r, &f); err != nil {
		t.Fatal(err)
	}
	rows, err := e.h.loadTimeList(r.Context(), f, 2000)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, row := range rows {
		if row.e.UserID == worker {
			texts = append(texts, row.e.DisplayTitle())
		}
	}
	all := strings.Join(texts, "|")
	if len(texts) != 2 || !strings.Contains(all, "GeheimA") || strings.Contains(all, "GeheimB") {
		t.Errorf("Zeiten: %q", all)
	}

	// Lagerbewegung: beteiligt sieht den Titel, das Verbot an der Person geht vor
	part := e.role("lagerp", "")
	uid := e.user("lagerbet", part)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = $2::uuid`, uid, recs["B"])
	part1 := e.one(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, created_by)
		VALUES ('VF'||$1::text, 'VF-Teil', 'Stück', 5, 0, $2::uuid) RETURNING id::text`, e.sfx, e.creator)
	node := e.one(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('VF-Fach '||$1::text, 'fach', $2::uuid) RETURNING id::text`, e.sfx, e.creator)
	t.Cleanup(func() { _ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Parts: []string{part1}}) })
	move := e.one(`INSERT INTO stock_movements (id, part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes, created_by, fault_id)
		VALUES (pdh_uuid_v7(), $1::uuid, 'out', 1, 2, 1, $2::uuid, '', '', $3::uuid, $4::uuid) RETURNING id::text`, part1, node, e.creator, recs["B"])
	seesMove := func(uid, role string) bool {
		t.Helper()
		sight, err := e.h.movesRefSightFor(e.request(uid, role, http.MethodGet, "/x"))
		if err != nil {
			t.Fatal(err)
		}
		refs, err := e.h.movementRefs(e.ctx, sight, []string{move})
		if err != nil {
			t.Fatal(err)
		}
		return refs[move].ok
	}
	none := e.role("lagerleer", "")
	bet := e.user("lagerbet2", none)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = $2::uuid`, bet, recs["B"])
	if !seesMove(bet, none) {
		t.Error("Lager: beteiligt sieht den Vorgang nicht")
	}
	roleB := e.role("lagerb", "", "faults.view", "faults.edit")
	denied := e.user("lagerverbot", roleB)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key = 'faults.view'`, denied)
	if err := e.rb.RefreshCache(e.ctx); err != nil {
		t.Fatal(err)
	}
	if seesMove(denied, roleB) {
		t.Error("Lager: das Verbot an der Person wird übergangen")
	}
	if seesMove(e.user("lagera", roleA), roleA) {
		t.Error("Lager: fremde Abteilung sieht den Vorgang")
	}

	e.exec(`WITH c AS (INSERT INTO categories (name) VALUES ('Zahl '||$3::text) RETURNING id)
		INSERT INTO record_categories (category_id, module, record_id)
		SELECT c.id, 'fault', x::uuid FROM c, unnest(ARRAY[$1::text, $2::text]) x`, recs["A"], recs["B"], e.sfx)
	cat := e.one(`SELECT id::text FROM categories WHERE name = 'Zahl '||$1::text`, e.sfx)
	hidden, _ := e.h.hiddenCategoryCounts(e.request(viewer, roleA, http.MethodGet, "/x"), "fault")
	if got := hidden[cat]; got != 1 {
		t.Errorf("Kategorie: %d verborgen, erwartet 1", got)
	}
}
