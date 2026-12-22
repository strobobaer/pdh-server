package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Strg+K (0.82.149) gegen die Labor-Datenbank: Aufgaben folgen der Abteilungssicht, Wartung
// dem Ansichtsrecht in der Abteilung, Projekte und KVP den Regeln ihrer Seiten.
func TestPaletteMoreKindsSight(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		must(pool.QueryRow(ctx, q, args...).Scan(&s))
		return s
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	mark := "PK" + sfx
	depA := id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "PK A "+sfx)
	depB := id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "PK B "+sfx)
	infraA := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'line', $2::uuid) RETURNING id::text`, "PK Linie A "+sfx, depA)
	infraB := id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'line', $2::uuid) RETURNING id::text`, "PK Linie B "+sfx, depB)
	role := "pk" + sfx
	// Die Rolle gehört zur Abteilung A: Daraus folgt die Abteilungssicht (Aufgaben).
	_, err = pool.Exec(ctx, `INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'PK', 40, $2::uuid)`, role, depA)
	must(err)
	newUser := func(name string) string {
		return id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', 'P', 'K', $2, '', '') RETURNING id::text`, name+sfx, role)
	}
	me, other := newUser("pkme"), newUser("pkot")
	_, err = pool.Exec(ctx, `INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, $2::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key IN ('maintenance.view', 'tasks.view')`, role, depA)
	must(err)
	ins := func(q string, args ...any) { t.Helper(); _, e := pool.Exec(ctx, q, args...); must(e) }
	for n, inf := range map[string]string{"A": infraA, "B": infraB} {
		ins(`INSERT INTO maintenance_tasks (title, infrastructure_id, created_by, due_date) VALUES ($1, $2::uuid, $3::uuid, CURRENT_DATE)`, mark+" Wartung "+n, inf, other)
		ins(`INSERT INTO tasks (title, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid)`, mark+" Aufgabe "+n, inf, other)
	}
	ins(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid)`, mark+" Projekt meins", me)
	ins(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid)`, mark+" Projekt fremd", other)
	// Anlage in Abteilung B: auch mit projects.view überall nicht in der Suche (wie die Liste).
	ins(`INSERT INTO projects (name, created_by, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid)`, mark+" Projekt Abteilung B", other, infraB)
	ins(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'projects.view'`, role)
	ins(`INSERT INTO kvp_ideas (title, submitter_id, created_by) VALUES ($1, $2::uuid, $2::uuid)`, mark+" KVP meins", me)
	ins(`INSERT INTO kvp_ideas (title, submitter_id, created_by) VALUES ($1, $2::uuid, $2::uuid)`, mark+" KVP fremd", other)
	defer func() {
		for _, q := range []string{`DELETE FROM maintenance_tasks WHERE title LIKE $1`, `DELETE FROM tasks WHERE title LIKE $1`,`DELETE FROM projects WHERE name LIKE $1`, `DELETE FROM kvp_ideas WHERE title LIKE $1`} {
			_, _ = pool.Exec(ctx, q, mark+"%")
		}
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1::uuid, $2::uuid)`, me, other)
		_, _ = pool.Exec(ctx, `DELETE FROM roles WHERE key = $1`, role)
		_, _ = pool.Exec(ctx, `DELETE FROM infrastructure WHERE id IN ($1::uuid, $2::uuid)`, infraA, infraB)
		_, _ = pool.Exec(ctx, `DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid)`, depA, depB)
	}()
	rb := rbac.NewService(rbac.NewRepository(pool))
	must(rb.Warm(ctx))
	h := &Handler{db: pool, rbac: rb}
	req := httptest.NewRequest(http.MethodGet, "/api/palette", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: me, Role: users.Role(role)}))
	var got []string
	var taskNr string
	for _, p := range h.paletteRecords(req, mark) {
		// Aufgaben, Wartungen und Projekte tragen ihre Vorgangsnummer vor dem Titel („AU-0037 · …“)
		title := p.Title
		if m := setupNumberRe.FindStringSubmatch(title); m != nil {
			title = m[2]
			if strings.HasPrefix(m[1], "AU-") {
				taskNr = m[1]
			}
		}
		got = append(got, strings.TrimPrefix(title, mark+" "))
	}
	sort.Strings(got)
	if want := "Aufgabe A,KVP meins,Projekt fremd,Projekt meins,Wartung A"; strings.Join(got, ",") != want {
		t.Errorf("Treffer %v, erwartet %s", got, want)
	}
	// Die Suche nach der Nummer findet den Vorgang
	if taskNr == "" {
		t.Fatal("Aufgabe ohne Vorgangsnummer")
	}
	found := false
	for _, p := range h.paletteRecords(req, taskNr) {
		found = found || strings.HasPrefix(p.Title, taskNr+" · ")
	}
	if !found {
		t.Errorf("Suche nach %s findet die Aufgabe nicht", taskNr)
	}
}
