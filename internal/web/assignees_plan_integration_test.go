//go:build integration

// Zuständige Paket 3: Planer und Kalender zeigen einen Vorgang bei jeder zuständigen
// Person; der Wechsel der Person verdrängt die weiteren nicht.
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/assignees"
)

// people schreibt die Zuständigen eines Datensatzes und liest sie zurück.
func (f *cvFx) people(ref, id string, ids ...string) {
	f.t.Helper()
	_, err := assignees.Save(context.Background(), f.pool, ref, id, ids, f.creator)
	f.must(err)
}

func (f *cvFx) who(ref, id string) string {
	f.t.Helper()
	ids, err := assignees.List(context.Background(), f.pool, ref, id)
	f.must(err)
	return strings.Join(ids, ",")
}

// second: weitere Person der Abteilung A.
func (f *cvFx) second(name string) string {
	f.t.Helper()
	uid := f.user("vf_cv2"+strings.ToLower(name), f.role("vf_cv2r"+strings.ToLower(name), map[string]string{"maintenance.view": f.deptA}))
	f.exec(`UPDATE users SET department_id = $2::uuid, first_name = $3, last_name = 'Zweit' WHERE id = $1::uuid`, uid, f.deptA, name)
	return uid
}

// taskOf: Auftrag an Anlage A mit Tag und Zuständigen.
func (f *cvFx) taskOf(title string, due time.Time, ids ...string) string {
	f.t.Helper()
	id := f.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ($1, $2::uuid, $3, $4::uuid) RETURNING id::text`,
		title+" "+f.sfx, f.infraA, due, f.creator)
	f.t.Cleanup(func() { f.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id) })
	f.people(assignees.Maintenance, id, ids...)
	return id
}

func TestCalendarEveryAssignee(t *testing.T) {
	f := newCVFx(t)
	zwei := f.second("Bea")
	plan := f.mk("KZ", f.infraA, time.Now().AddDate(0, 0, 20), &f.person, nil, nil)
	v := f.visits(plan)[0]
	f.people(assignees.Visit, v.ID, f.person, zwei)
	due := dueWorkday(t, f.pool, v.Day.AddDate(0, 0, 1))
	f.taskOf("KAUF", time.Date(due.Year(), due.Month(), due.Day(), 10, 0, 0, 0, time.Local), f.person, zwei)

	perUser := func(d CalendarData, part string) map[string]int {
		out := map[string]int{}
		for _, row := range d.Rows {
			for _, c := range row.Cells {
				for _, it := range c.Items {
					if strings.Contains(it.Title, part+" "+f.sfx) && c.Date <= due.Format(dayISO) {
						out[row.UserID]++
					}
				}
			}
		}
		return out
	}
	// nur die Zeile der weiteren Person: der Vorgang steht trotzdem da
	d := f.h.buildCalendar(f.asUser(f.editA, f.roleEditA, calQuery(v.Day, zwei)), nil)
	for _, part := range []string{"KZ", "KAUF"} {
		if perUser(d, part)[zwei] != 1 {
			t.Errorf("%s fehlt bei der weiteren zuständigen Person: %v", part, perUser(d, part))
		}
	}
	for _, c := range chipsWith(planChips(d), "KZ "+f.sfx) {
		if c.Tip == "" || (c.More != "" && !strings.Contains(c.More, "Bea")) {
			t.Errorf("Hinweis ohne die weiteren: %+v", c)
		}
	}
	// beide Zeilen: je einmal, gezählt wird der Vorgang nur einmal
	q := "/calendar?set=1&show=maintenance_planned&show=maintenance&days=14&busy=0&dept=" + f.deptA + "&from=" + v.Day.Format(dayISO)
	d = f.h.buildCalendar(f.asUser(f.editA, f.roleEditA, q), nil)
	for _, part := range []string{"KZ", "KAUF"} {
		if got := perUser(d, part); got[f.person] != 1 || got[zwei] != 1 {
			t.Errorf("%s nicht in beiden Zeilen: %v", part, got)
		}
	}
	if d.Counts["maintenance_planned"] != 1 || d.Counts["maintenance"] != 1 {
		t.Errorf("doppelt gezählt: %v", d.Counts)
	}
}

func TestPlannerEveryAssignee(t *testing.T) {
	f := newCVFx(t)
	ctx := context.Background()
	zwei, drei := f.second("Bea"), f.second("Cem")
	base := dueWorkday(t, f.pool, time.Date(time.Now().Year(), time.Now().Month()+2, 10, 0, 0, 0, 0, time.Local))
	plan := f.mk("PZ", f.infraA, base, &f.person, nil, nil)
	v := f.visits(plan)[0]
	f.people(assignees.Visit, v.ID, f.person, zwei)
	order := f.taskOf("PAUF", time.Date(base.Year(), base.Month(), base.Day(), 10, 0, 0, 0, time.Local), f.person, zwei)
	f.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days, note) VALUES ($1::uuid, 'vacation', 'approved', $2, $2, 1, '')`, zwei, v.Day.Format(dayISO))
	t.Cleanup(func() { f.pool.Exec(context.Background(), `DELETE FROM absences WHERE user_id = $1::uuid`, zwei) })

	d := f.h.maintTab(f.asUser(f.editA, f.roleEditA, "/planner?tab=maintenance&month="+base.Format("2006-01")))
	found := 0
	for _, w := range d.Weeks {
		for _, day := range w {
			for _, it := range day.Items {
				if !strings.Contains(it.Title, f.sfx) {
					continue
				}
				found++
				if !strings.HasSuffix(it.Assignee, " +1") || !strings.Contains(it.More, "Bea") || !strings.Contains(it.Names, "Bea") {
					t.Errorf("Anzeige der Zuständigen: %+v", it)
				}
				if it.Date == v.Day.Format(dayISO) && (!strings.Contains(it.Warn, "Bea") || it.WarnClass != "b-red") {
					t.Errorf("Abwesenheit der weiteren Person ohne Warnung: %+v", it)
				}
			}
		}
	}
	if found < 2 {
		t.Fatalf("Termin oder Auftrag fehlt im Planer (%d)", found)
	}

	save := func(fn http.HandlerFunc, id, who string) {
		t.Helper()
		form := url.Values{"due_date": {base.Format(dayISO)}, "assigned_to": {who}, "month": {base.Format("2006-01")}}
		r := httptest.NewRequest(http.MethodPost, "/planner/x/"+id, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(f.asUser(f.editA, f.roleEditA, "/").Context())
		w := httptest.NewRecorder()
		fn(w, withChiParam(r, "id", id))
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "msg=") {
			t.Fatalf("speichern %q: %d %s", who, w.Code, w.Header().Get("Location"))
		}
	}
	for ref, c := range map[string]struct {
		id string
		fn http.HandlerFunc
	}{assignees.Maintenance: {order, f.h.PlannerMaintSaveWeb}, assignees.Visit: {v.ID, f.h.PlannerVisitSaveWeb}} {
		save(c.fn, c.id, drei)
		if got := f.who(ref, c.id); got != drei+","+zwei {
			t.Errorf("%s: Wechsel der Hauptperson verdrängt die weiteren: %s", ref, got)
		}
		save(c.fn, c.id, "-")
		if got := f.who(ref, c.id); got != "" {
			t.Errorf("%s: „niemand“ lässt Zuständige stehen: %s", ref, got)
		}
	}
	var manual bool
	f.must(f.pool.QueryRow(ctx, `SELECT staff_manual FROM maintenance_tasks WHERE id = $1::uuid`, order).Scan(&manual))
	if !manual {
		t.Error("Besetzung des Auftrags nicht als „von Hand“ gemerkt")
	}
}
