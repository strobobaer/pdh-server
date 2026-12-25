//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// Projektmodus B2, Teil Lager: je Weg ein Fall – ein Nicht-Mitglied (mit allen Lagerrechten überall) erfährt
// nichts über die Anlage im Bau samt Unteranlage und ändert an ihr nichts; ein Mitglied schon.

const b2sForm = "application/x-www-form-urlencoded"

type b2sEnv struct {
	*b5Env
	a                                           *covApp
	out, mem                                    covPerson
	part, point, rec                            string // Teil, Ausgabestelle, Rücknahme-Artikel
	plantMove, taskMove, task                   string
	person, kst                                 string
	linieName, presseName, taskTitle, plantNote string
}

func newB2sEnv(t *testing.T) *b2sEnv {
	e := &b2sEnv{b5Env: newB5Env(t)}
	role := "b2s" + e.sfx
	mk := func(name string) covPerson {
		uid := e.user(name, role, false)
		for _, p := range []string{"inventory.view", "inventory.book", "inventory.storno", "inventory.correct", "inventory.edit",
			"inventory.admin", "bm.issue", "bm.admin", "infrastructure.view", "tasks.view", "tasks.edit",
			permGaugesView, permGaugesEdit, permGaugesIssue, permGaugesCalibrate, permGaugesAdmin} {
			e.grant(uid, p, "", true)
		}
		return covPerson{key: name, uid: uid, role: role}
	}
	e.out, e.mem = mk("b2sout"), mk("b2smem")
	e.member(e.mem.uid)
	e.warm()
	e.linieName, e.presseName = "B5 Linie "+e.sfx, "B5 Presse "+e.sfx
	e.taskTitle, e.plantNote = "B2S Aufbau "+e.sfx, "B2S Geheimnotiz "+e.sfx
	e.person = e.out.uid
	e.part = e.id(`INSERT INTO spare_parts (part_number, name, unit, price, returnable, created_by) VALUES ('B2S-'||$1::text, 'B2S Schürze', 'Stk', 2, true, $2::uuid) RETURNING id::text`, e.sfx, e.creator)
	e.point = e.id(`INSERT INTO storage_nodes (name, type, created_by, issue_point) VALUES ($1, 'lagerort', $2::uuid, true) RETURNING id::text`, "B2S Lager "+e.sfx, e.creator)
	e.kst = e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, 'B2S', $2::uuid) RETURNING id::text`, "B2S"+e.sfx, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		e.must(testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{e.part}}))
		for _, q := range []string{`DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, `DELETE FROM storage_nodes WHERE id = $1::uuid`} {
			if _, err := e.pool.Exec(bg, q, e.point); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
		if _, err := e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, e.part); err != nil {
			t.Errorf("aufräumen: %v", err)
		}
		if _, err := e.pool.Exec(bg, `DELETE FROM cost_centers WHERE id = $1::uuid`, e.kst); err != nil {
			t.Errorf("aufräumen: %v", err)
		}
	})
	e.a = newCovApp(t, e.b5Env)
	e.task = e.id(`INSERT INTO tasks (title, created_by, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, e.taskTitle, e.creator, e.presse)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1::uuid`, e.task) })
	book := func(in inventory.BookMovementInput) string {
		in.PartID, in.StorageNodeID, in.Qty = e.part, e.point, 1
		m, err := e.a.h.inv.Book(e.ctx, &in, e.creator)
		e.must(err)
		return m.ID
	}
	in := inventory.BookMovementInput{Type: inventory.MovementIn}
	book(in)
	for i := 0; i < 6; i++ {
		book(in)
	}
	e.plantMove = book(inventory.BookMovementInput{Type: inventory.MovementOut, InfrastructureID: e.presse, Notes: e.plantNote})
	e.taskMove = book(inventory.BookMovementInput{Type: inventory.MovementOut, TaskID: e.task})
	e.build()
	return e
}

// leak: was Nicht-Mitglieder nie sehen dürfen.
func (e *b2sEnv) leak() []string { return []string{e.presseName, e.taskTitle, e.plantNote, e.task} }

func (e *b2sEnv) check(t *testing.T, what string, p covPerson, rec *httptest.ResponseRecorder, w covExpect) {
	t.Helper()
	if bad := covCheck(rec, w); bad != "" {
		t.Errorf("%s (%s): %s", what, p.key, bad)
	}
}

func (e *b2sEnv) get(p covPerson, path string) *httptest.ResponseRecorder {
	return e.a.do(p, http.MethodGet, path, "", "")
}

func (e *b2sEnv) post(p covPerson, path string, v url.Values) *httptest.ResponseRecorder {
	return e.a.do(p, http.MethodPost, path, v.Encode(), b2sForm)
}

// refused: abgelehnt – entweder 403/404 oder zurück zur Seite mit der Bau-Meldung.
func b2sRefused(rec *httptest.ResponseRecorder) bool {
	if rec.Code == http.StatusForbidden || rec.Code == http.StatusNotFound {
		return true
	}
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	return strings.Contains(loc+rec.Body.String(), msgConstructionLocked)
}

func (e *b2sEnv) count(q string, args ...any) string {
	return e.id(`SELECT (`+q+`)::text`, args...)
}

func TestConstructionB2StockViews(t *testing.T) {
	e := newB2sEnv(t)
	for name, path := range map[string]string{
		"Bewegungen": "/inventory/movements", "Bewegungen CSV": "/inventory/movements?export=csv",
		"Bewegungen Auswahl": "/inventory/movements?sel=" + e.plantMove, "Bewegungen nach Anlage": "/inventory/movements?art=anlage",
		"Teil": "/inventory/" + e.part, "Teil Kurzansicht": "/inventory/" + e.part + "/brief", "Lagerort": "/storage/" + e.point,
	} {
		e.check(t, name, e.out, e.get(e.out, path), covExpect{code: 200, lacks: e.leak(), echo: []string{}})
	}
	e.check(t, "Bewegungen Mitglied", e.mem, e.get(e.mem, "/inventory/movements?export=csv"), covExpect{code: 200, has: []string{e.presseName, e.taskTitle, e.plantNote}})
	e.check(t, "Teil Mitglied", e.mem, e.get(e.mem, "/inventory/"+e.part), covExpect{code: 200, has: []string{e.plantNote}})
	// Filtern nach der gesperrten Anlage findet nichts
	e.check(t, "Filter Anlage", e.out, e.get(e.out, "/inventory/movements?export=csv&anlage="+e.presse), covExpect{code: 200, lacks: []string{"B2S Schürze"}})
	e.check(t, "Filter Anlage Mitglied", e.mem, e.get(e.mem, "/inventory/movements?export=csv&anlage="+e.presse), covExpect{code: 200, has: []string{"B2S Schürze"}})
	// Schnittstelle: Referenz und Notiz
	for _, p := range []covPerson{e.out, e.mem} {
		moves := []*inventory.StockMovement{{ID: e.plantMove, Reference: e.presseName, Notes: e.plantNote}, {ID: e.taskMove, Reference: e.taskTitle}}
		e.must(e.a.h.InventoryMovementTexts(withUser(httptest.NewRequest("GET", "/api/v1/inventory/x/movements", nil), p.user()), moves))
		got := moves[0].Reference + moves[0].Notes + moves[1].Reference
		if p == e.out && (strings.Contains(got, e.plantNote) || strings.Contains(got, e.presseName) || strings.Contains(got, e.taskTitle)) {
			t.Errorf("Schnittstelle Nicht-Mitglied: %q", got)
		}
		if p == e.mem && !strings.Contains(got, e.plantNote) {
			t.Errorf("Schnittstelle Mitglied: %q", got)
		}
	}
	// Berichtigungen und Storno: ursprüngliche Anlage und Storno-Knopf
	for _, p := range []covPerson{e.out, e.mem} {
		r := withUser(httptest.NewRequest("GET", "/inventory/movements", nil), p.user())
		cs := e.a.h.constructionSight(r)
		sight, err := e.a.h.movesRefSightFor(r)
		e.must(err)
		c, err := e.a.h.movementCorrectionFor(r.Context(), e.plantMove, sight, map[string]string{e.presse: e.presseName})
		e.must(err)
		if c != nil && p == e.out && c.OrigInfra == e.presseName {
			t.Errorf("Korrektur nennt die Anlage: %q", c.OrigInfra)
		}
		if locked := e.a.h.movementLocked(r.Context(), cs, e.plantMove); locked != (p == e.out) {
			t.Errorf("Buchung Anlage gesperrt (%s) = %v", p.key, locked)
		}
		if locked := e.a.h.movementLocked(r.Context(), cs, e.taskMove); locked != (p == e.out) {
			t.Errorf("Buchung Vorgang gesperrt (%s) = %v", p.key, locked)
		}
	}
}

func TestConstructionB2StockStorno(t *testing.T) {
	e := newB2sEnv(t)
	for _, id := range []string{e.plantMove, e.taskMove} {
		rec := e.post(e.out, "/inventory/movements/"+id+"/storno", url.Values{"reason": {"Test"}})
		if !b2sRefused(rec) {
			t.Errorf("Storno Nicht-Mitglied: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if n := e.count(`SELECT COUNT(*) FROM stock_movements WHERE cancels_id = $1::uuid`, id); n != "0" {
			t.Errorf("Storno Nicht-Mitglied gebucht: %s", n)
		}
		rec = e.post(e.mem, "/inventory/movements/"+id+"/storno", url.Values{"reason": {"Test"}})
		if n := e.count(`SELECT COUNT(*) FROM stock_movements WHERE cancels_id = $1::uuid`, id); n != "1" {
			t.Errorf("Storno Mitglied nicht gebucht: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestConstructionB2StockPart(t *testing.T) {
	e := newB2sEnv(t)
	e.exec(`UPDATE spare_parts SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.presse, e.part)
	rec := e.get(e.out, "/inventory/"+e.part)
	e.check(t, "Teil mit Anlage", e.out, rec, covExpect{code: 200, has: []string{e.linieName + " – " + constructionLabelText}, lacks: []string{e.presseName, e.presse}})
	e.check(t, "Kurzansicht", e.out, e.get(e.out, "/inventory/"+e.part+"/brief"), covExpect{code: 200, lacks: []string{e.presseName, e.presse}})
	e.check(t, "Teil Mitglied", e.mem, e.get(e.mem, "/inventory/"+e.part), covExpect{code: 200, has: []string{e.presseName}})

	infraOf := func() string {
		return e.id(`SELECT COALESCE(infrastructure_id::text, '') FROM spare_parts WHERE id = $1::uuid`, e.part)
	}
	form := url.Values{"part_number": {"B2S-" + e.sfx}, "name": {"B2S Schürze"}, "unit": {"Stk"}}
	e.post(e.out, "/inventory/"+e.part+"/master", form) // ohne Feld: bleibt
	if got := infraOf(); got != e.presse {
		t.Errorf("Speichern ohne Feld: Anlage = %q", got)
	}
	for _, v := range []string{"", e.halle} {
		f := url.Values{"infrastructure_id": {v}}
		for k, x := range form {
			f[k] = x
		}
		rec := e.post(e.out, "/inventory/"+e.part+"/master", f)
		if got := infraOf(); got != e.presse {
			t.Errorf("Nicht-Mitglied wechselt Anlage (%q): %q, HTTP %d", v, got, rec.Code)
		}
	}
	// gesperrte Anlage neu eintragen
	for _, c := range []struct{ old, new string }{{"", e.presse}, {e.presse, ""}} {
		r := withUser(httptest.NewRequest("POST", "/x", nil), e.out.user())
		if code, _ := e.a.h.partInfraChange(r, "inventory.edit", e.part, c.old, c.new); code != http.StatusForbidden {
			t.Errorf("partInfraChange %q→%q = %d", c.old, c.new, code)
		}
		r = withUser(httptest.NewRequest("POST", "/x", nil), e.mem.user())
		if code, why := e.a.h.partInfraChange(r, "inventory.edit", e.part, c.old, c.new); code == http.StatusForbidden && why == msgConstructionLocked {
			t.Errorf("partInfraChange Mitglied %q→%q gesperrt", c.old, c.new)
		}
	}
}

func TestConstructionB2StockBM(t *testing.T) {
	e := newB2sEnv(t)
	issued := func() string {
		return e.count(`SELECT COUNT(*) FROM bm_issues WHERE part_id = $1::uuid`, e.part)
	}
	issue := func(anlage string) url.Values {
		return url.Values{"person": {e.person}, "stelle": {e.point}, "node": {e.point}, "once": {"b2s" + strconv.FormatInt(time.Now().UnixNano(), 36)}, "q_" + e.part: {"1"}, "anlage": {anlage}, "kst": {e.kst}, "tab": {"ausgabe"}}
	}
	// C7: Ausgabe an die gesperrte Anlage
	rec := e.post(e.out, "/bm/issue", issue(e.presse))
	if !b2sRefused(rec) || issued() != "0" {
		t.Errorf("Ausgabe Nicht-Mitglied: %s %s (%s Zeilen)", rec.Result().Status, rec.Header().Get("Location"), issued())
	}
	rec = e.post(e.mem, "/bm/issue", issue(e.presse))
	if issued() != "1" {
		t.Fatalf("Ausgabe Mitglied: %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	// C9: Auswahl
	for _, p := range []covPerson{e.out, e.mem} {
		opts := e.a.h.bmAnlagen(withUser(httptest.NewRequest("GET", "/bm", nil), p.user()))
		for _, id := range []string{e.linie, e.presse} {
			if got := bmHasOption(opts, id); got != (p == e.mem) {
				t.Errorf("Anlage wählbar (%s) = %v", p.key, got)
			}
		}
	}
	// C10: offene Ausgaben, Auswertung, CSV
	for _, path := range []string{"/bm?tab=start&step=2&mode=rueckgabe&stelle=" + e.point + "&person=" + e.person, "/bm?tab=auswertung", "/bm?tab=auswertung&export=csv"} {
		e.check(t, path, e.out, e.get(e.out, path), covExpect{code: 200, lacks: []string{e.presseName}})
	}
	e.check(t, "Auswertung Mitglied", e.mem, e.get(e.mem, "/bm?tab=auswertung&export=csv"), covExpect{code: 200, has: []string{e.presseName}})
	// C7: Rückgabe
	ret := url.Values{"person": {e.person}, "stelle": {e.point}, "node": {e.point}, "once": {"b2sr" + strconv.FormatInt(time.Now().UnixNano(), 36)}, "r_" + e.part + "|" + e.kst + "|" + e.presse: {"1"}, "tab": {"rueckgabe"}}
	rec = e.post(e.out, "/bm/return", ret)
	if !b2sRefused(rec) || issued() != "1" {
		t.Errorf("Rückgabe Nicht-Mitglied: %d %s (%s Zeilen)", rec.Code, rec.Header().Get("Location"), issued())
	}
	// C8: Berichtigen – alte und neue Anlage
	row := e.id(`SELECT id::text FROM bm_issues_valid WHERE part_id = $1::uuid LIMIT 1`, e.part)
	for _, anlage := range []string{"", e.presse, e.halle} {
		rec = e.post(e.out, "/bm/correct", url.Values{"id": {row}, "neu_person": {e.person}, "neu_kst": {e.kst}, "neu_anlage": {anlage}, "reason": {"x"}})
		if !b2sRefused(rec) {
			t.Errorf("Berichtigen Nicht-Mitglied (%q): %d %s", anlage, rec.Code, rec.Header().Get("Location"))
		}
	}
	e.check(t, "Berichtigen-Formular", e.out, e.get(e.out, "/bm?tab=auswertung&fix="+row), covExpect{lacks: []string{e.presseName}})
	// C11: Terminal-Lager
	store := url.Values{"node": {e.point}, "anlage": {e.presse}}
	rec = e.post(e.out, "/bm/store", store)
	if !b2sRefused(rec) || e.count(`SELECT COUNT(*) FROM bm_stores WHERE storage_node_id = $1::uuid`, e.point) != "0" {
		t.Errorf("Terminal-Lager Nicht-Mitglied eingetragen: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = e.post(e.mem, "/bm/store", store)
	if e.count(`SELECT COUNT(*) FROM bm_stores WHERE storage_node_id = $1::uuid AND infrastructure_id = $2::uuid`, e.point, e.presse) != "1" {
		t.Fatalf("Terminal-Lager Mitglied: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, e.point) })
	e.check(t, "Reiter Lager", e.out, e.get(e.out, "/bm?tab=lager"), covExpect{code: 200, lacks: []string{e.presseName}})
	for path, v := range map[string]url.Values{"/bm/store": {"node": {e.point}, "anlage": {""}}, "/bm/store/delete": {"node": {e.point}}} {
		rec = e.post(e.out, path, v)
		if !b2sRefused(rec) || e.count(`SELECT COUNT(*) FROM bm_stores WHERE storage_node_id = $1::uuid AND infrastructure_id = $2::uuid`, e.point, e.presse) != "1" {
			t.Errorf("%s Nicht-Mitglied: %d %s", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestConstructionB2StockBoms(t *testing.T) {
	e := newB2sEnv(t)
	name := "B2S Stückliste " + e.sfx
	bom := e.id(`INSERT INTO part_boms (name, infrastructure_id) VALUES ($1, $2::uuid) RETURNING id::text`, name, e.presse)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM part_boms WHERE id = $1::uuid`, bom) })
	e.check(t, "Stücklisten", e.out, e.get(e.out, "/inventory/boms"), covExpect{code: 200, lacks: []string{name, e.presseName}})
	e.check(t, "Stückliste Auswahl", e.out, e.get(e.out, "/inventory/boms?sel="+bom), covExpect{lacks: []string{name, e.presseName}})
	e.check(t, "Stücklisten Mitglied", e.mem, e.get(e.mem, "/inventory/boms?sel="+bom), covExpect{code: 200, has: []string{name}})
	for _, path := range []string{"/edit", "/delete", "/items"} {
		rec := e.post(e.out, "/inventory/boms/"+bom+path, url.Values{"name": {"neu"}, "part_id": {e.part}, "qty": {"1"}, "active": {"1"}})
		if !b2sRefused(rec) {
			t.Errorf("Stückliste %s Nicht-Mitglied: %d %s", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if got := e.id(`SELECT name FROM part_boms WHERE id = $1::uuid`, bom); got != name {
		t.Errorf("Stückliste geändert: %q", got)
	}
	r := withUser(httptest.NewRequest("GET", "/x", nil), e.mem.user())
	if !e.a.h.hasPermRec(r, permPartBom, partBomRef, bom) && !e.a.h.hasPermRec(r, "inventory.view", partBomRef, bom) {
		t.Error("Mitglied ohne Zugriff auf die Stückliste")
	}
}

func TestConstructionB2StockGauges(t *testing.T) {
	e := newB2sEnv(t)
	g := e.id(`INSERT INTO gauges (name, infrastructure_id, calib_task_id, created_by) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		"B2S Messschieber "+e.sfx, e.presse, e.task, e.creator)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM gauges WHERE id = $1::uuid`, g) })
	e.check(t, "Kurzansicht", e.out, e.get(e.out, "/gauges/"+g+"/brief"), covExpect{code: 200, lacks: []string{e.taskTitle, e.task, e.presseName}})
	e.check(t, "Seite", e.out, e.get(e.out, "/gauges/"+g), covExpect{code: 200, lacks: []string{e.taskTitle, e.task, e.presseName}})
	e.check(t, "Seite Mitglied", e.mem, e.get(e.mem, "/gauges/"+g+"/brief"), covExpect{code: 200, has: []string{e.taskTitle}})
	before := e.id(`SELECT (to_jsonb(g))::text FROM gauges g WHERE id = $1::uuid`, g)
	for _, a := range []string{"edit", "delete", "calibrate", "issue", "return", "send", "receive", "retire", "ticket"} {
		rec := e.post(e.out, "/gauges/"+g+"/"+a, url.Values{"name": {"neu"}, "person": {e.person}, "reason": {"x"}, "result": {"ok"}})
		if !b2sRefused(rec) {
			t.Errorf("Messmittel %s Nicht-Mitglied: %d %s", a, rec.Code, rec.Header().Get("Location"))
		}
	}
	if after := e.id(`SELECT (to_jsonb(g))::text FROM gauges g WHERE id = $1::uuid`, g); after != before {
		t.Errorf("Messmittel geändert")
	}
	r := withUser(httptest.NewRequest("GET", "/x", nil), e.mem.user())
	if !e.a.h.gaugeCan(r, permGaugesIssue, g) {
		t.Error("Mitglied darf nicht ausgeben")
	}
}

func TestConstructionB2StockBook(t *testing.T) {
	e := newB2sEnv(t)
	// E16: Vorbelegung der Terminal-Anlage
	for _, p := range []covPerson{e.out, e.mem} {
		r := withUser(httptest.NewRequest("GET", "/inventory/book", nil), p.user())
		if got := e.a.h.bookInfraPrefill(r, e.presse, true); (got != "") != (p == e.mem) {
			t.Errorf("Vorbelegung (%s) = %q", p.key, got)
		}
	}
	// am Terminal ohne Karte: freie Anlage bleibt vorbelegt, Anlage im Bau nicht
	nobody := withUser(httptest.NewRequest("GET", "/inventory/book", nil), covPerson{}.user())
	if got := e.a.h.bookTerminalPrefill(nobody, e.halle); got == "" {
		t.Error("Terminal: freie Anlage nicht mehr vorbelegt")
	}
	if got := e.a.h.bookTerminalPrefill(nobody, e.presse); got != "" {
		t.Errorf("Terminal: Anlage im Bau vorbelegt (%q)", got)
	}
}
