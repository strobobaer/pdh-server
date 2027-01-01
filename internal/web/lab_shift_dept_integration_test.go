//go:build integration

package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// „Zu jedem Schichtbeginn“ richtet sich nach den Schichten der Abteilung der Anlage (Anwender 01.01.2027).
func TestLabShiftPerDepartment(t *testing.T) {
	e := newLabFlowEnv(t)
	model := func(name string, active bool, starts ...string) string {
		m := e.id(`INSERT INTO shift_models (name, active) VALUES ($1, $2) RETURNING id::text`, name+e.sfx, active)
		for _, s := range starts {
			e.exec(`INSERT INTO shift_definitions (model_id, name, short_name, start_time, end_time) VALUES ($1::uuid, 'S', 'S', $2::time, '23:59')`, m, s)
		}
		return m
	}
	three, two, off, empty := model("Drei ", true, "03:07"), model("Zwei ", true, "05:09"), model("Aus ", false, "04:04"), model("Leer ", true)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM shift_models WHERE id::text = ANY($1)`, []string{three, two, off, empty})
	})
	now := time.Date(2026, 12, 30, 5, 30, 0, 0, workLocation)
	sub := e.dept("Unter")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, sub, e.dA)
	plants := map[string]string{"A": e.infra("SA", e.dA, ""), "B": e.infra("SB", e.dB, ""), "unter": e.infra("SU", sub, "")}
	plants["ohne"] = e.infra("SO", "", "")
	plants["kind"] = e.infra("SK", "", plants["A"])
	plants["enkel"] = e.infra("SE", "", plants["kind"]) // erbt über zwei Ebenen
	if n := e.count(`SELECT COUNT(*) FROM infrastructure WHERE id::text = ANY($1) AND department_id IS NOT NULL`, []string{plants["kind"], plants["enkel"]}); n != 0 {
		t.Fatal("Unteranlagen haben eine eigene Abteilung – der Test prüft das Erben nicht")
	}
	plans := map[string]string{}
	for k, id := range plants {
		plans[k] = e.plan("Plan "+k+" ", id, "", false, "each", d10("d"))
		e.exec(`UPDATE lab_plans SET trig_interval = 'shift', trig_from = '2026-12-25', trig_since = $2 WHERE id = $1::uuid`, plans[k], now.AddDate(0, 0, -5))
	}
	has := func(k, at string) bool {
		t.Helper()
		id := plants[k]
		m, err := labShiftStarts(e.ctx, e.pool, []string{id})
		e.must(err)
		for _, x := range m[id] {
			if (time.Duration(x) * time.Minute).String() == at {
				return true
			}
		}
		return false
	}
	const s3, s5 = "3h7m0s", "5h9m0s"
	for k := range plants {
		if !has(k, s3) || !has(k, s5) {
			t.Errorf("%s: ohne Angabe zählen nicht alle Schichten", k)
		}
	}
	set := func(dept, m string) {
		e.exec(`UPDATE departments SET shift_model_id = NULLIF($2,'')::uuid WHERE id = $1::uuid`, dept, m)
	}
	set(e.dA, three)
	for k, want := range map[string]bool{"A": false, "unter": false, "kind": false, "enkel": false, "B": true, "ohne": true} {
		if !has(k, s3) || has(k, s5) != want {
			t.Errorf("%s: Schichten der Abteilung A falsch", k)
		}
	}
	set(sub, two)
	if has("unter", s3) || !has("unter", s5) {
		t.Error("eigenes Modell der Unterabteilung gilt nicht")
	}
	for name, m := range map[string]string{"inaktiv": off, "ohne Schichten": empty} {
		set(sub, m)
		if !has("unter", s3) || has("unter", s5) {
			t.Errorf("%s: nicht auf die übergeordnete Abteilung zurückgefallen", name)
		}
	}
	// Auslöser je Plan; die zweite Prüfung unter der Sperre (labFire) rechnet genauso
	set(e.dB, two)
	for k, want := range map[string]string{"A": "03:07", "B": "05:09", "kind": "03:07", "enkel": "03:07"} { // mit allen Schichten wäre es überall 05:09
		list, err := labDueSlots(e.ctx, e.pool, now, plans[k])
		if err != nil || len(list) != 1 || list[0].Slot.In(workLocation).Format("15:04") != want {
			t.Fatalf("%s: %v %v, erwartet %s", k, list, err, want)
		}
		e.must(e.h.labFire(e.ctx, list[0], now))
		if n := e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plans[k]); n != 1 {
			t.Errorf("%s: %d Aufträge", k, n)
		}
	}
	// Pflege an der Abteilung
	boss := e.person("lshift", "system.manage_users", "directory.edit")
	save := func(f url.Values) string {
		f.Set("id", e.dB)
		f.Set("name", "B"+e.sfx)
		return e.serve("/admin/departments", e.h.DepartmentSaveWeb, e.req("POST", "/admin/departments", boss, f)).Header().Get("Location")
	}
	cur := func() string {
		return e.id(`SELECT COALESCE(shift_model_id::text,'') FROM departments WHERE id = $1::uuid`, e.dB)
	}
	save(url.Values{})
	if cur() != two {
		t.Error("altes Formular ohne das Feld ändert die Schichten")
	}
	save(url.Values{"shift_model_id": {three}})
	if cur() != three {
		t.Error("Schichtmodell nicht gespeichert")
	}
	if loc := save(url.Values{"shift_model_id": {"gibt-es-nicht"}}); !strings.Contains(loc, "err=") || cur() != three {
		t.Errorf("unbekanntes Modell angenommen: %s", loc)
	}
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	e.inRepoRoot()
	e.frameNew(boss)
	if p := e.serve("/admin/org-units", e.h.OrgUnitsPage, e.req("GET", "/admin/org-units", boss, nil)).Body.String(); !strings.Contains(p, `<option value="`+three+`" selected>`) {
		t.Error("Auswahl fehlt auf der Seite")
	}
	save(url.Values{"shift_model_id": {""}})
	if cur() != "" {
		t.Error("Schichtmodell nicht entfernt")
	}
}
