//go:build integration

// Prüfbefunde zur Übersicht aller Anlagen und zur Statistik Trockenkammern (0.82.440).
package web

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

func (e *poEnv) reader(name string) *users.User {
	u := e.user("Pr", name)
	e.grant(u, "infrastructure.view", e.own)
	e.grant(u, "infrastructure.statistics", e.own)
	e.grant(u, "tickets.view", "")
	e.grant(u, "faults.view", "")
	return u
}

func (e *poEnv) stats(u *users.User) (chamberData, chamberReport) {
	e.t.Helper()
	now := time.Now()
	p := chamberPeriodOf(nil, now)
	d, err := e.h.chamberLoad(e.req(u, "/"), p)
	if err != nil {
		e.t.Fatal(err)
	}
	return d, chamberEvaluate(d, p, now, "de")
}

func TestChamberStatsDiscardedAppended(t *testing.T) {
	e := newPOEnv(t)
	kiln := e.node("PR-Kammer ", "drying_chamber", "", e.own)
	set := func(table, id, res, status string) {
		e.exec(`UPDATE `+table+` SET resolution = $2, status = $3 WHERE id = $1::uuid`, id, res, status)
	}
	const dropped = "alt\n\n01.12.2026 10:00 Po Melder: Verworfen: doppelt"
	set("tickets", e.ticket(kiln, "open", "medium", "weg"), dropped, "resolved")
	set("tickets", e.ticket(kiln, "open", "medium", "gelöst"), dropped+"\n\n02.12.2026 10:00 Po Melder: Lager getauscht", "resolved")
	set("tickets", e.ticket(kiln, "open", "medium", "wieder offen"), dropped, "open")
	set("tickets", e.ticket(kiln, "open", "medium", "nur erwähnt"), "Hinweis: Verworfen: war ein Irrtum", "resolved")
	f := e.row("faults", `INSERT INTO faults (title, description, infrastructure_id, created_by) VALUES ('PR-weg', '', $1::uuid, $2::uuid) RETURNING id::text`, kiln, e.by.ID)
	set("faults", f, dropped, "resolved")
	_, rep := e.stats(e.reader("Verworfen"))
	if rep.Tickets != 3 || rep.Faults != 0 || rep.Discarded != 2 {
		t.Errorf("Tickets %d, Störungen %d, verworfen %d", rep.Tickets, rep.Faults, rep.Discarded)
	}
}

// Die Meldung liegt vor dem Zeitraum, ihr Ticket darin: Seite und Export zeigen denselben Vorgang.
func TestChamberStatsExportMatchesCounts(t *testing.T) {
	e := newPOEnv(t)
	kiln := e.node("PR-Kammer ", "drying_chamber", "", e.own)
	old := e.nok(kiln, 1, 100, 10, "repaired", "")
	e.exec(`UPDATE infra_nok_tickets SET created_at = NOW() - interval '500 days' WHERE ticket_id = $1::uuid`, old)
	e.ticket(kiln, "open", "medium", "PR-zweites")
	data, rep := e.stats(e.reader("Export"))
	if rep.Failures != 0 || rep.Tickets != 2 {
		t.Fatalf("Ausfälle %d, Tickets %d", rep.Failures, rep.Tickets)
	}
	if data.First == nil || time.Since(*data.First) < 499*24*time.Hour {
		t.Errorf("erster Ausfall: %v", data.First)
	}
	_, rows := chamberExportRows(data, "de")
	if len(rows) != 2 {
		t.Fatalf("Export: %v", rows)
	}
}

func TestChamberStatsNoTicketRight(t *testing.T) {
	e := newPOEnv(t)
	kiln := e.node("PR-Kammer ", "drying_chamber", "", e.own)
	e.nok(kiln, 1, 100, 10, "repaired", "")
	u := e.user("Pr", "OhneTicket")
	e.grant(u, "infrastructure.view", e.own)
	e.grant(u, "infrastructure.statistics", e.own)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u.ID)
	wd, _ := os.Getwd()
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	w := httptest.NewRecorder()
	e.h.ChamberStatsWeb(w, e.req(u, "/trockenkammern"))
	body := w.Body.String()
	if strings.Contains(body, "nicht erfasst") || strings.Contains(body, "bisher ist keine erfasst") || !strings.Contains(body, "keine Berechtigung") {
		t.Errorf("ohne Ticketrecht: %d", w.Code)
	}
}

// Nur freigegebene Vorgänge zählen: die Meldung an der Anlage, deren Ticket inzwischen woanders liegt
// und das die Person nicht sehen darf, färbt nicht. Dazu Stillstand und Bau-Mitglied.
func TestPlantOverviewReview(t *testing.T) {
	e := newPOEnv(t)
	press := e.node("PR-Presse ", "plant", "", e.own)
	other := e.node("PR-Andere ", "plant", "", e.foreign)
	stopped := e.node("PR-Steht ", "plant", "", e.own)
	ran := e.node("PR-Lief ", "plant", "", e.own)
	bau := e.node("PR-Bau ", "plant", "", e.foreign)
	moved := e.ticket(press, "open", "medium", "Meldung")
	e.exec(`INSERT INTO infra_nok_tickets (ticket_id, infrastructure_id, kind) VALUES ($1::uuid, $2::uuid, '')`, moved, press)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, moved, other)
	e.exec(`INSERT INTO downtimes (infrastructure_id, started_at) VALUES ($1::uuid, NOW() - interval '900 days')`, stopped)
	e.exec(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at) VALUES ($1::uuid, NOW() - interval '2 hours', NOW())`, ran)

	u := e.user("Pr", "Sicht")
	e.grant(u, "infrastructure.view", e.own)
	e.grant(u, "tickets.view", e.own)
	e.grant(u, "downtime.view", "")
	o := e.overview(u)
	got := poStates(o)
	if got[press] != "green" {
		t.Errorf("Meldung ohne Ticketrecht färbt: %q", got[press])
	}
	ids, _ := o.idsIn("stillstand")
	if !ids[stopped] || ids[ran] {
		t.Errorf("Stillstand: %v %v", ids[stopped], ids[ran])
	}

	member := e.user("Pr", "Mitglied")
	proj := e.row("projects", `INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "PRBau "+e.sfx, member.ID)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, bau)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
	})
	e.grant(member, "infrastructure.view", e.own)
	e.grant(member, "infrastructure.invest", "")
	if !e.h.hasPermRec(e.req(member, "/"), "infrastructure.view", "infrastructure", bau) {
		t.Fatal("Voraussetzung: Mitglied darf die Anlage im Bau sehen")
	}
	if _, ok := poStates(e.overview(member))[bau]; !ok {
		t.Error("Anlage im Bau fehlt für das Mitglied")
	}

	// klassischer Rahmen: Zahlen ohne Verweis in die (dort ungefilterte) Liste
	e.grant(member, "bereich.anlagen", "")
	for frame, links := range map[string]bool{"classic": false, "new": true} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, member.ID, frame)
		d, err := loadStatPlantState(e.h, context.WithValue(e.ctx, "user", member), member.ID, WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if x := d.(*plantStateData); x.Links != links {
			t.Errorf("Rahmen %s: Verweise %v", frame, x.Links)
		}
	}
}

// Migration 494: Schnitt der Abteilungen, Verbote, keine zufällige Zeile, wiederholbar.
func TestChamberStatsMigrationScopes(t *testing.T) {
	e := newHistEnv(t)
	sql, err := os.ReadFile("../../migrations/494_chamber_statistics_right.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	a, b := e.dept("MigA"), e.dept("MigB")
	child := e.dept("MigA1")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, child, a)
	names := map[string]string{a: "A", b: "B", child: "A1", "": "*"}
	dept := map[string]string{"A": a, "B": b, "A1": child, "*": ""}
	role := func(key string, perms ...string) string {
		id := e.row("roles", `INSERT INTO roles (key, label) VALUES ($1, $1) RETURNING id::text`, key+e.sfx)
		for _, p := range perms {
			name, d, _ := strings.Cut(p, "@")
			e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
				SELECT $1::uuid, id, NULLIF($3,'')::uuid FROM permissions WHERE key = $2`, id, name, dept[d])
		}
		return id
	}
	roles := map[string]string{
		"disjoint": role("m-dis", "infrastructure.view@A", "statistics.view@B"),
		"statChild": role("m-sc", "infrastructure.view@A", "statistics.view@A1"),
		"viewChild": role("m-vc", "infrastructure.view@A1", "statistics.view@A"),
		"global":    role("m-gl", "infrastructure.view@*", "statistics.view@B"),
		"two":       role("m-two", "infrastructure.view@A1", "infrastructure.edit@A", "statistics.view@*"),
	}
	role("m-all", "infrastructure.view@*", "statistics.view@*")
	role("m-va", "infrastructure.view@A", "statistics.view@*")
	role("m-none")
	user := func(name, roleKey string, overrides ...string) *users.User {
		u := e.user("Mig", name)
		e.exec(`UPDATE users SET role = $2 WHERE id = $1::uuid`, u.ID, roleKey+e.sfx)
		for _, o := range overrides {
			k, d, _ := strings.Cut(o, "@")
			granted := !strings.HasPrefix(k, "!")
			e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
				SELECT $1::uuid, id, $3, NULLIF($4,'')::uuid FROM permissions WHERE key = $2`, u.ID, strings.TrimPrefix(k, "!"), granted, dept[d])
		}
		return u
	}
	banStat := user("VerbotStat", "m-all", "!statistics.view")
	banView := user("VerbotView", "m-all", "!infrastructure.view")
	narrow := user("Eng", "m-all", "statistics.view@A")
	apart := user("Getrennt", "m-va", "statistics.view@B")
	own := user("Einzeln", "m-none", "infrastructure.view@A", "statistics.view@A1")
	plain := user("Ohne", "m-all")

	for range 2 {
		e.exec(string(sql))
	}
	rows := func(table, col, id string) string {
		t.Helper()
		extra := "true"
		if table == "user_permissions" {
			extra = "x.granted"
		}
		var out string
		if err := e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(`+extra+`::text || ':' || COALESCE(x.department_id::text, ''), ',' ORDER BY x.department_id), '')
			FROM `+table+` x JOIN permissions p ON p.id = x.permission_id WHERE p.key = 'infrastructure.statistics' AND x.`+col+` = $1::uuid`, id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		if out == "" {
			return "-"
		}
		granted, d, _ := strings.Cut(out, ":")
		if granted == "false" {
			return "Verbot"
		}
		return names[d]
	}
	for key, want := range map[string]string{"disjoint": "-", "statChild": "A1", "viewChild": "A1", "global": "B", "two": "A"} {
		if got := rows("role_permissions", "role_id", roles[key]); got != want {
			t.Errorf("Rolle %s: %q statt %q", key, got, want)
		}
	}
	for _, c := range []struct {
		u    *users.User
		want string
	}{{banStat, "Verbot"}, {banView, "Verbot"}, {narrow, "A"}, {apart, "Verbot"}, {own, "A1"}, {plain, "-"}} {
		if got := rows("user_permissions", "user_id", c.u.ID); got != c.want {
			t.Errorf("Person %s: %q statt %q", c.u.LastName, got, c.want)
		}
	}
}
