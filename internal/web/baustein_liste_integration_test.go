//go:build integration

// Baustein Liste (0.82.96): Lagerbewegungen und Zeitbuchungen – Abteilung in der Abfrage,
// freier Zeitraum, Export entspricht dem Filter, vergessene Arbeit vom Terminal.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BausteinListe ./internal/web/
package web

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/core/infrastructure"
	"pdh/internal/modules/timetracking"
)

func csvRows(t *testing.T, body string) [][]string {
	t.Helper()
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\xEF\xBB\xBF")))
	r.Comma = ';'
	recs, err := r.ReadAll()
	if err != nil {
		t.Fatalf("CSV: %v\n%s", err, body)
	}
	return recs[1:] // ohne Kopfzeile
}

func TestBausteinListeMovementsScope(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("BLA"), e.dept("BLB")
	infraA, infraB := e.infra("BL-A ", deptA, ""), e.infra("BL-B ", deptB, "")
	subA := e.infra("BL-A1 ", "", infraA) // erbt Abteilung A
	role := "bltest" + e.sfx
	other := e.user("blot", role, false)
	lead := e.user("blle", role, false) // Lager ansehen nur in A
	e.grant(lead, "inventory.view", deptA, true)
	boss := e.user("blbo", role, false) // Lager ansehen überall
	e.grant(boss, "inventory.view", "", true)
	nobody := e.user("blno", role, false)
	e.warm()
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('BL-'||$1::text, 'Lager 6205', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, other)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal BL'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, other)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM stock_movements WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	move := func(by, typ, infra, ago string) string {
		return e.id(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, reference, created_by, created_at)
			VALUES ($1::uuid, $2::stock_movement_type, 1, 5, 4, $3::uuid, NULLIF($4,'')::uuid, 'BL-Test', $5::uuid, NOW() - $6::interval) RETURNING id::text`,
			part, typ, node, infra, by, ago)
	}
	mA := move(other, "out", infraA, "1 hour")
	mSub := move(other, "out", subA, "2 hours")
	mB := move(other, "out", infraB, "3 hours")
	mFree := move(other, "in", "", "4 hours") // Zugang ohne Anlage und ohne Vorgang
	mOwn := move(lead, "in", "", "5 hours")   // eigene Buchung ohne Anlage
	mOld := move(other, "out", infraA, "40 days")

	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	load := func(uid, query string) []string {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, "/inventory/movements?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
		f := movesFilterFrom(req.URL.Query(), h.infraTreeViews(e.ctx))
		if err := h.movesScope(req, &f); err != nil {
			t.Fatal(err)
		}
		f.part = part // nur dieses Testteil
		rows, err := h.loadMovements(e.ctx, f, 100, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		sort.Strings(ids)
		return ids
	}
	set := func(ids ...string) []string { sort.Strings(ids); return ids }
	eq := func(name string, got, want []string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: %v, erwartet %v", name, got, want)
		}
	}
	eq("Abteilung A: Anlage A, Unteranlage, eigene", load(lead, ""), set(mA, mSub, mOwn))
	eq("überall: alle im Zeitraum", load(boss, ""), set(mA, mSub, mB, mFree, mOwn))
	eq("Reiter Zugang", load(boss, "art=in"), set(mFree, mOwn))
	eq("Anlage A mit Unteranlagen", load(boss, "anlage="+infraA), set(mA, mSub))
	eq("ohne Vorgang", load(boss, "vorgang=none"), set(mA, mSub, mB, mFree, mOwn))
	eq("freier Zeitraum", load(boss, "von="+e.id(`SELECT (NOW() - interval '41 days')::date::text`)), set(mA, mSub, mB, mFree, mOwn, mOld))
	eq("ungültige Kennungen fallen weg", load(lead, "anlage=x&lagerort=%27"), set(mA, mSub, mOwn))

	// Export = gefilterte Liste (die Seite rechnet Filter und Abteilung selbst)
	req := withUser(httptest.NewRequest(http.MethodGet, "/inventory/movements?export=csv&teil="+part, nil), &users.User{ID: lead, Role: users.Role(role)})
	rec := httptest.NewRecorder()
	h.InventoryMovementsPage(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("Export: HTTP %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if n := len(csvRows(t, rec.Body.String())); n != 3 {
		t.Errorf("Export der Abteilung A: %d Zeilen, erwartet 3", n)
	}
	rec = httptest.NewRecorder()
	h.InventoryMovementsPage(rec, withUser(httptest.NewRequest(http.MethodGet, "/inventory/movements", nil), &users.User{ID: nobody, Role: users.Role(role)}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("ohne Lager ansehen: HTTP %d", rec.Code)
	}
}

func TestBausteinListeTimeScope(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("BTA"), e.dept("BTB")
	infraA, infraB := e.infra("BT-A ", deptA, ""), e.infra("BT-B ", deptB, "")
	role := "bttest" + e.sfx
	ownerA, ownerB := e.user("btoa", role, false), e.user("btob", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerA, deptA)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerB, deptB)
	lead := e.user("btle", role, false)
	e.grant(lead, "timetracking.view_all", deptA, true)
	boss := e.user("btbo", role, false)
	e.grant(boss, "timetracking.view_all", "", true)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		ids := []string{ownerA, ownerB, lead, boss}
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = ANY($1::uuid[])`, ids)
	})
	entry := func(owner, infra, ago string, running, pending bool) string {
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind, pending)
			VALUES ($1::uuid, 'production', gen_random_uuid(), 'BT', NOW() - $3::interval,
			        CASE WHEN $4 THEN NULL ELSE NOW() - $3::interval + interval '30 minutes' END, CASE WHEN $4 THEN NULL ELSE 30 END,
			        NULLIF($2,'')::uuid, CASE WHEN $2 = '' THEN 'other' ELSE 'plant' END, $5) RETURNING id::text`, owner, infra, ago, running, pending)
	}
	onA := entry(ownerB, infraA, "1 hour", false, false) // Abteilung über die Anlage, nicht die Person
	onB := entry(ownerA, infraB, "1 hour", false, false)
	freeA := entry(ownerA, "", "2 hours", false, true) // ohne Anlage: Person in A; unbestätigt
	freeB := entry(ownerB, "", "2 hours", false, false)
	runB := entry(ownerB, infraB, "80 hours", true, false) // läuft seit drei Tagen (vor dem Zeitraum)
	oldA := entry(ownerB, infraA, "20 days", false, false)
	// vergessene Arbeit vom Terminal (Person in A, ohne Anlage)
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, forgotten)
		VALUES ($1::uuid, 'plant', gen_random_uuid(), 'BT vergessen', NOW() - interval '3 hours', NOW() - interval '3 hours', true)`, ownerA)

	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		time: timetracking.NewService(timetracking.NewRepository(e.pool))}
	ours := map[string]bool{onA: true, onB: true, freeA: true, freeB: true, runB: true, oldA: true}
	filter := func(uid, query string) timeFilter {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
		f := timeFilterFrom(req.URL.Query(), h.infraTreeViews(e.ctx))
		if err := h.timeScope(req, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	load := func(uid, query string) []string {
		t.Helper()
		rows, err := h.loadTimeList(e.ctx, filter(uid, query), 2000)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			if ours[r.e.ID] {
				ids = append(ids, r.e.ID)
			}
		}
		sort.Strings(ids)
		return ids
	}
	set := func(ids ...string) []string { sort.Strings(ids); return ids }
	eq := func(name string, got, want []string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: %v, erwartet %v", name, got, want)
		}
	}
	// fester Zeitraum der letzten zwei Tage (ein Lauf kurz nach Mitternacht hätte „heute“ zu knapp)
	twoDays := "von=" + e.id(`SELECT (NOW() - interval '2 days')::date::text`) + "&bis=" + e.id(`SELECT NOW()::date::text`)
	eq("Leitung A: Anlage in A und Person in A ohne Anlage", load(lead, twoDays), set(onA, freeA))
	eq("überall", load(boss, twoDays), set(onA, onB, freeA, freeB))
	eq("eigene ohne Recht", load(ownerA, twoDays), set(onB, freeA))
	eq("Läuft gilt ohne Zeitraum", load(boss, "tab=laeuft"), set(runB))
	eq("Unbestätigt", load(boss, twoDays+"&tab=unbestaetigt"), set(freeA))
	eq("Abteilung B (streng)", load(boss, twoDays+"&abteilung="+deptB), set(onB, freeB))
	eq("Anlage A", load(boss, twoDays+"&anlage="+infraA), set(onA))
	eq("Ziel Sonstiges", load(boss, twoDays+"&ziel=other"), set(freeA, freeB))
	eq("Person per alter Adresse ?user=", load(boss, twoDays+"&user="+ownerB), set(onA, freeB))
	wide := "von=" + e.id(`SELECT (NOW() - interval '30 days')::date::text`) + "&bis=" + e.id(`SELECT NOW()::date::text`)
	eq("freier Zeitraum", load(lead, wide), set(onA, freeA, oldA))

	// vergessene Arbeit: Leitung A sieht sie (Person in A), Person B nicht
	f := filter(lead, twoDays+"&tab=vergessen")
	fg, err := h.loadTimeForgotten(e.ctx, f, 50)
	if err != nil || len(fg) != 1 || fg[0].Title != "BT vergessen" {
		t.Errorf("vergessene Arbeit für Leitung A: %+v %v", fg, err)
	}
	if _, _, _, n := h.timeTabCounts(e.ctx, f); n != 1 {
		t.Errorf("Reiter Vergessen zählt %d", n)
	}
	if fg, _ := h.loadTimeForgotten(e.ctx, filter(ownerB, twoDays), 50); len(fg) != 0 {
		t.Errorf("fremde vergessene Arbeit sichtbar: %+v", fg)
	}

	// Export = gefilterte Liste
	rec := httptest.NewRecorder()
	h.TimeTracking(rec, withUser(httptest.NewRequest(http.MethodGet, "/time?export=csv&"+twoDays, nil), &users.User{ID: lead, Role: users.Role(role)}))
	if rec.Code != http.StatusOK {
		t.Fatalf("Export: HTTP %d", rec.Code)
	}
	n := 0
	for _, row := range csvRows(t, rec.Body.String()) {
		if strings.Contains(row[6], "BT") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("Export Leitung A: %d Testzeilen, erwartet 2\n%s", n, rec.Body.String())
	}
}
