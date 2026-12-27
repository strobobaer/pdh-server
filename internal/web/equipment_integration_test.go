//go:build integration

// Bereich „Betriebsmittel“ (0.82.458): Sicht und Abteilungsgrenze der beiden Seiten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Equipment ./internal/web/
package web

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
)

type eqEnv struct {
	*srEnv
}

func newEQEnv(t *testing.T) *eqEnv { return &eqEnv{srEnv: newSREnv(t)} }

// asset: Anlage des Typs typ; dept "" = geerbt bzw. ohne Abteilung. Der Name bekommt den Testzusatz.
func (e *eqEnv) asset(name, typ, parent, dept string) (id, full string) {
	e.t.Helper()
	full = name + e.sfx
	id = e.id(`INSERT INTO infrastructure (name, type, parent_id, department_id)
		VALUES ($1, $2::infra_type, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`, full, typ, parent, dept)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM asset_links WHERE from_id = $1::uuid OR to_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, id)
	})
	return id, full
}

// duty: Prüfpflicht; dueIn = Tage bis zur Frist, nil = ohne Termin.
func (e *eqEnv) duty(infra, kind, title string, dueIn any) string {
	e.t.Helper()
	full := title + e.sfx
	e.exec(`INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due)
		VALUES ($1::uuid, $2, $3, $4::date + $5::int)`, infra, kind, full, listToday().Format("2006-01-02"), dueIn)
	return full
}

func (e *eqEnv) page(uid, url string) (int, string) {
	e.t.Helper()
	path, _, _ := strings.Cut(url, "?")
	h := e.h.EquipmentWeb
	if path == equipmentDeadlinesURL {
		h = e.h.EquipmentDeadlinesWeb
	}
	w := e.serve(path, h, e.req("GET", url, uid, nil))
	return w.Code, w.Body.String()
}

func (e *eqEnv) wants(uid, url string, has, lacks []string) string {
	e.t.Helper()
	code, body := e.page(uid, url)
	if code != http.StatusOK {
		e.t.Fatalf("%s: %d %s", url, code, body)
	}
	for _, s := range has {
		if !strings.Contains(body, s) {
			e.t.Errorf("%s: %q fehlt", url, s)
		}
	}
	for _, s := range lacks {
		if strings.Contains(body, s) {
			e.t.Errorf("%s: %q steht da", url, s)
		}
	}
	return body
}

func TestEquipmentPageSight(t *testing.T) {
	e := newEQEnv(t)
	hall, hallName := e.asset("EQ-Halle ", "building", "", e.dA)
	car, carName := e.asset("EQ-Stapler ", "vehicle", hall, "")
	hose, hoseName := e.asset("EQ-Schlauch ", "hose", hall, "")
	_, gateName := e.asset("EQ-Tor ", "building_part", hall, "")
	_, machineName := e.asset("EQ-Presse ", "plant", hall, "")
	otherHall, otherHallName := e.asset("EQ-Fremdhalle ", "building", "", e.dB)
	_, otherCarName := e.asset("EQ-Fremdwagen ", "vehicle", otherHall, "")
	// Gerät in A, dessen Standort und übergeordnete Anlage in B liegen: nirgends deren Name
	trailer, trailerName := e.asset("EQ-Anhaenger ", "trailer", otherHall, e.dA)
	e.exec(`INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role) VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'located_at')`, trailer, otherHall)
	gone, goneName := e.asset("EQ-Alt ", "vehicle", hall, "")
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, gone)
	bau, bauName := e.asset("EQ-Neubau ", "vehicle", hall, "")
	by := e.user("eqbau", e.role, false)
	proj := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "EQBau "+e.sfx, by)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, bau)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	e.duty(car, "inspection", "EQ-UVV ", -1)
	e.duty(hose, "replacement", "EQ-Wechsel ", 40)

	onlyA := e.newFrameUser("eqa", "equipment.view@"+e.dA, "infrastructure.view", "bereich.betriebsmittel")
	none := e.newFrameUser("eqn", "infrastructure.view", "bereich.betriebsmittel")
	noInfra := e.newFrameUser("eqi", "equipment.view", "bereich.betriebsmittel")
	e.warm()
	e.inRepoRoot()

	body := e.wants(onlyA, equipmentURL,
		[]string{carName, hoseName, gateName, trailerName, hallName, `data-wa-brief="/infrastructure/` + car + `/brief"`,
			`data-wa-detail="/infrastructure/` + car + `"`, "Fuhrpark", "Druckluft, Hydraulik, Schläuche", "Gebäude", "Neues Gerät"},
		[]string{machineName, otherCarName, otherHallName, goneName, bauName})
	if !strings.Contains(body, listToday().AddDate(0, 0, -1).Format("02.01.2006")) {
		t.Error("nächste Frist fehlt")
	}
	e.wants(onlyA, equipmentURL+"?zweig=pressure", []string{`data-wa-row="` + hose + `"`},
		[]string{`data-wa-row="` + car + `"`, `data-wa-row="` + hall + `"`})
	e.wants(onlyA, equipmentURL+"?zweig=quatsch", []string{`data-wa-row="` + hose + `"`, `data-wa-row="` + car + `"`, `data-wa-row="` + hall + `"`}, nil)
	if code, _ := e.page(none, equipmentURL); code != http.StatusForbidden {
		t.Errorf("ohne equipment.view: %d", code)
	}
	for _, u := range []string{equipmentURL, equipmentDeadlinesURL} {
		if code, _ := e.page(noInfra, u); code != http.StatusForbidden {
			t.Errorf("%s ohne infrastructure.view: %d", u, code)
		}
	}
}

func TestEquipmentDeadlines(t *testing.T) {
	e := newEQEnv(t)
	hall, _ := e.asset("EQ-Halle ", "building", "", e.dA)
	sub, _ := e.asset("EQ-Linie ", "line", hall, "")
	press, pressName := e.asset("EQ-Presse ", "plant", sub, "")
	lot, _ := e.asset("EQ-Hof ", "building", "", e.dA)
	car, carName := e.asset("EQ-Stapler ", "vehicle", lot, "")
	e.exec(`INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role) VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'located_at')`, car, sub)
	foreign, foreignName := e.asset("EQ-Fremd ", "plant", "", e.dB)
	gone, _ := e.asset("EQ-Alt ", "plant", hall, "")
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, gone)

	late := e.duty(press, "inspection", "EQ-Spaet ", -1)
	today := e.duty(hall, "inspection", "EQ-Heute ", 0)
	soon := e.duty(car, "replacement", "EQ-Bald ", 20)
	far := e.duty(lot, "inspection", "EQ-Fern ", 200)
	open := e.duty(hall, "risk_assessment", "EQ-Offen ", nil)
	cyber := e.duty(press, "cybersecurity", "EQ-Cyber ", 5)
	old := e.duty(hall, "specification", "EQ-Ersetzt ", -5)
	e.exec(`UPDATE infra_obligations SET status = 'superseded' WHERE title = $1`, old)
	alien := e.duty(foreign, "inspection", "EQ-Geheim ", -9)
	dead := e.duty(gone, "inspection", "EQ-Still ", -9)

	onlyA := e.newFrameUser("eqda", "equipment.view@"+e.dA, "infrastructure.view", "bereich.betriebsmittel")
	cy := e.newFrameUser("eqdc", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.cyber", "bereich.betriebsmittel")
	none := e.newFrameUser("eqdn", "infrastructure.view", "bereich.betriebsmittel")
	e.warm()
	e.inRepoRoot()

	base := equipmentDeadlinesURL
	body := e.wants(onlyA, base,
		[]string{late, today, soon, far, open, pressName, carName, `/infrastructure/` + press + `?tab=checks`},
		[]string{cyber, old, alien, dead, foreignName, `value="` + foreign + `"`, `value="` + e.dB + `"`})
	order := []string{late, today, soon, far, open} // nach Fälligkeit, ohne Datum zuletzt
	for i := 1; i < len(order); i++ {
		if strings.Index(body, order[i-1]) > strings.Index(body, order[i]) {
			t.Errorf("Reihenfolge: %q vor %q erwartet", order[i-1], order[i])
		}
	}
	e.wants(cy, base, []string{cyber}, nil)
	// Standort: Halle mit Unteranlagen und den Geräten, deren Standort darauf liegt
	e.wants(onlyA, base+"?standort="+hall, []string{late, today, soon, open}, []string{far})
	e.wants(onlyA, base+"?standort="+foreign, []string{"Keine Prüffristen mit diesem Filter."}, []string{late, alien, foreignName})
	e.wants(onlyA, base+"?standort=quatsch", nil, []string{late})
	e.wants(onlyA, base+"?abteilung="+e.dB, nil, []string{late, alien})
	e.wants(onlyA, base+"?abteilung=quatsch", nil, []string{late})
	e.wants(onlyA, base+"?abteilung="+e.dA, []string{late, soon}, []string{alien})
	e.wants(onlyA, base+"?faellig=ueberfaellig", []string{late}, []string{today, soon, far, open})
	e.wants(onlyA, base+"?faellig=30", []string{late, today, soon}, []string{far, open})
	e.wants(onlyA, base+"?zweig=fleet", []string{soon}, []string{late, far})
	e.wants(onlyA, base+"?zweig=machines", []string{late}, []string{soon, far})
	e.wants(onlyA, base+"?art=replacement", []string{soon}, []string{late})
	e.wants(onlyA, base+"?zweig=quatsch&art=quatsch&faellig=quatsch", []string{late, far, open}, nil)
	csv := e.wants(onlyA, base+"?export=csv", []string{late, today, soon, far, open, pressName}, []string{cyber, old, alien, dead, foreignName})
	if n := strings.Count(strings.TrimSpace(csv), "\n"); n < 5 {
		t.Errorf("CSV: %d Zeilen", n)
	}
	e.wants(onlyA, base+"?export=csv&faellig=ueberfaellig", []string{late}, []string{today, soon})
	if code, _ := e.page(none, base); code != http.StatusForbidden {
		t.Errorf("ohne equipment.view: %d", code)
	}
}

// Migration 531: wer das Vorbild hat, bekommt das neue Recht in derselben Abteilung; ein Einzelverbot
// gilt weiter; ein zweiter Lauf gibt Entzogenes nicht zurück. Alles in einer zurückgerollten Transaktion.
func TestEquipmentRightsMigration(t *testing.T) {
	e := newATEnv(t)
	sqlText, err := os.ReadFile("../../migrations/531_equipment_area.up.sql")
	e.must(err)
	dept := e.dept("EQM")
	deny := e.user("eqdeny", "viewer", false)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	run := func(q string, args ...any) {
		t.Helper()
		_, err := tx.Exec(e.ctx, q, args...)
		e.must(err)
	}
	run(`DELETE FROM permissions WHERE key IN ('bereich.betriebsmittel', 'equipment.view', 'equipment.admin')`)
	role := "eq-mig" + e.sfx
	run(`INSERT INTO roles (key, label, level) VALUES ($1, 'EQ', 1)`, role)
	run(`INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, $2::uuid FROM roles r, permissions p
		 WHERE r.key = $1 AND p.key IN ('bereich.anlagen', 'infrastructure.view', 'infrastructure.admin')`, role, dept)
	run(`INSERT INTO user_permissions (user_id, permission_id, granted)
		SELECT $1::uuid, id, false FROM permissions WHERE key = 'infrastructure.view'`, deny)
	run(string(sqlText))
	count := func(q string, args ...any) (n int) {
		t.Helper()
		e.must(tx.QueryRow(e.ctx, q, args...).Scan(&n))
		return
	}
	got := `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
		WHERE r.key = $1 AND rp.department_id = $2::uuid AND p.key IN ('bereich.betriebsmittel', 'equipment.view', 'equipment.admin')`
	if n := count(got, role, dept); n != 3 {
		t.Errorf("Rolle: %d Rechte statt 3", n)
	}
	if n := count(`SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		WHERE up.user_id = $1::uuid AND p.key = 'equipment.view' AND NOT up.granted`, deny); n != 1 {
		t.Errorf("Einzelverbot nicht übernommen (%d)", n)
	}
	run(`DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'equipment.view')`)
	run(string(sqlText))
	if n := count(got, role, dept); n != 2 {
		t.Errorf("zweiter Lauf: %d Rechte statt 2", n)
	}
}
