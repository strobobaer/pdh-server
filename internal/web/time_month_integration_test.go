//go:build integration

// Monatsauswertung der Zeitbuchungen: Sicht wie die Liste, nur zählende Buchungen, Kostenstelle
// (Buchung → Tätigkeit → Anlage samt übergeordneter), Monat des Beginns in Ortszeit, Summen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestTimeMonth ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

func TestTimeMonthExport(t *testing.T) {
	e := newATEnv(t)
	role := "tmtest" + e.sfx
	owner := e.user("tmow", role, false)
	other := e.user("tmot", role, false) // ohne Recht: nur eigene
	boss := e.user("tmbo", role, false)  // Zeiten aller
	e.grant(boss, "timetracking.view_all", "", true)
	e.exec(`UPDATE users SET first_name = 'Anna', last_name = $2, personnel_no = $3 WHERE id = $1::uuid`, owner, e.sfx, "0042"+e.sfx)
	e.exec(`UPDATE users SET first_name = 'Bert', last_name = $2 WHERE id = $1::uuid`, other, e.sfx)
	e.warm()

	cc := func(number, name string) string {
		id := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, $2, $3::uuid) RETURNING id::text`, number+e.sfx, name, owner)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE id = $1::uuid`, id) })
		return id
	}
	ccDirect, ccAct, ccInfra := cc("001", "Direkt"), cc("002", "Tätigkeit"), cc("003", "Anlage")
	plant := e.infra("TM Anlage ", "", "")
	child := e.infra("TM Unter ", "", plant)
	e.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, plant, ccInfra)
	act := e.id(`INSERT INTO cost_activities (number, name, description, cost_center_id, created_by, sort)
		VALUES ($1, 'TM', '', $2::uuid, $3::uuid, 0) RETURNING id::text`, "A"+e.sfx, ccAct, owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{owner, other})
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_activities WHERE id = $1::uuid`, act)
	})

	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, workLocation)
		e.must(err)
		return v
	}
	entry := func(user, start string, min int, infra, activity, costCenter string, pending bool) {
		t.Helper()
		e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min,
				infrastructure_id, target_kind, activity_id, cost_center_id, pending)
			VALUES ($1::uuid, 'production', gen_random_uuid(), 'TM', $2, $2::timestamptz + make_interval(mins => $3), $3,
				NULLIF($4,'')::uuid, CASE WHEN $4 = '' THEN 'other' ELSE 'plant' END, NULLIF($5,'')::uuid, NULLIF($6,'')::uuid, $7)`,
			user, at(start), min, infra, activity, costCenter, pending)
	}
	entry(owner, "2025-03-31 23:30", 60, plant, act, ccDirect, false) // Beginn im März: ganz März; eigene geht vor
	entry(owner, "2025-04-02 08:00", 20, plant, act, "", false)       // Tätigkeit vor Anlage
	entry(owner, "2025-04-03 08:00", 20, plant, "", "", false)        // Anlage
	entry(owner, "2025-04-04 08:00", 20, plant, "", "", false)
	entry(owner, "2025-04-07 08:00", 20, child, "", "", false) // Kostenstelle der übergeordneten Anlage
	entry(owner, "2025-04-08 08:00", 90, plant, "", "", true)  // unbestätigt
	entry(other, "2025-04-02 08:00", 30, plant, "", "", false)

	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
		users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	export := func(uid, query string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/time?export=monat&von=2025-03-01&bis=2025-04-30&"+query, nil)
		h.TimeTracking(rec, withUser(req, &users.User{ID: uid, Role: users.Role(role)}))
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var lines []string
		for _, row := range csvRows(t, rec.Body.String()) {
			lines = append(lines, strings.Join(row, ";"))
		}
		return strings.ReplaceAll(strings.Join(lines, "\n"), e.sfx, "#")
	}
	check := func(name, got string, want ...string) {
		t.Helper()
		if got != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s\nwill:\n%s", name, got, strings.Join(want, "\n"))
		}
	}
	anna := []string{
		"2025-03;Anna #;0042#;001#;Direkt;1,00;0,00;1,00;1,00",
		"2025-03;Anna #;0042#;;Summe;1,00;0,00;1,00;1,00",
		"2025-04;Anna #;0042#;002#;Tätigkeit;0,33;0,33;0,00;0,33",
		"2025-04;Anna #;0042#;003#;Anlage;1,00;1,00;0,00;1,00",
		"2025-04;Anna #;0042#;;Summe;1,33;1,33;0,00;1,33",
	}
	check("eigene", export(owner, ""), append(append([]string(nil), anna...), ";Gesamtsumme;;;;2,33;1,33;1,00;2,33")...)
	check("ohne Recht", export(other, ""),
		"2025-04;Bert #;;003#;Anlage;0,50;0,50;0,00;0,50", "2025-04;Bert #;;;Summe;0,50;0,50;0,00;0,50", ";Gesamtsumme;;;;0,50;0,50;0,00;0,50")
	check("ohne Recht, fremde Person gewählt", export(other, "person="+owner), ";Gesamtsumme;;;;0,00;0,00;0,00;0,00")
	// nach Personen gefiltert, damit fremde Buchungen aus anderen Tests nicht mitzählen
	check("alle: Anna", export(boss, "person="+owner+"&tab=unbestaetigt"), append(append([]string(nil), anna...), ";Gesamtsumme;;;;2,33;1,33;1,00;2,33")...)
	check("Filter Kostenstelle", export(boss, "person="+owner+"&kostenstelle="+ccInfra),
		"2025-04;Anna #;0042#;003#;Anlage;1,00;1,00;0,00;1,00", "2025-04;Anna #;0042#;;Summe;1,00;1,00;0,00;1,00", ";Gesamtsumme;;;;1,00;1,00;0,00;1,00")
}
