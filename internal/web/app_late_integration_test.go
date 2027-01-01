//go:build integration

package web

import "testing"

// „late“ sagt der App, was überfällig ist: Liste und Einzelansicht gleich, auch bei einer unterbrochenen Wartung.
func TestAppWorkLate(t *testing.T) {
	e := newAppWorkEnv(t)
	e.seed()
	id := e.idOf("maintenance_tasks", "Wartung")
	check := func(what string, want bool) {
		t.Helper()
		_, list := e.workList()
		code, d := e.detail("maintenance", id)
		if code != 200 || list["Wartung"]["late"] != want || d["late"] != want {
			t.Errorf("%s: Liste %v, Einzelansicht %v (%d), erwartet %v", what, list["Wartung"]["late"], d["late"], code, want)
		}
	}
	_, list := e.workList()
	for k, it := range list {
		if it["late"] != false {
			t.Errorf("%s: late = %v", k, it["late"])
		}
	}
	check("Termin morgen", false)
	e.exec(`UPDATE maintenance_tasks SET due_date = now() - interval '3 days' WHERE id = $1::uuid`, id)
	check("Termin vorbei", true)
	e.exec(`UPDATE maintenance_tasks SET status = 'pending' WHERE id = $1::uuid`, id)
	check("wartet", false)
	e.exec(`INSERT INTO maintenance_task_sessions (task_id, user_id, started_at, last_step_at, ended_at, end_kind)
		VALUES ($1::uuid, $2::uuid, now() - interval '1 hour', now() - interval '1 hour', now() - interval '30 minutes', 'paused')`, id, e.uid)
	check("unterbrochen", true)
	e.exec(`UPDATE maintenance_tasks SET wait_until = `+sqlLocalToday()+` + 2 WHERE id = $1::uuid`, id)
	check("unterbrochen mit Wiedervorlage", false)
	e.exec(`UPDATE maintenance_tasks SET wait_until = `+sqlLocalToday()+` - 1 WHERE id = $1::uuid`, id)
	check("Wiedervorlage vorbei", true)
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = now() WHERE id = $1::uuid`, id)
	if _, d := e.detail("maintenance", id); d["late"] == true {
		t.Error("abgeschlossen und überfällig")
	}
}
