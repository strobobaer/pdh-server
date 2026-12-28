//go:build integration

package web

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestShiftPDFRightsIntegration(t *testing.T) {
	e := newATEnv(t)
	dA, dB := e.dept("SpA"), e.dept("SpB")
	role := "spdf" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, role)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })

	person := func(name, last, dept string) string {
		uid := e.user(name, role, false)
		e.exec(`UPDATE users SET first_name = 'Vor', last_name = $2, department_id = NULLIF($3, '')::uuid WHERE id = $1::uuid`, uid, last+e.sfx, dept)
		return uid
	}
	viewerA := person("spv", "Seher", dA)
	a := person("spa", "Ștefan", dA)
	b := person("spb", "Beta", dB)
	none := person("spn", "Ohnedept", "")
	all := person("spall", "Ueberall", dB)
	idle := person("spidle", "Niemals", dA)

	modelID := e.id(`INSERT INTO shift_models (name) VALUES ($1) RETURNING id::text`, "M"+e.sfx)
	shift := e.id(`INSERT INTO shift_definitions (model_id, name, short_name, start_time, end_time) VALUES ($1::uuid, 'Frühschicht', 'F', '06:00', '14:00') RETURNING id::text`, modelID)
	plan := func(name, status string) string {
		return e.id(`INSERT INTO shift_plans (model_id, name, start_date, end_date, status, created_by)
			VALUES ($1::uuid, $2, '2026-12-14', '2026-12-31', $3, $4::uuid) RETURNING id::text`, modelID, name+e.sfx, status, all)
	}
	pub, draft, planB := plan("Pub", "published"), plan("Entwurf", "draft"), plan("NurB", "published")
	assign := func(uid, day, planID string) {
		e.exec(`INSERT INTO shift_assignments (user_id, shift_id, date, plan_id, created_by) VALUES ($1::uuid, $2::uuid, $3::date, $4::uuid, $5::uuid)`, uid, shift, day, planID, all)
	}
	assign(viewerA, "2026-12-14", pub)
	assign(a, "2026-12-14", pub)
	assign(a, "2026-12-15", draft)
	assign(b, "2026-12-14", planB)
	assign(none, "2026-12-14", pub)
	for _, uid := range []string{viewerA, a, b} {
		e.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'sick', 'approved', '2026-12-17', '2026-12-17', 1)`, uid)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM absences WHERE user_id = ANY($1::uuid[])`, []string{viewerA, a, b})
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_assignments WHERE shift_id = $1::uuid`, shift)
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_plans WHERE model_id = $1::uuid`, modelID)
		_, _ = e.pool.Exec(bg, `DELETE FROM shift_models WHERE id = $1::uuid`, modelID)
	})
	e.grant(viewerA, "shifts.view", dA, true)
	e.grant(all, "shifts.view", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}

	get := func(uid, query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.PlannerShiftPDF(rec, withUser(httptest.NewRequest("GET", "/planner/pdf?"+query, nil), &users.User{ID: uid, Role: users.Role(role)}))
		return rec
	}
	load := func(uid, query string) *shiftPDFDoc {
		t.Helper()
		r := withUser(httptest.NewRequest("GET", "/planner/pdf?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
		q, ok := shiftPDFParse(r)
		if !ok {
			t.Fatalf("Abfrage %q", query)
		}
		d, err := h.loadShiftPDF(r, q)
		if err != nil {
			t.Fatalf("%q: %v", query, err)
		}
		return d
	}
	// Name (ohne Kennung) → Tag:Schicht-Anfang bzw. Tag:Hinweis der Zeile „Abwesend“
	cells := func(d *shiftPDFDoc) map[string]string {
		byName := map[string][]string{}
		for _, w := range d.Weeks {
			add := func(row shiftPDFRow, away bool) {
				for i, c := range row.Cells {
					for _, p := range c.People {
						if !strings.HasSuffix(p.Name, e.sfx) {
							continue
						}
						code := row.Title[:1]
						if away {
							code = p.Note
						}
						k := strings.TrimSuffix(strings.TrimPrefix(p.Name, "Vor "), e.sfx)
						byName[k] = append(byName[k], w.Days[i].Date.Format("02")+":"+code)
					}
				}
			}
			for _, row := range w.Shifts {
				add(row, false)
			}
			if w.Away != nil {
				add(*w.Away, true)
			}
		}
		out := map[string]string{}
		for k, v := range byName {
			slices.Sort(v)
			out[k] = strings.Join(v, " ")
		}
		return out
	}
	check := func(name string, got, want map[string]string) {
		t.Helper()
		same := len(got) == len(want)
		for k, v := range want {
			same = same && got[k] == v
		}
		if !same {
			t.Errorf("%s: %v, erwartet %v", name, got, want)
		}
	}

	q := "from=2026-12-16&model=" + modelID
	// Format im Druckfenster: „A4 hoch“ neben A4 und A3; ohne Angabe gilt das Dokument (quer)
	for format, want := range map[string]string{"a4p": "210x297", "a4": "297x210", "a3": "420x297", "": "297x210"} {
		rec := get(viewerA, q+"&format="+format)
		if sizes := pdfPageSizes(t, rec.Body.Bytes()); rec.Code != 200 || len(sizes) == 0 || sizes[0] != want {
			t.Errorf("Format %q: %d %v, erwartet %s", format, rec.Code, sizes, want)
		}
	}
	// Recht nur in Abteilung A: nur A, Entwurf nicht; der Grund heißt für alle „abwesend“
	check("Abteilung A", cells(load(viewerA, q)), map[string]string{"Seher": "14:F 17:abwesend", "Ștefan": "14:F 17:abwesend"})
	// Recht überall: auch B und Personen ohne Abteilung
	check("überall", cells(load(all, q)), map[string]string{"Seher": "14:F 17:abwesend", "Ștefan": "14:F 17:abwesend", "Beta": "14:F 17:abwesend", "Ohnedept": "14:F"})

	for query, want := range map[string]int{
		q: 200, q + "&dept=" + dA: 200, q + "&dept=" + dB: 403,
		q + "&dept=00000000-0000-0000-0000-000000000001": 404,
		q + "&dept=x": 400, "span=99": 400, "format=a5": 400, "from=gestern": 400,
		q + "&plan=" + planB: 404, q + "&plan=" + draft: 404, q + "&plan=" + pub + "&span=month&format=a3": 200,
	} {
		if rec := get(viewerA, query); rec.Code != want {
			t.Errorf("%q: %d, erwartet %d (%s)", query, rec.Code, want, rec.Body.String()[:min(80, rec.Body.Len())])
		}
	}
	if rec := get(idle, q); rec.Code != 403 {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	rec := get(viewerA, q)
	if rec.Header().Get("Content-Type") != "application/pdf" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("Kopfzeilen: %v", rec.Header())
	}
	// Filter Abteilung: Kopfzeile nennt sie, niemand aus anderen Abteilungen
	if d := load(all, q+"&dept="+dB); len(d.Title) != 1 || d.Title[0] != "SpB"+e.sfx {
		t.Errorf("Abteilungsfilter: %v", d.Title)
	} else {
		check("nur B", cells(d), map[string]string{"Beta": "14:F 17:abwesend"})
	}
	// Schichtplan: nur die dort Eingeteilten in den Schichten (Abwesende bleiben)
	if got := cells(load(all, q+"&plan="+planB)); got["Beta"] != "14:F 17:abwesend" || got["Ștefan"] != "17:abwesend" || got["Ohnedept"] != "" {
		t.Errorf("Planfilter: %v", got)
	}
	// auch „Abwesenheitsgrund aller sehen“ ändert den Ausdruck nicht
	e.grant(all, "absences.view_all", "", true)
	e.warm()
	check("mit Grund-Recht", cells(load(all, q+"&dept="+dB)), map[string]string{"Beta": "14:F 17:abwesend"})
	// Verantwortliche: nur sichtbare Personen, dazu Freitext; die Wahl wird je Abteilung gemerkt
	d := load(viewerA, q+"&dept="+dA+"&respsel=1&resp="+a+"&resp="+b+"&resp_text=Elektro+Huber")
	if got := strings.Join(d.Responsible, "|"); got != "Vor Ștefan"+e.sfx+"|Elektro Huber" {
		t.Errorf("Verantwortliche: %q", got)
	}
	if got := strings.Join(load(viewerA, q+"&dept="+dA).Responsible, "|"); got != "Vor Ștefan"+e.sfx+"|Elektro Huber" {
		t.Errorf("gemerkt: %q", got)
	}
	pd := PlannerData{DeptIDs: []string{dA}}
	h.shiftPDFResponsible(withUser(httptest.NewRequest("GET", "/planner", nil), &users.User{ID: viewerA, Role: users.Role(role)}), &pd)
	if !pd.PDF.Resp[a] || pd.PDF.Resp[b] || pd.PDF.RespText != "Elektro Huber" {
		t.Errorf("Vorbelegung: %v %q", pd.PDF.Resp, pd.PDF.RespText)
	}
	if got := load(viewerA, q+"&dept="+dA+"&respsel=1").Responsible; len(got) != 0 || len(load(viewerA, q+"&dept="+dA).Responsible) != 0 {
		t.Errorf("abgewählt: %v", got)
	}
	e.exec(`DELETE FROM app_settings WHERE key LIKE 'user:' || $1 || ':%'`, viewerA)
	// Planende sehen Entwürfe
	e.grant(all, "shifts.edit", "", true)
	e.warm()
	d = load(all, q+"&dept="+dA)
	if !d.HasDraft || cells(d)["Ștefan"] != "14:F 15:F 17:abwesend" {
		t.Errorf("Entwurf für Planende: %v", cells(d))
	}
	// Inhalt des PDF (ohne pdftotext wird ab hier übersprungen)
	text := strings.Join(shiftPDFPages(t, rec.Body.Bytes()), "")
	if !strings.Contains(text, "Vor Ștefan") || strings.Contains(text, "Vor Beta") || strings.Contains(text, "Ohnedept") || strings.Contains(text, "Krank") {
		t.Errorf("PDF-Inhalt:\n%s", text)
	}
}
