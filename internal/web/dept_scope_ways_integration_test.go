//go:build integration

// Abteilungssperre der Rolle (roles.department_id) an allen Wegen mit Datensatz-Kennung: Person mit allen Rechten überall,
// Rolle in Abteilung A, Datensätze in Abteilung B. Die Vollständigkeit der Listen hält dept_scope_ways_test.go.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DeptWays ./internal/web/
package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rbac"
)

type deptWays struct {
	*apiEnv
	uid  string
	recs map[string]string // Art → Datensatz in Abteilung B
}

func newDeptWays(t *testing.T) *deptWays {
	e := &deptWays{apiEnv: newAPIEnv(t), recs: map[string]string{}}
	a, b := e.dept("DW A "), e.dept("DW B ")
	owner := e.user("dwow", "admin", false)
	infra := e.infra("DW Linie B ", b, "")
	for kind, q := range map[string]string{
		"ticket":           `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('Fremdsache', '', $1::uuid, $2::uuid) RETURNING id::text`,
		"fault":            `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ('Fremdsache', '', 'medium', 'detected', $1::uuid, $2::uuid) RETURNING id::text`,
		"task":             `INSERT INTO tasks (title, description, infrastructure_id, created_by) VALUES ('Fremdsache', '', $1::uuid, $2::uuid) RETURNING id::text`,
		"maintenance_task": `INSERT INTO maintenance_tasks (title, type, priority, status, due_date, infrastructure_id, created_by) VALUES ('Fremdsache', 'preventive', 'medium', 'open', now(), $1::uuid, $2::uuid) RETURNING id::text`,
		"maintenance_plan": `INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ('Fremdsache', $1::uuid, $2::uuid) RETURNING id::text`,
		"project":          `INSERT INTO projects (name, infrastructure_id, created_by, responsible_to) VALUES ('Fremdsache', $1::uuid, $2::uuid, $2::uuid) RETURNING id::text`,
		"it_asset":         `INSERT INTO it_assets (name, type, status, infrastructure_id, created_by) VALUES ('Fremdsache', 'server', 'active', $1::uuid, $2::uuid) RETURNING id::text`,
		setupRef: `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
			VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid) RETURNING id::text`,
	} {
		id := e.id(q, infra, owner)
		e.recs[kind] = id
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM `+scopeTables[kind].table+` WHERE id = $1::uuid`, id)
		})
	}
	e.uid = e.user("dwall", e.roleTech, false)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, true FROM permissions`, e.uid)
	e.warm()
	e.roleDept(a)
	return e
}

func TestDeptWaysAPI(t *testing.T) {
	e := newDeptWays(t)
	_, _, mounts := newAPIV1(nil, rbac.NewService(nil))
	tried := 0
	for prefix, rt := range mounts {
		e.must(chi.Walk(rt, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			pattern := strings.TrimSuffix(prefix+route, "/")
			for kind, id := range e.recs {
				path, target := apiWayPath(pattern, kind, id)
				if target != kind {
					continue
				}
				tried++
				w := e.call(method, path, e.uid, e.roleTech, `{}`)
				// Material schreiben prüft das Modul selbst (fremd wie unbekannt); hier ohne Prüfer eingehängt: 503
				own := isWriteMethod(method) && pendingPartsPathRe.MatchString(path) && w.Code == http.StatusServiceUnavailable
				if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound && !own || strings.Contains(w.Body.String(), "Fremdsache") {
					t.Errorf("%s %s (%s): %d %s", method, pattern, kind, w.Code, w.Body.String())
				}
			}
			return nil
		}))
	}
	if tried < 60 {
		t.Errorf("nur %d Wege geprüft", tried)
	}
	for kind, id := range e.recs {
		if e.id(`SELECT count(*)::text FROM `+scopeTables[kind].table+` WHERE id = $1::uuid`, id) != "1" {
			t.Errorf("%s: fremder Datensatz gelöscht", kind)
		}
	}
}

func TestDeptWaysMCP(t *testing.T) {
	e := newDeptWays(t)
	key := e.mcpKey(e.uid)
	refuse := func(name, args string) {
		t.Helper()
		out := e.tool(key, name, args)
		if !strings.Contains(out, `"isError":true`) || strings.Contains(out, "Fremdsache") {
			t.Errorf("%s %s: %s", name, args, out)
		}
	}
	for typ, kind := range map[string]string{"ticket": "ticket", "fault": "fault", "task": "task", "maintenance": "maintenance_task", "project": "project"} {
		refuse("get_record", `{"type":"`+typ+`","id":"`+e.recs[kind]+`"}`)
	}
	for _, m := range fieldModules {
		if id := e.recs[refAlias(m.Key)]; id != "" {
			refuse("fieldsets_list", `{"module":"`+m.Key+`","record_id":"`+id+`"}`)
		}
	}
	refuse("milestones", `{"project_id":"`+e.recs["project"]+`"}`)
	for _, kind := range []string{"ticket", "fault", "task"} {
		for tool, more := range map[string]string{"work_update": `,"stand":"x","priority":"high"`, "work_comment": `,"text":"x"`, "work_action": `,"text":"x"`,
			"work_finish": `,"stand":"x","comment":"x"`, "work_reopen": `,"stand":"x"`, "work_delete_request": `,"stand":"x"`} {
			refuse(tool, `{"request_id":"`+tool+kind+`","type":"`+kind+`","id":"`+e.recs[kind]+`"`+more+`}`)
		}
	}
	plan := e.recs["maintenance_plan"]
	refuse("setup_get", `{"area":"wartungsplaene","id":"`+plan+`"}`)
	refuse("setup_change", `{"request_id":"sc","area":"wartungsplaene","id":"`+plan+`","stand":"x","values":{"name":"Gekapert"}}`)
	refuse("setup_propose", `{"request_id":"sp","area":"wartungsplaene","id":"`+plan+`","stand":"x","values":{"active":false}}`)
	if out := e.tool(key, "setup_get", `{"area":"wartungsplaene"}`); strings.Contains(out, plan) {
		t.Error("setup_get nennt den fremden Plan in der Liste")
	}
}
