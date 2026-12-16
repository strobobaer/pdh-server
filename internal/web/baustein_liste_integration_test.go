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
	"pdh/pkg/testdb"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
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
	leadFB := e.user("blfb", role, false) // Lager in A, Störungen nur in B
	e.grant(leadFB, "inventory.view", deptA, true)
	e.grant(leadFB, "faults.view", deptB, true)
	e.warm()
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('BL-'||$1::text, 'Lager 6205', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, other)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal BL'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, other)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	old := func(q string, args ...any) string { // rückdatiert, auch vor das Ur-Siegel
		t.Helper()
		var id string
		if err := testdb.Replica(e.ctx, e.pool, func(tx pgx.Tx) error { return tx.QueryRow(e.ctx, q, args...).Scan(&id) }); err != nil {
			t.Fatal(err)
		}
		return id
	}
	moveT := func(by, typ, infra, ago, transfer string) string {
		return old(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, reference, created_by, created_at, transfer_id)
			VALUES ($1::uuid, $2::stock_movement_type, 1, 5, 4, $3::uuid, NULLIF($4,'')::uuid, 'BL-Test', $5::uuid, NOW() - $6::interval, NULLIF($7,'')::uuid) RETURNING id::text`,
			part, typ, node, infra, by, ago, transfer)
	}
	move := func(by, typ, infra, ago string) string { return moveT(by, typ, infra, ago, "") }
	mA := move(other, "out", infraA, "1 hour")
	mSub := move(other, "out", subA, "2 hours")
	mB := move(other, "out", infraB, "3 hours")
	mFree := move(other, "in", "", "4 hours") // Zugang ohne Anlage und ohne Vorgang
	mOwn := move(lead, "in", "", "5 hours")   // eigene Buchung ohne Anlage
	mOld := move(other, "out", infraA, "40 days")
	// Bewegung an einer Störung der Anlage A, ohne eigene Anlage: Abteilung über den Vorgang
	fault := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('BL-GEHEIM', 'detected'::fault_status, $1::uuid, $2::uuid) RETURNING id::text`, infraA, other)
	mFault := old(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, fault_id, reference, created_by, created_at)
		VALUES ($1::uuid, 'out', 1, 4, 3, $2::uuid, $3::uuid, 'BL-Test', $4::uuid, NOW() - interval '6 hours') RETURNING id::text`, part, node, fault, other)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, fault) })

	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	load := func(uid, query string) []string {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, "/inventory/movements?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
		f := movesFilterFrom(req.URL.Query(), h.infraTreeRaw(e.ctx))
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
	eq("Abteilung A: Anlage A, Unteranlage, Störung in A, eigene", load(lead, ""), set(mA, mSub, mFault, mOwn))
	eq("überall: alle im Zeitraum", load(boss, ""), set(mA, mSub, mB, mFree, mOwn, mFault))
	eq("Reiter Zugang", load(boss, "art=in"), set(mFree, mOwn))
	eq("Anlage A mit Unteranlagen (auch über den Vorgang)", load(boss, "anlage="+infraA), set(mA, mSub, mFault))
	// Umbuchung (0.82.103): beide Seiten unter „Umlagerung“, die Zielseite nicht unter „Zugang“;
	// eine alte einseitige Umlagerung ohne transfer_id bleibt dort
	tr := e.id(`SELECT pdh_uuid_v7()::text`)
	mFrom, mTo, mOldTr := moveT(other, "transfer", "", "50 minutes", tr), moveT(other, "in", "", "50 minutes", tr), move(other, "transfer", "", "55 minutes")
	eq("Reiter Umlagerung", load(boss, "art=transfer"), set(mFrom, mTo, mOldTr))
	eq("Reiter Zugang ohne Umbuchungen", load(boss, "art=in"), set(mFree, mOwn))
	eq("Umlagerung in der Abteilung: nur eigene ohne Anlage", load(lead, "art=transfer"), nil)
	_ = testdb.PurgeStock(e.ctx, e.pool, testdb.Scope{Movements: []string{mFrom, mTo, mOldTr}})
	eq("ohne Vorgang", load(boss, "vorgang=none"), set(mA, mSub, mB, mFree, mOwn))
	eq("Vorgang Störung", load(boss, "vorgang=fault"), set(mFault))
	eq("freier Zeitraum", load(boss, "von="+listToday().AddDate(0, 0, -41).Format("2006-01-02")), set(mA, mSub, mB, mFree, mOwn, mFault, mOld))
	eq("ungültige Kennungen fallen weg", load(lead, "anlage=x&lagerort=%27"), set(mA, mSub, mFault, mOwn))

	// Titel der Störung nur mit Recht für Störungen; die Suche findet ihn sonst auch nicht
	ref := func(uid, query string) (title, url string, hidden bool) {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, "/inventory/movements?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
		f := movesFilterFrom(req.URL.Query(), h.infraTreeRaw(e.ctx))
		e.must(h.movesScope(req, &f))
		f.part = part
		rows, err := h.loadMovements(e.ctx, f, 100, nil, nil)
		e.must(err)
		for _, r := range rows {
			if r.ID == mFault {
				return r.RefTitle, r.RefURL, r.RefHidden
			}
		}
		return "", "", false
	}
	if title, url, hidden := ref(lead, "vorgang=fault"); title != "" || url != "" || !hidden {
		t.Errorf("ohne Störungs-Recht: Titel %q, Verweis %q, verborgen %v", title, url, hidden)
	}
	eq("Suche nach dem Störungstitel ohne Recht", load(lead, "q=GEHEIM"), nil)
	if title, url, hidden := ref(leadFB, "vorgang=fault"); title != "" || url != "" || !hidden {
		t.Errorf("Störungs-Recht nur in B, Störung in A: Titel %q, Verweis %q, verborgen %v", title, url, hidden)
	}
	eq("Suche mit Störungs-Recht nur in B", load(leadFB, "q=GEHEIM"), nil)
	e.grant(lead, "faults.view", "", true)
	e.warm()
	if title, url, _ := ref(lead, "vorgang=fault"); title != "BL-GEHEIM" || url != "/faults/"+fault {
		t.Errorf("mit Störungs-Recht: Titel %q, Verweis %q", title, url)
	}
	eq("Suche nach dem Störungstitel mit Recht", load(lead, "q=GEHEIM"), set(mFault))

	// Export = gefilterte Liste (die Seite rechnet Filter und Abteilung selbst)
	req := withUser(httptest.NewRequest(http.MethodGet, "/inventory/movements?export=csv&teil="+part, nil), &users.User{ID: lead, Role: users.Role(role)})
	rec := httptest.NewRecorder()
	h.InventoryMovementsPage(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("Export: HTTP %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if n := len(csvRows(t, rec.Body.String())); n != 4 {
		t.Errorf("Export der Abteilung A: %d Zeilen, erwartet 4", n)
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
	// läuft seit drei Tagen: eigene Person in B – bei Person B überschnitte sie sich mit deren
	// späteren Buchungen (Zeit 1 lehnt das ab)
	ownerC := e.user("btoc", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerC, deptB)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		ids := []string{ownerA, ownerB, ownerC, lead, boss}
		_, _ = e.pool.Exec(bg, `UPDATE users SET manager_id = NULL WHERE id = ANY($1::uuid[])`, ids)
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
	runB := entry(ownerC, infraB, "80 hours", true, false) // läuft seit drei Tagen (vor dem Zeitraum)
	oldA := entry(ownerB, infraA, "20 days", false, false)
	// vergessene Arbeit vom Terminal (Person in A, ohne Anlage)
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, forgotten)
		VALUES ($1::uuid, 'plant', gen_random_uuid(), 'BT vergessen', NOW() - interval '3 hours', NOW() - interval '3 hours', true)`, ownerA)

	chief := e.user("btch", role, false) // Vorgesetzter von Person B, ohne „Zeiten aller sehen“
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, ownerB, chief)
	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
		users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	ours := map[string]bool{onA: true, onB: true, freeA: true, freeB: true, runB: true, oldA: true}
	filter := func(uid, query string) timeFilter {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
		f := timeFilterFrom(req.URL.Query(), h.infraTreeRaw(e.ctx))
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
	today := listToday()
	twoDays := "von=" + today.AddDate(0, 0, -2).Format("2006-01-02") + "&bis=" + today.Format("2006-01-02")
	eq("Leitung A: Anlage in A und Person in A ohne Anlage", load(lead, twoDays), set(onA, freeA))
	eq("überall", load(boss, twoDays), set(onA, onB, freeA, freeB))
	eq("eigene ohne Recht", load(ownerA, twoDays), set(onB, freeA))
	eq("Läuft gilt ohne Zeitraum", load(boss, "tab=laeuft"), set(runB))
	eq("Unbestätigt", load(boss, twoDays+"&tab=unbestaetigt"), set(freeA))
	eq("Abteilung B (streng)", load(boss, twoDays+"&abteilung="+deptB), set(onB, freeB))
	eq("Anlage A", load(boss, twoDays+"&anlage="+infraA), set(onA))
	eq("Ziel Sonstiges", load(boss, twoDays+"&ziel=other"), set(freeA, freeB))
	eq("Person per alter Adresse ?user=", load(boss, twoDays+"&user="+ownerB), set(onA, freeB))
	wide := "von=" + today.AddDate(0, 0, -30).Format("2006-01-02") + "&bis=" + today.Format("2006-01-02")
	eq("freier Zeitraum", load(lead, wide), set(onA, freeA, oldA))
	eq("Vorgesetzter sieht die Zeiten seiner Mitarbeiter", load(chief, twoDays), set(onA, freeB))

	// Bearbeiten: die Leitung nur, wo die Abteilung passt; Vorgesetzte alle Zeiten ihrer Mitarbeiter
	edit := map[string]bool{}
	for _, uid := range []string{lead, chief} {
		rows, err := h.loadTimeList(e.ctx, filter(uid, twoDays), 2000)
		e.must(err)
		for _, r := range rows {
			if ours[r.e.ID] {
				edit[uid+r.e.ID] = r.edit
			}
		}
	}
	if !edit[lead+onA] || !edit[lead+freeA] || !edit[chief+onA] || !edit[chief+freeB] {
		t.Errorf("Bearbeiten: %v", edit)
	}

	// Summen über alle Buchungen des Filters, je Person nach Kennung; unbestätigte zählen nicht
	total, people, err := h.timeSums(e.ctx, filter(boss, twoDays+"&person="+ownerB))
	e.must(err)
	if total != 60 || len(people) != 1 || people[0].Count != 2 || people[0].min != 60 {
		t.Errorf("Summe Person B: %d %+v", total, people)
	}
	if total, people, _ := h.timeSums(e.ctx, filter(boss, twoDays+"&person="+ownerA+"&ziel=other")); total != 0 || len(people) != 1 || people[0].Count != 0 {
		t.Errorf("unbestätigte Buchung zählt mit: %d %+v", total, people)
	}

	// vergessene Arbeit: Leitung A sieht sie (Person in A), Person B nicht
	f := filter(lead, twoDays+"&tab=vergessen&person="+ownerA)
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
	// Export im Reiter „Vergessen“ liefert die vergessene Arbeit, nicht die Buchungen
	rec = httptest.NewRecorder()
	h.TimeTracking(rec, withUser(httptest.NewRequest(http.MethodGet, "/time?export=csv&tab=vergessen&person="+ownerA+"&"+twoDays, nil), &users.User{ID: lead, Role: users.Role(role)}))
	if rows := csvRows(t, rec.Body.String()); rec.Code != http.StatusOK || len(rows) != 1 || rows[0][2] != "BT vergessen" {
		t.Errorf("Export Vergessen: HTTP %d %v", rec.Code, rows)
	}
}
