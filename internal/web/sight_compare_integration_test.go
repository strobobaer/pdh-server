//go:build integration

package web

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/pkg/database"
)

// sightCmpEnv: Labor-Datenbank mit Aufräumen in umgekehrter Reihenfolge.
type sightCmpEnv struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	sfx   string
	clean []func(context.Context)
}

func newSightCmpEnv(t *testing.T) *sightCmpEnv {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // zuletzt (t.Cleanup läuft rückwärts)
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	e := &sightCmpEnv{t: t, ctx: ctx, pool: pool, sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	t.Cleanup(func() {
		c := context.Background()
		for i := len(e.clean) - 1; i >= 0; i-- {
			e.clean[i](c)
		}
	})
	return e
}

func (e *sightCmpEnv) str(q string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&s); err != nil {
		e.t.Fatalf("%v\n%s", err, q)
	}
	return s
}

func (e *sightCmpEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatalf("%v\n%s", err, q)
	}
}

func (e *sightCmpEnv) del(q string, args ...any) {
	e.clean = append(e.clean, func(c context.Context) {
		if _, err := e.pool.Exec(c, q, args...); err != nil {
			e.t.Errorf("Aufräumen: %v\n%s", err, q)
		}
	})
}

// sightCmpRecord legt einen Vorgang der Art ref an der Anlage infra an (assignee "" = niemand zugewiesen).
func (e *sightCmpEnv) record(ref, infra, creator, assignee string) string {
	e.t.Helper()
	title := "SC " + ref + " " + e.sfx
	var id string
	switch ref {
	case "fault":
		id = e.str(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to)
			VALUES ($1, '', 'low', 'detected', NULLIF($2,'')::uuid, $3::uuid, NULLIF($4,'')::uuid) RETURNING id::text`, title, infra, creator, assignee)
		e.del(`DELETE FROM faults WHERE id = $1::uuid`, id)
	case "ticket":
		id = e.str(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, assigned_to)
			VALUES ($1, '', 'medium', 'open', $2::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`, title, creator, infra, assignee)
		e.del(`DELETE FROM tickets WHERE id = $1::uuid`, id)
	case "task":
		id = e.str(`INSERT INTO tasks (title, status, infrastructure_id, created_by) VALUES ($1, 'open', NULLIF($2,'')::uuid, $3::uuid) RETURNING id::text`, title, infra, creator)
		if assignee != "" {
			e.exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, id, assignee)
		}
		e.del(`DELETE FROM tasks WHERE id = $1::uuid`, id)
	case "maintenance_task":
		id = e.str(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
			VALUES ($1, NULLIF($2,'')::uuid, 'low', 'open', now() + interval '1 day', NULLIF($3,'')::uuid, $4::uuid) RETURNING id::text`, title, infra, assignee, creator)
		e.del(`DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id)
	default:
		e.t.Fatalf("Art %s", ref)
	}
	return id
}

// M1: Bei Rechten überall lädt allowedIDsFor nur die Ausschlüsse. Die indexfähige Form
// „infrastructure_id = ANY(gesperrt)“ liefert dieselben Kennungen wie die frühere
// „NOT COALESCE((sightCond), false)“ – für jede Vorgangsart mit Bau-Sperre, über alle Zeilen
// der Labor-Datenbank, mit einer Auswahl echter Anlagen als „gesperrt“.
func TestAllowedIDsDenyFormsAgree(t *testing.T) {
	e := newSightCmpEnv(t)
	creator := e.str(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'T', 'SC', 'admin', '', '') RETURNING id::text`, "sc-deny"+e.sfx)
	e.del(`DELETE FROM users WHERE id = $1::uuid`, creator)
	locked := e.str(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "SC gesperrt "+e.sfx)
	open := e.str(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "SC offen "+e.sfx)
	e.del(`DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{locked, open})
	for _, ref := range []string{"fault", "ticket", "task", "maintenance_task"} {
		for _, at := range []string{locked, open, ""} {
			if at == "" && ref == "maintenance_task" {
				continue // Wartungsaufträge haben immer eine Anlage
			}
			e.record(ref, at, creator, "")
		}
	}
	for _, at := range []string{locked, open} { // Stillstände (immer mit Anlage)
		id := e.str(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, created_by)
			VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', $2::uuid) RETURNING id::text`, at, creator)
		e.del(`DELETE FROM downtimes WHERE id = $1::uuid`, id)
	}

	h := &Handler{db: e.pool}
	var refs []string
	for ref := range scopeTables {
		if _, exempt := constructionExempt[ref]; !exempt {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	for _, ref := range refs {
		st := scopeTables[ref]
		// jede zweite vorhandene Anlage gilt als gesperrt, dazu eine unbekannte Kennung
		all := queryIDs(t, e.pool, `SELECT DISTINCT infrastructure_id::text FROM `+st.table+` WHERE infrastructure_id IS NOT NULL ORDER BY 1`)
		blocked := []string{locked, "00000000-0000-7000-8000-000000000001"}
		for i, id := range all {
			if i%2 == 0 && id != open {
				blocked = append(blocked, id)
			}
		}
		s := &deptScope{UserID: creator, All: true, Blocked: blocked}
		cond, cargs := sightCond(s, ref, "r", 0)
		old := queryIDs(t, e.pool, `SELECT r.id::text FROM `+st.table+` r WHERE NOT COALESCE((`+cond+`), false)`, cargs...)
		q, args, list := allowedIDsQuery(st, s, ref)
		if list || !strings.Contains(q, "r.infrastructure_id = ANY($1::uuid[])") {
			t.Fatalf("%s: Ausschluss-Abfrage %q (list=%v)", ref, q, list)
		}
		neu := queryIDs(t, e.pool, q, args...)
		sort.Strings(old)
		sort.Strings(neu)
		if strings.Join(old, ",") != strings.Join(neu, ",") {
			t.Errorf("%s: alte Form %d Kennungen, neue %d", ref, len(old), len(neu))
		}
		got := h.allowedIDsFor(e.ctx, s, ref)
		if got == nil || got.allow != nil || strings.Join(idList(got.deny), ",") != strings.Join(old, ",") {
			t.Errorf("%s: allowedIDsFor weicht ab", ref)
		}
		var rows int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM `+st.table).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		t.Logf("%-17s Zeilen %5d, Anlagen %4d, gesperrt %4d, Ausschlüsse alt=neu=%d", ref, rows, len(all), len(blocked), len(old))
	}

	// Pläne: die alte Form kann den Index nicht nutzen, die neue schon (Seq-Scan abgeschaltet,
	// damit die kleine Labor-Tabelle den Unterschied zeigt)
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	s := &deptScope{All: true, Blocked: []string{locked}}
	plan := func(q string, args ...any) string {
		rows, err := tx.Query(e.ctx, `EXPLAIN `+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				t.Fatal(err)
			}
			out = append(out, l)
		}
		return strings.Join(out, "\n")
	}
	cond, cargs := sightCond(s, "fault", "r", 0)
	oldPlan := plan(`SELECT r.id::text FROM faults r WHERE NOT COALESCE((`+cond+`), false)`, cargs...)
	q, args, _ := allowedIDsQuery(scopeTables["fault"], s, "fault")
	newPlan := plan(q, args...)
	t.Logf("EXPLAIN alt:\n%s", oldPlan)
	t.Logf("EXPLAIN neu:\n%s", newPlan)
	if !strings.Contains(newPlan, "idx_faults_infra") {
		t.Errorf("neue Form nutzt den Index nicht:\n%s", newPlan)
	}
	if strings.Contains(oldPlan, "idx_faults_infra") {
		t.Logf("Hinweis: auch die alte Form nutzt den Index")
	}
}

// M3: Der Reiter „Vorgänge“ (infraRecordsCTE setzt die Regel je Anlage vorab nach) zeigt genau
// die Vorgänge, die allowedIDsFor für dieselbe Person als sichtbar meldet – an der
// Abteilungsgrenze, für Mitglieder, Beteiligte, an gesperrten Anlagen und bei einem Ladefehler.
func TestInfraRecordsMatchAllowedIDs(t *testing.T) {
	e := newSightCmpEnv(t)
	fremd := e.str(`INSERT INTO departments (name) VALUES ('SC Fremd '||$1::text) RETURNING id::text`, e.sfx)
	eigen := e.str(`INSERT INTO departments (name) VALUES ('SC Eigen '||$1::text) RETURNING id::text`, e.sfx)
	e.del(`DELETE FROM departments WHERE id = ANY($1::uuid[])`, []string{fremd, eigen})
	roleAll, roleEigen := "scall"+e.sfx, "sceigen"+e.sfx
	e.exec(`INSERT INTO roles (key, label) VALUES ($1, 'SC überall')`, roleAll)
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'SC eigen', $2::uuid)`, roleEigen, eigen)
	e.del(`DELETE FROM roles WHERE key = ANY($1::text[])`, []string{roleAll, roleEigen})
	e.exec(`INSERT INTO role_permissions (role_id, permission_id)
		SELECT r.id, p.id FROM roles r, permissions p
		 WHERE r.key = ANY($1::text[]) AND p.key = ANY($2::text[])`, []string{roleAll, roleEigen},
		[]string{"tickets.view", "faults.view", "tasks.view", "maintenance.view"})
	user := func(name, role string) string {
		id := e.str(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', 'T', $1, $2, '', '') RETURNING id::text`, name+e.sfx, role)
		e.del(`DELETE FROM users WHERE id = $1::uuid`, id)
		return id
	}
	creator := user("sc-creator", roleAll)
	outsider := user("sc-out", roleAll)      // Rechte überall, kein Mitglied
	plain := user("sc-plain", roleEigen)     // Abteilungsgrenze, nicht beteiligt
	assignee := user("sc-assign", roleEigen) // beteiligt, kein Mitglied
	member := user("sc-member", roleEigen)   // Mitglied beider Projekte

	infra := func(name, dept, parent string) string {
		id := e.str(`INSERT INTO infrastructure (name, type, department_id, parent_id) VALUES ($1, 'plant', NULLIF($2,'')::uuid, NULLIF($3,'')::uuid) RETURNING id::text`,
			name+" "+e.sfx, dept, parent)
		return id
	}
	// Aufräumen läuft rückwärts: Vorgänge, Bau-Markierung, Mitglieder, Projekte, Unteranlagen, Werk
	root := infra("SC Werk", "", "")
	e.del(`DELETE FROM infrastructure WHERE id = $1::uuid`, root)
	a := infra("SC A fremd", fremd, root)
	b := infra("SC B eigen", eigen, root)
	c := infra("SC C fremd im Bau", fremd, root)
	d := infra("SC D eigen im Bau", eigen, root)
	e.del(`DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{a, b, c, d})
	var projects []string
	for _, at := range []string{c, d} {
		projects = append(projects, e.str(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "SC P "+at[:8]+" "+e.sfx, creator))
	}
	e.del(`DELETE FROM projects WHERE id = ANY($1::uuid[])`, projects)
	e.del(`DELETE FROM project_members WHERE project_id = ANY($1::uuid[])`, projects)
	e.del(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = ANY($1::uuid[])`, []string{c, d})
	for i, at := range []string{c, d} {
		e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, projects[i], member)
		e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, projects[i], at)
	}

	type rec struct{ ref, id string }
	var recs []rec
	for _, at := range []string{root, a, b, c, d} {
		for _, ref := range []string{"fault", "ticket", "task", "maintenance_task"} {
			recs = append(recs, rec{ref, e.record(ref, at, creator, "")}, rec{ref, e.record(ref, at, creator, assignee)})
		}
	}

	rb := rbac.NewService(rbac.NewRepository(e.pool))
	if err := rb.Warm(e.ctx); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: e.pool, rbac: rb, jwtSecret: "test-secret"}
	hb := &Handler{db: e.pool, rbac: rb, jwtSecret: "test-secret", construction: &constructionCache{load: func(context.Context) (*constructionSnapshot, error) {
		return nil, errors.New("kaputt")
	}}}
	req := func(uid, role string) *http.Request {
		u := &users.User{ID: uid, Role: users.Role(role)}
		return httptest.NewRequest(http.MethodGet, "/infrastructure/"+root+"/records", nil).WithContext(context.WithValue(e.ctx, "user", u))
	}
	for _, c := range []struct {
		name      string
		h         *Handler
		uid, role string
		want      int // sichtbare Vorgänge von 40
	}{
		{"Rechte überall, gesperrte Anlagen", h, outsider, roleAll, 24},
		{"Abteilungsgrenze", h, plain, roleEigen, 16},
		{"Beteiligter (fremde Abteilung sichtbar, im Bau nicht)", h, assignee, roleEigen, 20},
		{"Mitglied (auch fremde Abteilung im Bau)", h, member, roleEigen, 32},
		{"Ladefehler", hb, outsider, roleAll, 0},
	} {
		r := req(c.uid, c.role)
		var want []string
		sights := map[string]*idSight{}
		for _, x := range recs {
			s, ok := sights[x.ref]
			if !ok {
				s = c.h.scopeAllowedIDs(r, x.ref)
				sights[x.ref] = s
			}
			if s.OK(x.id) {
				want = append(want, x.id)
			}
		}
		got := infraRecordIDs(t, c.h, r, root)
		sort.Strings(want)
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: Reiter %d Vorgänge, allowedIDsFor %d", c.name, len(got), len(want))
		}
		if len(want) != c.want {
			t.Errorf("%s: %d sichtbar, erwartet %d", c.name, len(want), c.want)
		}
	}
}

// M4: Ohne Zwischenspeicher lädt constructionSnap jedes Mal frisch und warnt einmal je Prozess.
func TestConstructionNoCacheWarnsOnce(t *testing.T) {
	e := newSightCmpEnv(t)
	buf := &lockedBuffer{}
	prev := log.Logger
	// SyncWriter + eigene Sperre: Hintergrund-Goroutinen früherer Tests schreiben evtl. gleichzeitig (-race)
	log.Logger = zerolog.New(zerolog.SyncWriter(buf))
	t.Cleanup(func() { log.Logger = prev })
	constructionNoCacheOnce = sync.Once{}
	h := &Handler{db: e.pool}
	for i := 0; i < 3; i++ {
		if _, err := h.constructionSnap(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if out := buf.String(); strings.Count(out, "Zwischenspeicher fehlt") != 1 {
		t.Errorf("Warnungen: %d\n%s", strings.Count(out, "Zwischenspeicher fehlt"), out)
	}
}

// lockedBuffer: Puffer, der Schreiben und Lesen unter derselben Sperre hält.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
