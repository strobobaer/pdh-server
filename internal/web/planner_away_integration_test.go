//go:build integration

package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Schichtplan: Abteilungswahl im Rahmen der Rechte, Urlaub auch ohne
// Einteilung, ausgeblendete Personen bleiben beim Besetzen eingeteilt.
func TestPlannerDeptAndVacationIntegration(t *testing.T) {
	e := newATEnv(t)
	dA, dB := e.dept("PlA"), e.dept("PlB")
	role := "plaw" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, role)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })

	person := func(name, last, dept string) string {
		uid := e.user(name, role, false)
		e.exec(`UPDATE users SET first_name = 'Vor', last_name = $2, department_id = $3::uuid WHERE id = $1::uuid`, uid, last+e.sfx, dept)
		return uid
	}
	viewer := person("plv", "Seher", dA)
	vac := person("plu", "Urlauber", dA)
	sick := person("plk", "Krank", dA)
	other := person("plb", "Beta", dB)

	modelID := e.id(`INSERT INTO shift_models (name) VALUES ($1) RETURNING id::text`, "PM"+e.sfx)
	shift := e.id(`INSERT INTO shift_definitions (model_id, name, short_name, start_time, end_time) VALUES ($1::uuid, 'Frühschicht', 'F', '06:00', '14:00') RETURNING id::text`, modelID)
	for _, uid := range []string{viewer, other} {
		e.exec(`INSERT INTO shift_assignments (user_id, shift_id, date, created_by) VALUES ($1::uuid, $2::uuid, '2026-12-14', $3::uuid)`, uid, shift, viewer)
	}
	absent := func(uid, typ string, half bool) {
		e.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days, half_end)
			VALUES ($1::uuid, $2::text::absence_type, 'approved', '2026-12-14', '2026-12-15', 2, $3)`, uid, typ, half)
	}
	absent(vac, "vacation", true)
	absent(sick, "sick", false)
	absent(viewer, "vacation", false)
	absent(other, "vacation", false)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM absences WHERE user_id = ANY($1::uuid[])`, []string{viewer, vac, sick, other})
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_assignments WHERE shift_id = $1::uuid`, shift)
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_models WHERE id = $1::uuid`, modelID)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, "user:"+viewer+":planner_depts")
	})
	e.grant(viewer, "shifts.view", dA, true)
	e.grant(viewer, "shifts.edit", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}
	me := &users.User{ID: viewer, Role: users.Role(role)}

	load := func(query string) PlannerData {
		r := withUser(httptest.NewRequest("GET", "/planner?week=2026-12-14&model="+modelID+query, nil), me)
		d := PlannerData{PDF: h.shiftPDFChoicesFor(r)}
		h.plannerDeptScope(r, &d)
		h.fillShiftWeek(r, &d)
		return d
	}
	strip := func(name string) string { return strings.TrimSuffix(strings.TrimPrefix(name, "Vor "), e.sfx) }
	away := func(d PlannerData) string {
		var out []string
		if len(d.Away) > 0 {
			for _, a := range d.Away[0] {
				out = append(out, strip(a.Name)+"="+a.Label)
			}
		}
		return strings.Join(out, " ")
	}
	chips := func(d PlannerData) string {
		var out []string
		for _, p := range d.Rows[0].Cells[0].People {
			out = append(out, strip(p.Name)+"="+p.Away)
		}
		return strings.Join(out, " ")
	}

	// Recht nur in A: Abteilung B fehlt, auch wenn sie in der Adresse steht
	for _, q := range []string{"", "&dept=" + dB} {
		d := load(q)
		if got := chips(d); got != "Seher=Urlaub" {
			t.Errorf("%q Einteilung: %q", q, got)
		}
		if got := away(d); got != "Krank=abwesend Seher=Urlaub Urlauber=Urlaub" {
			t.Errorf("%q Abwesende: %q", q, got)
		}
		if _, ok := d.DayInfo["2026-12-14"].Absent[other]; ok {
			t.Errorf("%q: Abwesenheit aus B geht an den Browser", q)
		}
		if !d.Away[1][2].Half || d.Away[0][2].Half {
			t.Errorf("%q: halber Tag: %+v", q, d.Away)
		}
	}
	html := renderPage(t, loadTestTemplates(t), "planner", func() PlannerData {
		d := load("")
		d.Tab = "shifts"
		return d
	}())
	for _, want := range []string{"Abwesend", "pl-abs-vacation", `name="dept" value="` + dA + `"`, "pl-chip away"} {
		if !strings.Contains(html, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Contains(html, "Beta"+e.sfx) {
		t.Error("Seite zeigt eine Person aus B")
	}

	// Leitstand der Abteilung A als Gast und Startseiten-Widget: nie Personen aus B
	slug := "pld" + e.sfx
	e.exec(`INSERT INTO leitstaende (slug, name, department_id, active) VALUES ($1, $1, $2::uuid, true)`, slug, dA)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM leitstaende WHERE slug = $1`, slug) })
	hw := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	grid := func(label string, rec *httptest.ResponseRecorder) {
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, "Seher"+e.sfx) || strings.Contains(body, "Beta"+e.sfx) {
			t.Errorf("%s: %d, Seher %v, Beta %v", label, rec.Code, strings.Contains(body, "Seher"+e.sfx), strings.Contains(body, "Beta"+e.sfx))
		}
	}
	for _, extra := range []string{"", "&dept=" + dB} {
		rec := httptest.NewRecorder()
		hw.ShiftGridBoardWeb(rec, httptest.NewRequest("GET", "/global/shiftplan?b="+slug+"&week=2026-12-14&model="+modelID+extra, nil))
		grid("Leitstand"+extra, rec)
		rec = httptest.NewRecorder()
		hw.ShiftGridWeb(rec, withUser(httptest.NewRequest("GET", "/planner/grid-view?week=2026-12-14&model="+modelID+extra, nil), me))
		grid("Widget"+extra, rec)
	}

	// Besetzen: die ausgeblendete Person aus B bleibt
	body := `{"date":"2026-12-14","shift_id":"` + shift + `","user_ids":[],"before":["` + viewer + `"]}`
	rec := httptest.NewRecorder()
	h.PlannerCellWeb(rec, withUser(httptest.NewRequest("POST", "/planner/shifts/cell", strings.NewReader(body)), me))
	var left string
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE(string_agg(user_id::text, ','), '') FROM shift_assignments WHERE shift_id = $1::uuid`, shift).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || left != other {
		t.Errorf("Besetzen: %d, übrig %q (%s)", rec.Code, left, rec.Body.String())
	}

	// Recht überall: beide Abteilungen wählbar, die Wahl wird gemerkt und vorbelegt das PDF-Fenster
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, viewer)
	e.grant(viewer, "shifts.view", "", true)
	e.warm()
	if d := load("&deptsel=1&dept=" + dB); strings.Join(d.DeptIDs, ",") != dB || away(d) != "Beta=Urlaub" {
		t.Errorf("Wahl B: %v %q", d.DeptIDs, away(d))
	}
	if d := load(""); strings.Join(d.DeptIDs, ",") != dB || !d.DeptSel[dB] {
		t.Errorf("Wahl nicht gemerkt: %v", d.DeptIDs)
	}
	if d := load("&deptsel=1&dept=" + dA + "&dept=" + dB); len(d.DeptIDs) != 2 || !strings.Contains(away(d), "Beta=Urlaub") || !strings.Contains(away(d), "Urlauber=Urlaub") {
		t.Errorf("Wahl A+B: %v %q", d.DeptIDs, away(d))
	}
	if d := load("&deptsel=1"); len(d.DeptIDs) != 0 || len(load("").DeptIDs) != 0 {
		t.Errorf("„alle“ nicht gemerkt: %v", d.DeptIDs)
	}

	// mit „Abwesenheitsgrund sehen“: Auswahlfenster nennt ihn, Zeile und Namen bleiben „abwesend“
	e.grant(viewer, "absences.view_all", dA, true)
	e.warm()
	if d := load("&deptsel=1&dept=" + dA); d.DayInfo["2026-12-14"].Absent[sick] != "Krank" || !strings.Contains(away(d), "Krank=abwesend") {
		t.Errorf("Grund: Auswahl %q, Zeile %q", d.DayInfo["2026-12-14"].Absent[sick], away(d))
	}
	load("&deptsel=1")

	// PDF: Urlaub ohne Einteilung bleibt trotz Schichtmodell, mehrere Abteilungen
	pdf := func(query string) map[string]shiftPDFChip {
		t.Helper()
		r := withUser(httptest.NewRequest("GET", "/planner/pdf?from=2026-12-14&model="+modelID+query, nil), me)
		q, ok := shiftPDFParse(r)
		if !ok {
			t.Fatalf("Abfrage %q", query)
		}
		d, err := h.loadShiftPDF(r, q)
		if err != nil {
			t.Fatalf("%q: %v", query, err)
		}
		out := map[string]shiftPDFChip{}
		if len(d.Weeks) == 1 && d.Weeks[0].Away != nil {
			for _, c := range d.Weeks[0].Away.Cells[1].People { // Dienstag, 15.12.
				out[strip(c.Name)] = c
			}
		}
		return out
	}
	got := pdf("&dept=" + dA + "&dept=" + dB)
	if len(got) != 4 || got["Urlauber"].Note != "Urlaub ½" || !got["Urlauber"].Hatch || got["Urlauber"].Color != shiftPDFAbsenceColor["vacation"] ||
		got["Krank"].Note != "abwesend" || got["Krank"].Hatch || got["Krank"].Color != shiftPDFAbsenceColor["other"] || got["Beta"].Note != "Urlaub" {
		t.Errorf("PDF A+B: %+v", got)
	}
	if got := pdf("&dept=" + dB); len(got) != 1 {
		t.Errorf("PDF nur B: %+v", got)
	}
}
