//go:build integration

// Zeitbuchungen und Anlagen im Bau (Projektmodus B1, Aufgabe 3 Korrekturrunden 1 und 2): Liste, Summen,
// Reiter, vergessene Arbeit und Export zeigen fremde Buchungen an einer Anlage im Bau nur
// Mitgliedern; die buchende Person sieht ihre eigenen immer; Buchungen ohne Anlage bleiben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestTimeListConstructionSight ./internal/web/
package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

func TestTimeListConstructionSight(t *testing.T) {
	e := newATEnv(t)
	deptA := e.dept("TSA")
	role := "tstest" + e.sfx
	owner := e.user("tsow", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, owner, deptA)
	lead := e.user("tsle", role, false) // Teamleitung: Zeiten aller in A, kein Mitglied
	e.grant(lead, "timetracking.view_all", deptA, true)
	boss := e.user("tsbo", role, false) // Zeiten aller überall, kein Mitglied
	e.grant(boss, "timetracking.view_all", "", true)
	member := e.user("tsme", role, false) // Zeiten aller in A, Mitglied des Projekts
	e.grant(member, "timetracking.view_all", deptA, true)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "TS P "+e.sfx, owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	linie := e.infra("TS Linie ", deptA, "")
	presse := e.infra("TS Presse ", "", linie)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	})
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, owner)
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, owner)
	})
	mark := "TSX" + e.sfx
	entry := func(infra, ago string, running, pending bool) string {
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind, pending)
			VALUES ($1::uuid, 'production', gen_random_uuid(), $6, NOW() - $3::interval,
			        CASE WHEN $4 THEN NULL ELSE NOW() - $3::interval + interval '30 minutes' END, CASE WHEN $4 THEN NULL ELSE 30 END,
			        NULLIF($2,'')::uuid, CASE WHEN $2 = '' THEN 'other' ELSE 'plant' END, $5) RETURNING id::text`, owner, infra, ago, running, pending, mark)
	}
	onPresse := entry(presse, "1 hour", false, false)
	free := entry("", "4 hours", false, false) // ohne Anlage: Person in A
	runP := entry(presse, "10 minutes", true, false) // läuft noch: zuletzt begonnen, sonst überschneidet es die übrigen
	pendP := entry(presse, "2 hours", false, true) // überschneidet sich nicht (harte Zeitregeln seit Migration 257)
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, forgotten, infrastructure_id)
		VALUES ($1::uuid, 'plant', gen_random_uuid(), $2, NOW() - interval '3 hours', NOW() - interval '3 hours', true, $3::uuid)`, owner, mark, presse)
	ours := map[string]bool{onPresse: true, free: true, runP: true, pendP: true}

	newH := func() *Handler {
		return &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
			time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
			users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	}
	h := newH()
	period := timeSightPeriod(owner)
	type view = timeSightView
	look := func(h *Handler, uid string) view {
		t.Helper()
		v, _ := lookTimeSight(t, e, h, uid, role, period, ours, mark)
		return v
	}
	join := func(ids ...string) string { sort.Strings(ids); return strings.Join(ids, ",") }
	every := view{ids: join(onPresse, free, runP, pendP), sum: 60, all: 4, running: 1, pending: 1, forgott: 1, forgotten: 1, csv: 4}
	onlyFree := view{ids: join(free), sum: 30, all: 1, csv: 1}
	check := func(name string, got, want view) {
		t.Helper()
		if got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}

	// ohne Anlage im Bau: wie bisher (Regression)
	check("Teamleitung vorher", look(h, lead), every)
	check("überall vorher", look(h, boss), every)
	check("Mitglied vorher", look(h, member), every)
	check("Person selbst vorher", look(h, owner), every)

	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	check("Teamleitung ohne Mitgliedschaft", look(h, lead), onlyFree)
	check("Zeiten aller überall ohne Mitgliedschaft", look(h, boss), onlyFree)
	check("Mitglied", look(h, member), every)
	check("Person selbst", look(h, owner), every)

	// Stand nicht ladbar: nur Buchungen ohne Anlage und die eigenen
	hb := newH()
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, errors.New("kaputt") }}
	check("Ladefehler, Zeiten aller überall", look(hb, boss), onlyFree)
	check("Ladefehler, Person selbst", look(hb, owner), every)
}

// timeSightView: was eine Person in /time von den Prüfbuchungen sieht.
type timeSightView struct {
	ids                                 string // Liste „Alle“ (nur Prüfbuchungen)
	sum, all, running, pending, forgott int
	forgotten, csv                      int
}

// timeSightPeriod: Zeitraum der letzten zwei Tage, eingeschränkt auf die buchende Person.
func timeSightPeriod(person string) string {
	today := listToday()
	return "von=" + today.AddDate(0, 0, -2).Format("2006-01-02") + "&bis=" + today.Format("2006-01-02") + "&person=" + person
}

// lookTimeSight: Liste, Summe, Reiterzahlen, vergessene Arbeit und beide CSV-Exporte für uid;
// zweiter Wert = beide Export-Dateien als Text.
func lookTimeSight(t *testing.T, e *atEnv, h *Handler, uid, role, period string, ours map[string]bool, mark string) (timeSightView, string) {
	t.Helper()
	u := &users.User{ID: uid, Role: users.Role(role)}
	filter := func(query string) timeFilter {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+query, nil), u)
		f := timeFilterFrom(req.URL.Query(), h.infraTreeRaw(e.ctx))
		if err := h.timeScope(req, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	var v timeSightView
	rows, err := h.loadTimeList(e.ctx, filter(period), 2000)
	e.must(err)
	var ids []string
	for _, r := range rows {
		if ours[r.e.ID] {
			ids = append(ids, r.e.ID)
		}
	}
	sort.Strings(ids)
	v.ids = strings.Join(ids, ",")
	v.sum, _, err = h.timeSums(e.ctx, filter(period))
	e.must(err)
	v.all, v.running, v.pending, v.forgott = h.timeTabCounts(e.ctx, filter(period))
	fg, err := h.loadTimeForgotten(e.ctx, filter(period+"&tab=vergessen"), 50)
	e.must(err)
	v.forgotten = len(fg)
	var bodies strings.Builder
	for _, q := range []string{"export=csv&" + period, "tab=vergessen&export=csv&" + period} {
		rec := httptest.NewRecorder()
		h.TimeTracking(rec, withUser(httptest.NewRequest(http.MethodGet, "/time?"+q, nil), u))
		if rec.Code != http.StatusOK {
			t.Fatalf("Export %s (%s): HTTP %d", uid, q, rec.Code)
		}
		bodies.WriteString(rec.Body.String())
		if strings.HasPrefix(q, "export=") {
			for _, row := range csvRows(t, rec.Body.String()) {
				if strings.Contains(strings.Join(row, ";"), mark) {
					v.csv++
				}
			}
		}
	}
	return v, bodies.String()
}

// Buchungen an Vorgängen tragen oft keine eigene Anlage (Fertigstellen-Assistent, Board, „Zeit
// starten“), aber den Vorgangstitel: Die Bau-Sperre gilt auch über die Anlage des Vorgangs –
// für Störung, Ticket, Aufgabe und Wartungsauftrag an einer Unteranlage im Bau, in Liste,
// Summe, Reitern, vergessener Arbeit und beiden Exporten. Mitglied und buchende Person sehen
// alles; außerhalb des Baus bleibt alles sichtbar; ein Ladefehler sperrt verschließend.
func TestTimeListConstructionSightViaRecord(t *testing.T) {
	e := newATEnv(t)
	deptA := e.dept("TVA")
	role := "tvtest" + e.sfx
	owner := e.user("tvow", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, owner, deptA)
	lead := e.user("tvle", role, false)
	e.grant(lead, "timetracking.view_all", deptA, true)
	boss := e.user("tvbo", role, false)
	e.grant(boss, "timetracking.view_all", "", true)
	member := e.user("tvme", role, false)
	e.grant(member, "timetracking.view_all", deptA, true)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "TV P "+e.sfx, owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	linie := e.infra("TV Linie ", deptA, "")
	presse := e.infra("TV Presse ", "", linie)
	normal := e.infra("TV Normal ", deptA, "")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	})
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member)
	// Titel fremder Vorgänge stehen nur bei denen, die die Vorgänge selbst sehen
	for _, uid := range []string{lead, boss, member} {
		for _, p := range []string{"faults.view", "tickets.view", "tasks.view", "maintenance.view"} {
			e.grant(uid, p, "", true)
		}
	}
	e.warm()

	mark := "TVX" + e.sfx
	title := func(kind string) string { return "TV geheim " + kind + " " + e.sfx }
	// Störungen an beiden Anlagen unterscheiden (nicht über den Kennungsanfang: UUIDv7 beginnen gleich)
	where := func(infra string) string {
		if infra == presse {
			return "an Presse"
		}
		return "an Normal"
	}
	rec := func(kind, infra string) string {
		var id string
		switch kind {
		case "fault":
			id = e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
				VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, title(kind)+" "+where(infra), infra, owner)
		case "ticket":
			id = e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id)
				VALUES ($1, '', 'medium', 'open', $3::uuid, $2::uuid) RETURNING id::text`, title(kind), infra, owner)
		case "task":
			id = e.id(`INSERT INTO tasks (title, status, infrastructure_id, created_by) VALUES ($1, 'open', $2::uuid, $3::uuid) RETURNING id::text`, title(kind), infra, owner)
			t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1::uuid`, id) })
		case "maintenance":
			id = e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by)
				VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid) RETURNING id::text`, title(kind), infra, owner)
			t.Cleanup(func() {
				_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id)
			})
		}
		return id
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, owner)
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, owner)
	})
	// Buchung ohne eigene Anlage an einem Vorgang, Text wie im Fertigstellen-Assistenten
	entry := func(kind, recID, text, ago string) string {
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, pending)
			VALUES ($1::uuid, $2::time_ref_type, $3::uuid, $4, NOW() - $5::interval, NOW() - $5::interval + interval '30 minutes', 30, false) RETURNING id::text`,
			owner, kind, recID, text+" "+mark, ago)
	}
	ours := map[string]bool{}
	var secret []string // Titel, die Nicht-Mitglieder nie sehen dürfen
	var all []string
	for i, kind := range []string{"fault", "ticket", "task", "maintenance"} {
		id := rec(kind, presse)
		tt := title(kind)
		if kind == "fault" {
			tt += " " + where(presse)
		}
		secret = append(secret, tt)
		x := entry(kind, id, "Vorgang: "+tt, fmt.Sprintf("%d hours", i+1))
		ours[x] = true
		all = append(all, x)
	}
	pf := rec("fault", presse)
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, forgotten)
		VALUES ($1::uuid, 'fault', $2::uuid, $3, NOW() - interval '3 hours', NOW() - interval '3 hours', true)`, owner, pf, title("fault")+" "+where(presse)+" vergessen")
	secret = append(secret, title("fault")+" "+where(presse)+" vergessen")
	outside := entry("fault", rec("fault", normal), "Vorgang: "+title("fault")+" "+where(normal), "5 hours") // Gegenprobe
	ours[outside] = true
	all = append(all, outside)

	newH := func() *Handler {
		return &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
			time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
			users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	}
	h := newH()
	period := timeSightPeriod(owner)
	sorted := func(ids ...string) string { sort.Strings(ids); return strings.Join(ids, ",") }
	every := timeSightView{ids: sorted(all...), sum: 150, all: 5, forgott: 1, forgotten: 1, csv: 5}
	onlyOutside := timeSightView{ids: outside, sum: 30, all: 1, csv: 1}
	none := timeSightView{}
	check := func(name string, h *Handler, uid string, want timeSightView, hidden bool) {
		t.Helper()
		got, body := lookTimeSight(t, e, h, uid, role, period, ours, mark)
		if got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
		for _, s := range secret {
			if strings.Contains(body, s) == hidden {
				t.Errorf("%s: Titel %q im Export gefunden=%v, erwartet %v", name, s, hidden, !hidden)
			}
		}
	}

	check("Teamleitung vorher", h, lead, every, false)
	check("überall vorher", h, boss, every, false)

	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	check("Teamleitung ohne Mitgliedschaft", h, lead, onlyOutside, true)
	check("Zeiten aller überall ohne Mitgliedschaft", h, boss, onlyOutside, true)
	check("Mitglied", h, member, every, false)
	check("Person selbst", h, owner, every, false)

	// beide Wege der Sperre liefern dasselbe: geladene Liste (Normalfall) und Menge in SQL
	// (wenn das Vorab-Laden scheitert)
	for _, p := range []struct{ name, uid string }{{"Teamleitung", lead}, {"überall", boss}, {"Mitglied", member}} {
		req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+period, nil), &users.User{ID: p.uid, Role: users.Role(role)})
		f := timeFilterFrom(req.URL.Query(), h.infraTreeRaw(e.ctx))
		e.must(h.timeScope(req, &f))
		if p.uid != member && f.lockRecs == nil {
			t.Fatalf("%s: Liste der gesperrten Vorgänge nicht geladen", p.name)
		}
		g := f
		g.lockRecs = nil
		view := func(f timeFilter) timeSightView {
			var v timeSightView
			rows, err := h.loadTimeList(e.ctx, f, 2000)
			e.must(err)
			var ids []string
			for _, r := range rows {
				if ours[r.e.ID] {
					ids = append(ids, r.e.ID)
				}
			}
			v.ids = sorted(ids...)
			v.sum, _, err = h.timeSums(e.ctx, f)
			e.must(err)
			v.all, v.running, v.pending, v.forgott = h.timeTabCounts(e.ctx, f)
			f.tab = "vergessen"
			fg, err := h.loadTimeForgotten(e.ctx, f, 50)
			e.must(err)
			v.forgotten = len(fg)
			return v
		}
		if a, b := view(f), view(g); a != b {
			t.Errorf("%s: geladene Liste %+v, Menge in SQL %+v", p.name, a, b)
		}
	}

	hb := newH()
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, errors.New("kaputt") }}
	check("Ladefehler, Zeiten aller überall", hb, boss, none, true)
	check("Ladefehler, Person selbst", hb, owner, every, false)
}

// Die Arten, an denen eine Zeit hängen kann, stehen vollständig in timeRefInfra: alle Werte des
// Enums time_ref_type (time_entries) und der Prüfregel von work_sessions.ref_type. Kommt eine Art
// dazu, wird dieser Test rot – dann in timeRefInfra eintragen, woher ihre Anlage kommt.
func TestTimeRefInfraCoversAllKinds(t *testing.T) {
	e := newATEnv(t)
	known := map[string]bool{}
	for _, k := range timeRefInfra {
		if known[k.ref] {
			t.Errorf("%s doppelt in timeRefInfra", k.ref)
		}
		known[k.ref] = true
	}
	var enum []string
	e.must(e.pool.QueryRow(e.ctx, `SELECT enum_range(NULL::time_ref_type)::text[]`).Scan(&enum))
	var def string
	e.must(e.pool.QueryRow(e.ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid = 'work_sessions'::regclass AND conname = 'work_sessions_ref_type_check'`).Scan(&def))
	ws := regexp.MustCompile(`'([a-z_]+)'::text`).FindAllStringSubmatch(def, -1)
	if len(enum) == 0 || len(ws) == 0 {
		t.Fatalf("Arten nicht gelesen: %v / %s", enum, def)
	}
	seen := map[string]bool{}
	for _, v := range enum {
		seen[v] = true
	}
	for _, m := range ws {
		seen[m[1]] = true
	}
	for v := range seen {
		if !known[v] {
			t.Errorf("Art %q fehlt in timeRefInfra (time_list.go)", v)
		}
	}
	for v := range known {
		if !seen[v] {
			t.Errorf("timeRefInfra nennt %q, die Datenbank kennt die Art nicht", v)
		}
	}
	// die Vorgangsarten mit Anlage tragen eine Abfrage, ausgenommene Typen keine
	want := map[string]bool{"ticket": true, "fault": true, "task": true, "maintenance": true, "plant": true}
	for _, k := range timeRefInfra {
		if has := k.table != "" || k.self; has != want[k.ref] {
			t.Errorf("%s: Anlage über das Ziel = %v, erwartet %v", k.ref, has, want[k.ref])
		}
	}
}
