//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Schichtplan: freie Einträge (externe Firmen) mit Abteilungsrechten, Mindestbesetzung, Kopieren,
// und die Nummern der Bereitschaft (Mobil, Festnetz) im Namensfeld.
func TestPlannerExternalsIntegration(t *testing.T) {
	e := newATEnv(t)
	dA, dB := e.dept("ExA"), e.dept("ExB")
	role := "pex" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, role)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	person := func(name, last, dept, phone string) string {
		uid := e.user(name, role, false)
		e.exec(`UPDATE users SET first_name = 'Vor', last_name = $2, department_id = $3::uuid, phone_mobile = $4 WHERE id = $1::uuid`, uid, last+e.sfx, dept, phone)
		return uid
	}
	planA := person("pexa", "Planer", dA, "")
	boss := person("pexb", "Chef", dB, "")
	onCall := person("pexc", "Wache", dA, "0170 111222")
	e.exec(`UPDATE users SET phone = '', phone_internal = '45' WHERE id = $1::uuid`, onCall)

	modelID := e.id(`INSERT INTO shift_models (name) VALUES ($1) RETURNING id::text`, "EM"+e.sfx)
	shift := e.id(`INSERT INTO shift_definitions (model_id, name, short_name, start_time, end_time, min_staff) VALUES ($1::uuid, 'Frühschicht', 'F', '06:00', '14:00', 2) RETURNING id::text`, modelID)
	duty := e.id(`INSERT INTO duty_types (name, short_name, kind, show_phone) VALUES ($1, 'RB', 'standby', true) RETURNING id::text`, "Ruf"+e.sfx)
	e.exec(`INSERT INTO shift_assignments (user_id, shift_id, date, created_by) VALUES ($1::uuid, $2::uuid, '2026-12-14', $3::uuid)`, onCall, shift, boss)
	e.exec(`INSERT INTO duty_assignments (duty_type_id, user_id, date, created_by) VALUES ($1::uuid, $2::uuid, '2026-12-14', $3::uuid)`, duty, onCall, boss)
	slug := "pex" + e.sfx
	e.exec(`INSERT INTO leitstaende (slug, name, active) VALUES ($1, $1, true)`, slug)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM leitstaende WHERE slug = $1`, slug)
		_, _ = e.pool.Exec(bg, `DELETE FROM plan_externals WHERE shift_id = $1::uuid OR duty_type_id = $2::uuid`, shift, duty)
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_assignments WHERE shift_id = $1::uuid`, shift)
		_, _ = e.pool.Exec(bg, `DELETE FROM duty_assignments WHERE duty_type_id = $1::uuid`, duty)
		_, _ = e.pool.Exec(bg, `DELETE FROM duty_types WHERE id = $1::uuid`, duty)
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_models WHERE id = $1::uuid`, modelID)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key LIKE 'user:' || $1 || ':%'`, planA)
	})
	e.grant(planA, "shifts.view", dA, true)
	e.grant(planA, "shifts.edit", dA, true)
	e.grant(boss, "shifts.view", "", true)
	e.grant(boss, "shifts.edit", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}

	user := func(uid string) *users.User { return &users.User{ID: uid, Role: users.Role(role)} }
	post := func(fn http.HandlerFunc, uid string, body map[string]any) int {
		t.Helper()
		b, err := json.Marshal(body)
		e.must(err)
		rec := httptest.NewRecorder()
		fn(rec, withUser(httptest.NewRequest("POST", "/planner/externals", strings.NewReader(string(b))), user(uid)))
		return rec.Code
	}
	add := func(uid, kind, row, name, phone, dept string) int {
		landline := ""
		if name == "Notdienst Süd" {
			landline = "0821 700-12"
		}
		return post(h.PlannerExternalSaveWeb, uid, map[string]any{"date": "2026-12-14", "kind": kind, "row_id": row, "name": name, "phone": phone, "landline": landline, "department_id": dept})
	}
	for _, c := range []struct {
		label     string
		got, want int
	}{
		{"eigene Abteilung", add(planA, "shift", shift, "Firma <script>alert(1)</script>", "0821 1", dA), 200},
		{"fremde Abteilung", add(planA, "shift", shift, "Fremd", "", dB), 403},
		{"für alle ohne Recht überall", add(planA, "shift", shift, "Alle", "", ""), 403},
		{"ohne Namen", add(planA, "shift", shift, "  ", "", dA), 400},
		{"unbekannte Zeile", add(planA, "shift", duty, "X", "", dA), 400},
		{"für alle", add(boss, "duty", duty, "Notdienst Süd", "0800 999", ""), 200},
		{"Abteilung B", add(boss, "shift", shift, "Nur B", "", dB), 200},
		{"ohne Planrecht", add(onCall, "shift", shift, "X", "", dA), 403},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, erwartet %d", c.label, c.got, c.want)
		}
	}

	load := func(uid, query string) PlannerData {
		r := withUser(httptest.NewRequest("GET", "/planner?week=2026-12-14&model="+modelID+query, nil), user(uid))
		d := PlannerData{PDF: h.shiftPDFChoicesFor(r), CanPlan: h.canShiftPlan(r)}
		h.plannerDeptScope(r, &d)
		h.fillShiftWeek(r, &d)
		h.plannerExternalChoices(r, &d)
		return d
	}
	ext := func(d PlannerData) string {
		var out []string
		for _, x := range d.Externals {
			out = append(out, x.Name)
		}
		slices.Sort(out)
		return strings.Join(out, "|")
	}
	cellOf := func(d PlannerData) plannerCell {
		for _, r := range d.Rows {
			if r.Shift.ID == shift {
				return r.Cells[0]
			}
		}
		t.Fatal("Schicht fehlt")
		return plannerCell{}
	}
	d := load(planA, "")
	const mine = "Firma <script>alert(1)</script>|Notdienst Süd"
	if got := ext(d); got != mine {
		t.Errorf("sichtbar für A: %q", got)
	}
	// zählt zur Mindestbesetzung (1 Person + 1 extern = 2)
	if c := cellOf(d); len(c.People) != 2 || c.Under {
		t.Errorf("Mindestbesetzung: %+v", c)
	}
	// Nummern der Bereitschaft stehen im Feld: Mobil und Festnetz mit Durchwahl
	numbers := func(d PlannerData) string {
		var out []string
		for _, row := range d.DutyRows {
			if row.Type.ID != duty {
				continue
			}
			for _, p := range row.Cells[0].People {
				out = append(out, p.Mobile+"/"+p.Landline)
			}
		}
		slices.Sort(out)
		return strings.Join(out, "|")
	}
	company := h.company(context.Background()).Phone
	wantNumbers := "0170 111222/" + contactPhone("", "45", company) + "|0800 999/0821 700-12"
	if got := numbers(d); got != wantNumbers {
		t.Errorf("Nummern: %q, erwartet %q", got, wantNumbers)
	}
	// ohne „Telefon anzeigen“ keine Nummern der Mitarbeiter
	e.exec(`UPDATE duty_types SET show_phone = false WHERE id = $1::uuid`, duty)
	if got := numbers(load(planA, "")); got != "/|0800 999/0821 700-12" {
		t.Errorf("ohne Telefon-Haken: %q", got)
	}
	e.exec(`UPDATE duty_types SET show_phone = true WHERE id = $1::uuid`, duty)

	if len(d.ExtKnown) == 0 || d.ExtAll || len(d.ExtDepts) != 1 {
		t.Errorf("Auswahl: %v %v %v", d.ExtKnown, d.ExtAll, d.ExtDepts)
	}
	// Gruppenfilter löscht und versteckt die freien Einträge nicht
	group := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "EG"+e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, group) })
	if got := ext(load(planA, "&group="+group)); got != mine {
		t.Errorf("mit Gruppenfilter: %q", got)
	}
	d.Tab = "shifts"
	d.CanPlan = true
	html := renderPage(t, loadTestTemplates(t), "planner", d)
	for _, want := range []string{`class="pl-chip ext"`, "Extern hinzufügen", "Firma &lt;script&gt;", `class="pl-standby"`, "ti-device-mobile", "0800 999", "0821 700-12", "Abwesend"} {
		if want == "Abwesend" && d.Away == nil {
			continue
		}
		if !strings.Contains(html, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Contains(html, "<script>alert(1)") {
		t.Error("Name ohne Maskierung in der Seite")
	}

	// Leitstand als Gast zeigt die Einträge
	rec := httptest.NewRecorder()
	h.ShiftGridBoardWeb(rec, httptest.NewRequest("GET", "/global/shiftplan?b="+slug+"&week=2026-12-14&model="+modelID, nil))
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, "Notdienst Süd") || !strings.Contains(body, "extern") || strings.Contains(body, "<script>alert(1)") {
		t.Errorf("Leitstand: %d", rec.Code)
	}

	// PDF: Kennzeichen extern, Nummern im Feld
	r := withUser(httptest.NewRequest("GET", "/planner/pdf?from=2026-12-14&model="+modelID, nil), user(planA))
	q, ok := shiftPDFParse(r)
	if !ok {
		t.Fatal("Abfrage")
	}
	doc, err := h.loadShiftPDF(r, q)
	e.must(err)
	if !doc.HasExternal {
		t.Error("PDF: extern fehlt")
	}
	var chips []string
	for _, row := range doc.Weeks[0].Duties {
		if row.Title == "Ruf"+e.sfx {
			if !row.Standby {
				t.Error("PDF: Bereitschaft nicht erkannt")
			}
			for _, c := range row.Cells[0].People {
				chips = append(chips, c.Mobile+"/"+c.Landline)
			}
		}
	}
	slices.Sort(chips)
	if got := strings.Join(chips, "|"); got != wantNumbers {
		t.Errorf("PDF-Nummern: %q", got)
	}

	// Besetzen des Feldes mit „before“ lässt den freien Eintrag stehen
	count := func(where string) (n int) {
		t.Helper()
		e.must(e.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM plan_externals WHERE `+where, shift).Scan(&n))
		return n
	}
	if code := post(h.PlannerCellWeb, planA, map[string]any{"date": "2026-12-14", "shift_id": shift, "user_ids": []string{}, "before": []string{onCall}}); code != 200 || count("shift_id = $1::uuid") != 2 {
		t.Errorf("Besetzen: %d, %d freie Einträge", code, count("shift_id = $1::uuid"))
	}

	// Ziehen und Entfernen: nur mit Recht für die Abteilung des Eintrags
	id := func(name string) string {
		return e.id(`SELECT id::text FROM plan_externals WHERE name = $1 AND shift_id = $2::uuid AND date = '2026-12-14'`, name, shift)
	}
	if code := post(h.PlannerExternalDeleteWeb, planA, map[string]any{"id": id("Nur B")}); code != 403 {
		t.Errorf("fremden Eintrag löschen: %d", code)
	}
	firm := id("Firma <script>alert(1)</script>")
	if code := post(h.PlannerExternalFillWeb, planA, map[string]any{"id": firm, "to_date": "2026-12-16"}); code != 200 || count("shift_id = $1::uuid AND lower(name) LIKE 'firma%'") != 3 {
		t.Errorf("über Tage ziehen: %d, %d", code, count("shift_id = $1::uuid AND lower(name) LIKE 'firma%'"))
	}
	if code := post(h.PlannerExternalMoveWeb, planA, map[string]any{"id": firm, "to_date": "2026-12-19", "to_row": shift}); code != 200 || count("shift_id = $1::uuid AND date = '2026-12-19'") != 1 {
		t.Errorf("verschieben: %d", code)
	}

	// „Vorwoche übernehmen“ nimmt die eigenen freien Einträge mit, zweimal ohne Doppel
	for range 2 {
		e.must(h.copyExternalsWeek(withUser(httptest.NewRequest("POST", "/planner/shifts/copy-week", nil), user(planA)), modelID, mustDate("2026-12-21")))
	}
	if got := count("shift_id = $1::uuid AND date BETWEEN '2026-12-21' AND '2026-12-27'"); got != 3 {
		t.Errorf("Vorwoche übernehmen: %d Einträge, erwartet 3", got)
	}

	if code := post(h.PlannerExternalDeleteWeb, planA, map[string]any{"id": firm}); code != 200 || count("shift_id = $1::uuid AND date = '2026-12-19'") != 0 {
		t.Errorf("löschen: %d", code)
	}
}
