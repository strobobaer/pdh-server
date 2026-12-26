//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
)

// Wird am geplanten Termin nur die Person gewechselt, zählt ihre Abwesenheit an diesem Tag.
func TestDueDateVisitStaffAbsence(t *testing.T) {
	f := newCVFx(t)
	pa := f.mk("PS", f.infraA, time.Now().AddDate(0, 1, 0), &f.person, nil, nil)
	v := f.visits(pa)[1]
	day := dueWorkday(t, f.pool, v.Day)
	f.exec(`UPDATE maintenance_visits SET day = $2::date, date_manual = true WHERE id = $1::uuid`, v.ID, day.Format(dayISO))
	other := f.user("vf_pvs", f.role("vf_pvsr", nil))
	f.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'vacation', 'approved', $2::date, $2::date, 1)`,
		other, day.Format(dayISO))
	state := func() (person, d string) {
		if err := f.pool.QueryRow(context.Background(), `SELECT COALESCE(assigned_to::text, ''), day::text FROM maintenance_visits WHERE id = $1::uuid`,
			v.ID).Scan(&person, &d); err != nil {
			t.Fatal(err)
		}
		return
	}
	call := func(path, contentType, body string, h http.HandlerFunc, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: f.editA, Role: users.Role(f.roleEditA)}))
		w := httptest.NewRecorder()
		h(w, withChiParam(r, "id", v.ID))
		return w
	}
	planner := url.Values{"due_date": {day.Format(dayISO)}, "assigned_to": {other}, "month": {"2027-01"}}.Encode()
	wantAsk(t, "Planer", call("/planner/maintenance-visits/"+v.ID, dueForm, planner, f.h.PlannerVisitSaveWeb))
	wantAsk(t, "Jahresplan", call("/maintenance/visits/"+v.ID+"/staff", dueJS, `{"assigned_to":"`+other+`"}`, f.h.MaintenanceVisitStaffWeb))
	if p, d := state(); p != f.person || d != day.Format(dayISO) {
		t.Fatalf("trotz Rückfrage geändert: %s %s", p, d)
	}
	// scheitert das Besetzen, bleibt der Termin weder verschoben noch als Handtermin festgesetzt
	f.exec(`UPDATE maintenance_visits SET date_manual = false WHERE id = $1::uuid`, v.ID)
	f.exec(`CREATE OR REPLACE FUNCTION zz_staff_boom() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$ LANGUAGE plpgsql`)
	f.exec(`CREATE TRIGGER zz_staff_boom BEFORE UPDATE ON maintenance_visits FOR EACH ROW WHEN (NEW.assigned_to = '` + other + `') EXECUTE FUNCTION zz_staff_boom()`)
	drop := func() {
		_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_staff_boom ON maintenance_visits`)
	}
	t.Cleanup(drop)
	for what, run := range map[string]func(){
		"Planer": func() {
			call("/planner/maintenance-visits/"+v.ID, dueForm, planner, f.h.PlannerVisitSaveWeb, duedate.HeaderAnswer, "keep")
		},
		"Jahresplan": func() {
			call("/maintenance/visits/"+v.ID+"/staff", dueJS, `{"assigned_to":"`+other+`"}`, f.h.MaintenanceVisitStaffWeb, duedate.HeaderAnswer, "keep")
		},
	} {
		run()
		var manual bool
		if err := f.pool.QueryRow(context.Background(), `SELECT date_manual FROM maintenance_visits WHERE id = $1::uuid`, v.ID).Scan(&manual); err != nil || manual {
			t.Errorf("%s: Handtermin trotz gescheiterter Besetzung (%v)", what, err)
		}
		f.exec(`UPDATE maintenance_visits SET date_manual = false WHERE id = $1::uuid`, v.ID)
	}
	drop()
	// trotzdem: Person wechselt, Tag bleibt
	call("/maintenance/visits/"+v.ID+"/staff", dueJS, `{"assigned_to":"`+other+`"}`, f.h.MaintenanceVisitStaffWeb, duedate.HeaderAnswer, "keep")
	if p, d := state(); p != other || d != day.Format(dayISO) {
		t.Errorf("trotzdem: %s %s", p, d)
	}
}

// Datum und Person zusammen: scheitert das Besetzen, bleibt auch der Tag.
func TestDueDateVisitDateAndPersonAtomic(t *testing.T) {
	f := newCVFx(t)
	pa := f.mk("PA", f.infraA, time.Now().AddDate(0, 1, 0), &f.person, nil, nil)
	v := f.visits(pa)[1]
	to := dueWorkday(t, f.pool, v.Day.AddDate(0, 0, 2))
	other := f.user("vf_pva", f.role("vf_pvar", nil))
	f.exec(`CREATE OR REPLACE FUNCTION zz_staff_boom() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$ LANGUAGE plpgsql`)
	f.exec(`CREATE TRIGGER zz_staff_boom2 BEFORE UPDATE ON maintenance_visits FOR EACH ROW WHEN (NEW.assigned_to = '` + other + `') EXECUTE FUNCTION zz_staff_boom()`)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_staff_boom2 ON maintenance_visits`)
	})
	form := url.Values{"due_date": {to.Format(dayISO)}, "assigned_to": {other}, "month": {"2027-01"}}
	r := httptest.NewRequest(http.MethodPost, "/planner/maintenance-visits/"+v.ID, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", dueForm)
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: f.editA, Role: users.Role(f.roleEditA)}))
	w := httptest.NewRecorder()
	f.h.PlannerVisitSaveWeb(w, withChiParam(r, "id", v.ID))
	var day string
	var manual bool
	if err := f.pool.QueryRow(context.Background(), `SELECT day::text, date_manual FROM maintenance_visits WHERE id = $1::uuid`, v.ID).Scan(&day, &manual); err != nil {
		t.Fatal(err)
	}
	if day != v.Day.Format(dayISO) || manual {
		t.Errorf("trotz gescheiterter Besetzung verschoben: %s manuell=%v (%d %s)", day, manual, w.Code, w.Header().Get("Location"))
	}
}
