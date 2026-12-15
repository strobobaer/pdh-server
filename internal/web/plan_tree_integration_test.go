//go:build integration

// Baum der Personen und Teams für Zeitbuchungen und Anwesenheit gegen die Labor-Datenbank: der
// Baum zeigt nie mehr als die Liste daneben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestPlanTree' ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// planText: alle Knoten- und Blatt-Kennungen und Namen des Baums.
func planText(v *treeView) string {
	var b strings.Builder
	var walk func(ns []treeNode)
	walk = func(ns []treeNode) {
		for _, n := range ns {
			b.WriteString("[" + n.ID + "|" + n.Name + "]")
			for _, l := range n.Leaves {
				b.WriteString("{" + l.ID + "|" + l.Title + "}")
			}
			walk(n.Children)
		}
	}
	if v != nil {
		walk(v.Nodes)
	}
	return b.String()
}

func planTreeEnv(t *testing.T) *srEnv {
	e := newSREnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	return e
}

func (e *srEnv) planBase(uid, path string, frame bool) *BaseData {
	e.t.Helper()
	return &BaseData{NewFrame: frame, Lang: "de"}
}

func TestPlanTreeTimeSightIntegration(t *testing.T) {
	e := planTreeEnv(t)
	own := e.person("plown")
	mgr := e.person("plmgr")
	sub := e.person("plsub")
	other := e.person("plother")
	lead := e.person("pllead", "timetracking.view_all@"+e.dA)
	e.exec(`UPDATE users SET manager_id = $1::uuid WHERE id = $2::uuid`, mgr, sub)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = ANY($2::uuid[])`, e.dA, []string{own, sub})
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dB, other)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{own, mgr, sub, other, lead})
	})
	entry := func(uid, mark string) string {
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, target_kind)
			VALUES ($1::uuid, 'production', gen_random_uuid(), $2, NOW() - interval '2 minutes', NOW() - interval '1 minute', 1, 'other') RETURNING id::text`, uid, mark)
	}
	eOwn, eSub, eOther := entry(own, "PLOWN"), entry(sub, "PLSUB"), entry(other, "PLOTHER")

	tree := func(uid, q string) (string, string) {
		t.Helper()
		w := e.serve("/time", e.h.TimeTracking, e.req("GET", "/time"+q, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", q, w.Code, w.Body.String())
		}
		r := e.req("GET", "/time"+q, uid, nil)
		f := timeFilterFrom(r.URL.Query(), nil)
		if err := e.h.timeScope(r, &f); err != nil {
			t.Fatal(err)
		}
		b := e.planBase(uid, "/time"+q, true)
		e.h.attachTimeTree(r, b, f, nil)
		return planText(b.PlanTree), w.Body.String()
	}
	has := func(name, s string, want bool, part string) {
		t.Helper()
		if strings.Contains(s, part) != want {
			t.Errorf("%s: %q enthalten=%v erwartet: %s", name, part, !want, s)
		}
	}

	got, _ := tree(own, "")
	has("nur eigene", got, true, eOwn)
	for _, x := range []string{eSub, eOther, sub, other, e.dB} {
		has("nur eigene", got, false, x)
	}
	got, _ = tree(mgr, "")
	has("Vorgesetzte", got, true, eSub)
	has("Vorgesetzte", got, false, eOther)
	has("Vorgesetzte", got, false, other)
	got, _ = tree(lead, "")
	has("Teamleitung A", got, true, eSub)
	has("Teamleitung A", got, true, eOwn)
	has("Teamleitung A", got, false, eOther)
	has("Teamleitung A", got, false, other)
	has("Teamleitung A", got, false, e.dB)

	// die Auswahl einer Person verengt die Liste, nicht den Baum
	got, body := tree(lead, "?person="+sub)
	has("Baum bei Auswahl", got, true, eOwn)
	has("Liste bei Auswahl", body, true, "PLSUB")
	has("Liste bei Auswahl", body, false, "PLOWN")

	// Personen-Abteilung: nie mehr als sichtbar
	_, body = tree(lead, "?personenabteilung="+e.dA)
	has("Abteilung A", body, true, "PLSUB")
	_, body = tree(lead, "?personenabteilung="+e.dB)
	has("fremde Abteilung", body, false, "PLOTHER")
	has("fremde Abteilung", body, false, "PLSUB")
	_, body = tree(own, "?personenabteilung="+e.dA)
	has("nur eigene in Abteilung", body, true, "PLOWN")
	has("nur eigene in Abteilung", body, false, "PLSUB")

	// klassischer Rahmen und eingebettet: kein Baum
	r := e.req("GET", "/time", lead, nil)
	f := timeFilterFrom(r.URL.Query(), nil)
	e.must(e.h.timeScope(r, &f))
	b := e.planBase(lead, "/time", false)
	e.h.attachTimeTree(r, b, f, nil)
	if b.PlanTree != nil {
		t.Error("klassischer Rahmen bekommt den Baum")
	}
	b = e.planBase(lead, "/time?embed=1", true)
	e.h.attachTimeTree(e.req("GET", "/time?embed=1", lead, nil), b, f, nil)
	if b.PlanTree != nil {
		t.Error("eingebettet mit Baum")
	}
}

func TestPlanTreeAttendanceSightIntegration(t *testing.T) {
	e := planTreeEnv(t)
	viewer := e.person("paview", "attendance.view@"+e.dA)
	a := e.person("paone")
	b := e.person("patwo")
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dA, a)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dB, b)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attendance_events WHERE user_id = ANY($1::uuid[])`, []string{a, b})
	})
	for _, u := range []string{a, b} {
		e.exec(`INSERT INTO attendance_events (user_id, kind, at, origin_via) VALUES ($1::uuid, 'kommen', NOW() - interval '1 minute', 'pdh')`, u)
	}
	page := func(q string) string {
		t.Helper()
		w := e.serve("/attendance", e.h.AttendancePage, e.req("GET", "/attendance"+q, viewer, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", q, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	people, err := e.h.attPeople(e.req("GET", "/attendance", viewer, nil))
	e.must(err)
	tb := e.planBase(viewer, "/attendance", true)
	e.h.attachAttendanceTree(e.req("GET", "/attendance", viewer, nil), tb, people, listToday(), listToday())
	got := planText(tb.PlanTree)
	if !strings.Contains(got, a) || strings.Contains(got, b) || strings.Contains(got, e.dB) {
		t.Errorf("Baum der Anwesenheit: %s", got)
	}
	// Narrow: eine fremde Abteilung zeigt niemanden, die eigene nur Sichtbare
	n, err := e.h.attNarrow(context.Background(), people, "", e.dA, "")
	e.must(err)
	if len(n) != 1 || n[0].ID != a {
		t.Errorf("Abteilung A: %+v", n)
	}
	n, err = e.h.attNarrow(context.Background(), people, "", e.dB, "")
	e.must(err)
	if len(n) != 0 {
		t.Errorf("fremde Abteilung zeigt Personen: %+v", n)
	}
	// die Auswahl wirkt auf die Seite; eine fremde Abteilung zeigt keine Zeiten (alle Testpersonen
	// heißen gleich, deshalb zählen die Tageszeilen)
	days := func(q string) int { return strings.Count(page(q), `class="at-day"`) }
	if n := days("?personenabteilung=" + e.dA); n != 1 {
		t.Errorf("Abteilung A: %d Tageszeilen", n)
	}
	if n := days("?personenabteilung=" + e.dB); n != 0 {
		t.Errorf("fremde Abteilung: %d Tageszeilen", n)
	}
}

// Eine geratene Kennung verrät weder den Namen einer fremden Abteilung oder eines Teams noch,
// wer darunter fällt; ein abgeschaltetes Team filtert nichts.
func TestPlanTreeSelectionNamesIntegration(t *testing.T) {
	e := planTreeEnv(t)
	viewer := e.person("pnview", "attendance.view@"+e.dA)
	own := e.person("pnown")
	a := e.person("pnone")
	b := e.person("pntwo")
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = ANY($2::uuid[])`, e.dA, []string{own, a})
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dB, b)
	e.warm()
	team := e.id(`INSERT INTO user_groups (name) VALUES ('PNGEHEIM-' || gen_random_uuid()::text) RETURNING id::text`)
	off := e.id(`INSERT INTO user_groups (name, active) VALUES ('PNAUS-' || gen_random_uuid()::text, FALSE) RETURNING id::text`)
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)`, team, b, off, a)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_group_members WHERE group_id = ANY($1::uuid[])`, []string{team, off})
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = ANY($1::uuid[])`, []string{team, off})
	})
	name := func(table, id string) string { return e.id(`SELECT name FROM `+table+` WHERE id = $1::uuid`, id) }
	nameA, nameB, nameTeam := name("departments", e.dA), name("departments", e.dB), name("user_groups", team)
	label := func(all bool, ids, deps []string, dept, tm string) string {
		t.Helper()
		return e.h.planSelectionLabel(context.Background(), "de", planSight{all: all, ids: ids, deps: deps}, "", dept, tm)
	}
	ids := []string{own}
	if got := label(false, ids, nil, e.dB, ""); got == "" || strings.Contains(got, nameB) {
		t.Errorf("fremde Abteilung: %q", got)
	}
	if got := label(false, ids, nil, "", team); got == "" || strings.Contains(got, nameTeam) {
		t.Errorf("fremdes Team: %q", got)
	}
	if got := label(false, ids, nil, e.dA, ""); !strings.Contains(got, nameA) {
		t.Errorf("eigene Abteilung: %q", got)
	}
	if got := label(false, ids, []string{e.dB}, e.dB, team); !strings.Contains(got, nameB) || !strings.Contains(got, nameTeam) {
		t.Errorf("Team und Abteilung zusammen: %q", got)
	}
	if got := label(true, nil, nil, e.dB, ""); !strings.Contains(got, nameB) {
		t.Errorf("Blick auf alle: %q", got)
	}

	people, err := e.h.attPeople(e.req("GET", "/attendance", viewer, nil))
	e.must(err)
	n, err := e.h.attNarrow(context.Background(), people, "", "", off)
	e.must(err)
	if len(n) != 0 {
		t.Errorf("abgeschaltetes Team zeigt Personen: %+v", n)
	}
	// übergeordnete Abteilung ohne sichtbare Person: nicht zu erkunden
	parent := e.id(`INSERT INTO departments (name) VALUES ('PNOBEN-' || gen_random_uuid()::text) RETURNING id::text`)
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = $2::uuid`, parent, e.dA)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE departments SET parent_id = NULL WHERE parent_id = $1::uuid`, parent)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM departments WHERE id = $1::uuid`, parent)
	})
	n, err = e.h.attNarrow(context.Background(), people, "", parent, "")
	e.must(err)
	if len(n) != 0 {
		t.Errorf("übergeordnete Abteilung ohne sichtbare Person: %+v", n)
	}
	w := e.serve("/time", e.h.TimeTracking, e.req("GET", "/time?personenabteilung="+e.dB, own, nil))
	if strings.Contains(w.Body.String(), "plan-selection\">"+nameB) || strings.Contains(w.Body.String(), ": "+nameB) {
		t.Error("/time nennt die fremde Abteilung im Hinweis")
	}
}

// attSQLTrace: merkt sich, für wie viele Personen die volle Anwesenheitsauswertung lädt
// (nur sie liest die Herkunft der Buchungen mit).
type attSQLTrace struct {
	mu   sync.Mutex
	full []int
}

func (q *attSQLTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FROM attendance_events") && strings.Contains(d.SQL, "origin_via") && len(d.Args) > 0 {
		if ids, ok := d.Args[0].([]string); ok {
			q.mu.Lock()
			q.full = append(q.full, len(ids))
			q.mu.Unlock()
		}
	}
	return ctx
}

func (q *attSQLTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Bei einer Einzelauswahl lädt die Seite nur diese Person voll; der Baum links zeigt trotzdem
// die Tage aller sichtbaren Personen.
func TestPlanTreeAttendanceSlimLoadIntegration(t *testing.T) {
	e := planTreeEnv(t)
	viewer := e.person("psview", "attendance.view@"+e.dA)
	a := e.person("psone")
	b := e.person("pstwo")
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = ANY($2::uuid[])`, e.dA, []string{a, b})
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, viewer)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attendance_events WHERE user_id = ANY($1::uuid[])`, []string{a, b})
	})
	for _, u := range []string{a, b} {
		e.exec(`INSERT INTO attendance_events (user_id, kind, at, origin_via) VALUES ($1::uuid, 'kommen', NOW() - interval '1 minute', 'pdh')`, u)
	}
	cfg := e.pool.Config()
	trace := &attSQLTrace{}
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	e.must(err)
	t.Cleanup(pool.Close)
	r := e.req("GET", "/attendance?person="+a, viewer, nil)
	old := e.h.db
	e.h.db = pool
	defer func() { e.h.db = old }()
	w := e.serve("/attendance", e.h.AttendancePage, r)
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
	}
	if len(trace.full) != 1 || trace.full[0] != 1 {
		t.Errorf("volle Auswertung für %v Personen, erwartet einmal 1", trace.full)
	}
	if n := strings.Count(w.Body.String(), `class="at-day"`); n != 1 {
		t.Errorf("Liste: %d Tageszeilen", n)
	}
	// der Baum hat weiter die Tage beider Personen (Blatt-Verweise auf die Tageszeile)
	for _, u := range []string{a, b} {
		// genau der Verweis des Tagesblatts dieser Person (die Zeilen der Liste tragen nur id="tag-…")
		if !regexp.MustCompile(`#tag-\d{4}-\d{2}-\d{2}-` + u).MatchString(w.Body.String()) {
			t.Errorf("Baum ohne Tag der Person %s", u)
		}
	}
}

// Die schlanke Abfrage des Baums liefert dieselben Tage und Werte wie die volle Auswertung.
func TestPlanTreeAttendanceTreeRowsIntegration(t *testing.T) {
	e := planTreeEnv(t)
	viewer := e.person("prview", "attendance.view@"+e.dA)
	a := e.person("prone")
	b := e.person("prtwo")
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = ANY($2::uuid[])`, e.dA, []string{a, b})
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attendance_events WHERE user_id = ANY($1::uuid[])`, []string{a, b})
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE user_id = ANY($1::uuid[])`, []string{a, b})
	})
	day := listToday().AddDate(0, 0, -3)
	at := func(d, h, m int) time.Time {
		return day.AddDate(0, 0, d).Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
	}
	event := func(uid, kind string, when time.Time) {
		e.exec(`INSERT INTO attendance_events (user_id, kind, at, origin_via) VALUES ($1::uuid, $2, $3, 'pdh')`, uid, kind, when)
	}
	work := func(uid string, start time.Time, end any, forgotten bool) {
		e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, origin_via, forgotten)
			VALUES ($1::uuid, 'other', gen_random_uuid(), 'PRARBEIT', $2, $3, 'pdh', $4)`, uid, start, end, forgotten)
	}
	event(a, "kommen", at(0, 7, 0)) // mit Pause
	event(a, "pause_beginn", at(0, 12, 0))
	event(a, "pause_ende", at(0, 12, 30))
	event(a, "gehen", at(0, 15, 0))
	event(a, "kommen", at(1, 22, 0)) // über Mitternacht
	event(a, "gehen", at(2, 6, 0))
	event(b, "kommen", at(0, 8, 0)) // ohne Gehen
	work(a, at(0, 8, 0), at(0, 9, 30), false)
	work(a, at(0, 10, 0), at(0, 10, 0).Add(20*time.Second), false) // zählt als 1 Minute
	work(b, at(1, 9, 0), at(1, 10, 0), true)                       // vergessen: zählt nicht
	work(b, at(2, 9, 0), nil, false)                               // läuft

	r := e.req("GET", "/attendance", viewer, nil)
	all, err := e.h.attPeople(r)
	e.must(err)
	var people []attPerson
	for _, p := range all {
		if p.ID == a || p.ID == b {
			people = append(people, p)
		}
	}
	if len(people) != 2 {
		t.Fatalf("Personen: %+v", people)
	}
	key := func(rows []attRow) []string {
		var out []string
		for _, x := range rows {
			out = append(out, fmt.Sprintf("%s|%s|%s|%s-%s|%d|%v|%v", x.PersonID, x.DayKey, x.Day, x.Kommen, x.Gehen, x.WorkMin, x.Open, x.Forgotten))
		}
		slices.Sort(out)
		return out
	}
	full, err := e.h.attLoad(r, people, day, listToday())
	e.must(err)
	slim, err := e.h.attTreeRows(context.Background(), people, day, listToday())
	e.must(err)
	if len(full) < 4 {
		t.Fatalf("zu wenige Tage: %v", key(full))
	}
	if !slices.Equal(key(full), key(slim)) {
		t.Errorf("Tage weichen ab:\nvoll     %v\nschlank  %v", key(full), key(slim))
	}
}
