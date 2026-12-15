//go:build integration

package web

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// Migration 259: Anlagen im Bau, Projektmitglieder, Sichten, Rechte.
func TestConstructionMigration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // erst nach dem Aufräumen (t.Cleanup läuft rückwärts)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		must(pool.QueryRow(ctx, q, args...).Scan(&s))
		return s
	}
	code := func(err error) string {
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			return pe.Code
		}
		if err == nil {
			return ""
		}
		return err.Error()
	}
	must(database.RunMigrations(ctx, pool, "../../migrations"))

	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	newUser := func(name string) string {
		return str(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', 'T', $1, 'admin', '', '') RETURNING id::text`, name+sfx)
	}
	creator, resp, assigned, member, groupMember := newUser("cb1"), newUser("cb2"), newUser("cb3"), newUser("cb4"), newUser("cb5")
	group := str(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "Bau-Gruppe "+sfx)
	project := str(`INSERT INTO projects (name, responsible_to, assigned_to, assigned_group_id, created_by)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid) RETURNING id::text`, "Neue Linie "+sfx, resp, assigned, group, creator)
	project2 := str(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Andere Linie "+sfx, creator)
	halle := str(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Halle "+sfx)
	linie := str(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "Linie "+sfx, halle)
	presse := str(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "Presse "+sfx, linie)
	halle2 := str(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Halle B "+sfx)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = ANY($1::uuid[])`, []string{halle, linie, presse, halle2})
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{presse, linie, halle, halle2})
		_, _ = pool.Exec(c, `DELETE FROM projects WHERE id = ANY($1::uuid[])`, []string{project, project2})
		_, _ = pool.Exec(c, `DELETE FROM user_groups WHERE id = $1::uuid`, group)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{creator, resp, assigned, member, groupMember})
	})
	must(cmErr(pool.Exec(ctx, `INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, group, groupMember)))
	must(cmErr(pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id, added_by) VALUES ($1::uuid, $2::uuid, $3::uuid)`, project, member, creator)))
	// Mitglied, das zugleich verantwortlich ist: nur einmal in der Sicht
	must(cmErr(pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, resp)))

	// Kennzeichen an der Linie gelingt
	must(cmErr(pool.Exec(ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)))

	rows, err := pool.Query(ctx, `SELECT infrastructure_id::text, project_id::text, root_id::text FROM infrastructure_construction WHERE infrastructure_id = ANY($1::uuid[])`, []string{halle, linie, presse})
	must(err)
	got := map[string][2]string{}
	for rows.Next() {
		var i, p, r string
		must(rows.Scan(&i, &p, &r))
		got[i] = [2]string{p, r}
	}
	must(rows.Err())
	if len(got) != 2 || got[linie] != [2]string{project, linie} || got[presse] != [2]string{project, linie} {
		t.Errorf("infrastructure_construction: %v", got)
	}
	if _, ok := got[halle]; ok {
		t.Errorf("Halle darf nicht im Bau sein: %v", got[halle])
	}

	// Kennzeichen darunter (gleiches oder anderes Projekt) und darüber lehnt der Auslöser ab
	for _, p := range []string{project, project2} {
		_, err = pool.Exec(ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, p, presse)
		if c := code(err); c != "P0001" {
			t.Errorf("Kennzeichen an Presse (%s): %s, erwartet P0001", p, c)
		}
	}
	_, err = pool.Exec(ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project2, halle)
	if c := code(err); c != "P0001" {
		t.Errorf("Kennzeichen an Halle über der Linie: %s, erwartet P0001", c)
	}
	// Umhängen: Halle B mit eigenem Kennzeichen unter die Linie im Bau
	must(cmErr(pool.Exec(ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project2, halle2)))
	_, err = pool.Exec(ctx, `UPDATE infrastructure SET parent_id = $1::uuid WHERE id = $2::uuid`, linie, halle2)
	if c := code(err); c != "P0001" {
		t.Errorf("Anlage mit Kennzeichen unter Anlage im Bau hängen: %s, erwartet P0001", c)
	}
	_, err = pool.Exec(ctx, `INSERT INTO infrastructure (name, type, parent_id, construction_project_id, construction_since)
		VALUES ($1, 'plant', $2::uuid, $3::uuid, NOW())`, "Neu "+sfx, linie, project2)
	if c := code(err); c != "P0001" {
		t.Errorf("Neue Anlage mit Kennzeichen unter Anlage im Bau: %s, erwartet P0001", c)
	}

	// Beide Spalten gehören zusammen
	_, err = pool.Exec(ctx, `UPDATE infrastructure SET construction_since = NOW() WHERE id = $1::uuid`, presse)
	if c := code(err); c != "23514" {
		t.Errorf("construction_since ohne Projekt: %s, erwartet 23514", c)
	}

	// Projekt mit Kennzeichen lässt sich nicht löschen
	_, err = pool.Exec(ctx, `DELETE FROM projects WHERE id = $1::uuid`, project)
	if c := code(err); c != "23503" && c != "23001" { // 23001: PostgreSQL 18
		t.Errorf("Projekt mit Anlage im Bau löschen: %s, erwartet 23503", c)
	}

	// project_people: jede Person genau einmal
	prow, err := pool.Query(ctx, `SELECT user_id::text FROM project_people WHERE project_id = $1::uuid`, project)
	must(err)
	var people []string
	for prow.Next() {
		var u string
		must(prow.Scan(&u))
		people = append(people, u)
	}
	must(prow.Err())
	want := []string{creator, resp, assigned, member, groupMember}
	sort.Strings(people)
	sort.Strings(want)
	if strings.Join(people, ",") != strings.Join(want, ",") {
		t.Errorf("project_people: %v, erwartet %v", people, want)
	}

	// Mitglieder fallen mit dem Benutzer weg (CASCADE)
	must(cmErr(pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, member)))
	var n int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, project, member).Scan(&n))
	if n != 0 {
		t.Errorf("Mitglied nach Löschen des Benutzers: %d", n)
	}

	// Rechte
	for _, key := range []string{"infrastructure.construction", "infrastructure.invest"} {
		var cat string
		must(pool.QueryRow(ctx, `SELECT category FROM permissions WHERE key = $1`, key).Scan(&cat))
		if cat != "Infrastruktur & Anlagen" {
			t.Errorf("%s: Kategorie %q", key, cat)
		}
		rr, err := pool.Query(ctx, `SELECT r.key, rp.department_id IS NULL FROM role_permissions rp
			JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id WHERE p.key = $1`, key)
		must(err)
		var roles []string
		for rr.Next() {
			var rk string
			var global bool
			must(rr.Scan(&rk, &global))
			if !global {
				t.Errorf("%s: Vergabe an %s mit Abteilung", key, rk)
			}
			roles = append(roles, rk)
		}
		must(rr.Err())
		if len(roles) != 1 || roles[0] != "admin" {
			t.Errorf("%s: Rollen %v, erwartet nur admin", key, roles)
		}
	}
}

func cmErr(_ pgconn.CommandTag, err error) error { return err }
