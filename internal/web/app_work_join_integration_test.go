//go:build integration

package web

import (
	"strings"
	"testing"

	"pdh/internal/core/assignees"
)

func appPeople(m map[string]any) string {
	list, ok := m["assignees"].([]any)
	if !ok {
		return "fehlt"
	}
	var ids []string
	for _, x := range list {
		p := x.(map[string]any)
		if p["name"] == "" {
			return "ohne Name"
		}
		ids = append(ids, p["id"].(string))
	}
	return strings.Join(ids, ",")
}

func appCan(m map[string]any, what string) bool {
	c, _ := m["can"].(map[string]any)
	return c[what] == true
}

// App: alle Zuständigen lesen, sich dazunehmen und wieder herausnehmen – nur mit dem Recht am Vorgang.
func TestAppWorkJoinLeave(t *testing.T) {
	e := newAppActEnv(t)
	who := func(ref, id string) string {
		ids, err := assignees.List(e.ctx, e.pool, ref, id)
		e.must(err)
		return strings.Join(ids, ",")
	}
	set := func(ref, id string, ids ...string) {
		_, err := assignees.Save(e.ctx, e.pool, ref, id, ids, e.other)
		e.must(err)
	}
	e.exec(`INSERT INTO faults (title, severity, status, created_by) VALUES ($1, 'low', 'detected', $2::uuid)`, e.title("Fremd"), e.other)
	fault := e.idOf("faults", "Fremd")
	set(assignees.Fault, fault, e.other)
	path := "/api/app/v1/work/fault/" + fault

	e.grant(e.uid, "faults.edit", "", false)
	e.warm()
	// nur ansehen: weder dazunehmen noch herausnehmen, aber alle Zuständigen lesen
	m := appJSON(t, e.call("GET", path, nil, e.key, e.token, "1.0.0"))
	if appPeople(m) != e.other || appCan(m, "join") || appCan(m, "leave") {
		t.Fatalf("ohne Recht: %v", m)
	}
	rec, m := e.post(path+"/join", nil, "")
	e.wantCode(rec, m, 403, "app_no_permission")
	if who(assignees.Fault, fault) != e.other {
		t.Fatal("trotz Ablehnung eingetragen")
	}

	e.exec(`UPDATE user_permissions SET granted = true WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'faults.edit')`, e.uid)
	e.warm()
	m = appJSON(t, e.call("GET", path, nil, e.key, e.token, "1.0.0"))
	if !appCan(m, "join") || appCan(m, "leave") {
		t.Fatalf("mit Recht: %v", m["can"])
	}
	once := e.once()
	for range 2 { // die Wiederholung mit derselben Once ändert nichts
		if rec, m = e.post(path+"/join", nil, once); rec.Code != 200 || appPeople(m) != e.other+","+e.uid || appCan(m, "join") || !appCan(m, "leave") {
			t.Fatalf("join: %d %s", rec.Code, rec.Body)
		}
	}
	if m["status"] != "detected" {
		t.Errorf("Dazunehmen ändert den Status: %v", m["status"])
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND field_name = 'assignees' AND created_by = $2::uuid`, fault, e.uid); n != 1 {
		t.Errorf("Verlauf: %d Einträge", n)
	}
	if items := e.wantOnly("Fremd"); appPeople(items["Fremd"]) != e.other+","+e.uid {
		t.Errorf("Liste „Meine Vorgänge“: %v", items["Fremd"])
	}
	if rec, m = e.post(path+"/leave", map[string]any{"base": map[string]any{"status": "in_progress"}}, ""); rec.Code != 200 || appPeople(m) != e.other || !appCan(m, "join") {
		t.Fatalf("leave: %d %s", rec.Code, rec.Body)
	}

	// Höchstzahl: verständliche Meldung statt eines Fehlers
	full := []string{e.other}
	for i := range assignees.Max - 1 {
		full = append(full, e.user("voll"+string(rune('a'+i)), "worker", false))
	}
	set(assignees.Fault, fault, full...)
	rec, m = e.post(path+"/join", nil, "")
	e.wantCode(rec, m, 422, "app_invalid_input")
	set(assignees.Fault, fault, e.other)

	// abgeschlossen: 409 wie beim Abschließen, mit und ohne base
	e.exec(`UPDATE faults SET status = 'resolved' WHERE id = $1::uuid`, fault)
	for _, body := range []any{nil, map[string]any{"base": map[string]any{"status": "detected"}}} {
		rec, m = e.post(path+"/join", body, "")
		e.wantCode(rec, m, 409, "app_conflict")
	}

	// nur beteiligt und danach ohne Sicht: die Antwort sagt es, auch bei der Wiederholung
	e.seed()
	task := e.idOf("maintenance_tasks", "Wartung")
	set(assignees.Maintenance, task, e.uid, e.other)
	e.exec(`UPDATE user_permissions SET granted = false WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'maintenance.view')`, e.uid)
	e.warm()
	once = e.once()
	for range 2 {
		if rec, m = e.post("/api/app/v1/work/maintenance/"+task+"/leave", nil, once); rec.Code != 200 || m["left"] != true || m["id"] != task {
			t.Fatalf("leave ohne Sicht danach: %d %s", rec.Code, rec.Body)
		}
	}
	if who(assignees.Maintenance, task) != e.other || e.id(`SELECT staff_manual::text FROM maintenance_tasks WHERE id = $1::uuid`, task) != "true" {
		t.Errorf("Wartung nach dem Herausnehmen: %s", who(assignees.Maintenance, task))
	}
}
