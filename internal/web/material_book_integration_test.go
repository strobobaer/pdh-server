//go:build integration

// Material buchen (0.82.97): alle Positionen in einer Transaktion, Abteilung je Teil und Bezug,
// Rückgabe auf abgeschlossene Vorgänge (90 Tage), Reservierung, Korrektur-Recht, doppeltes
// Absenden, alte Adresse, Schnittstelle und Terminal (Recht des Terminals, Karte bucht).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MaterialBook ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"pdh/pkg/testdb"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

type mbEnv struct {
	e                       *atEnv
	h                       *Handler
	role                    string
	deptA, deptB            string
	infraA, infraB          string
	partA, partB            string
	n1, n2                  string
	booker, corrector, boss string
}

func newMBEnv(t *testing.T) *mbEnv {
	e := newATEnv(t)
	m := &mbEnv{e: e, role: "mbtest" + e.sfx}
	m.deptA, m.deptB = e.dept("MBA"), e.dept("MBB")
	m.infraA, m.infraB = e.infra("MB-A ", m.deptA, ""), e.infra("MB-B ", m.deptB, "")
	m.booker = e.user("mbbo", m.role, false) // Buchen nur in Abteilung A
	e.grant(m.booker, "inventory.book", m.deptA, true)
	m.corrector = e.user("mbco", m.role, false)
	e.grant(m.corrector, "inventory.correct", "", true)
	m.boss = e.user("mbbs", m.role, false)
	e.grant(m.boss, "inventory.book", "", true)
	e.warm()
	m.partA = e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by, infrastructure_id) VALUES ('MBA-'||$1::text, 'Lager A', 'Stk', $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, m.boss, m.infraA)
	m.partB = e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by, infrastructure_id) VALUES ('MBB-'||$1::text, 'Lager B', 'Stk', $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, m.boss, m.infraB)
	m.n1 = e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('MB Regal 1 '||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, m.boss)
	m.n2 = e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('MB Regal 2 '||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, m.boss)
	t.Cleanup(func() {
		bg := context.Background()
		parts := []string{m.partA, m.partB}
		for _, tbl := range []string{"fault_pending_parts", "ticket_pending_parts", "task_pending_parts", "maintenance_pending_parts", "infrastructure_pending_parts"} {
			_, _ = e.pool.Exec(bg, `DELETE FROM `+tbl+` WHERE part_id = ANY($1::uuid[])`, parts)
		}
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: parts})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = ANY($1::uuid[])`, parts)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = ANY($1::uuid[])`, parts)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, []string{m.n1, m.n2})
		_, _ = e.pool.Exec(bg, `DELETE FROM request_once WHERE path = '/inventory/book' AND user_id = ANY($1::uuid[])`, []string{m.booker, m.corrector, m.boss})
	})
	inv := inventory.NewService(inventory.NewRepository(e.pool))
	m.h = &Handler{db: e.pool, rbac: e.rb, inv: inv}
	for _, p := range []string{m.partA, m.partB} { // Anfangsbestand: je Teil 5 an Regal 1
		_, err := inv.Book(e.ctx, &inventory.BookMovementInput{PartID: p, Type: inventory.MovementIn, Qty: 5, StorageNodeID: m.n1, Reference: "MB-Start"}, m.boss)
		e.must(err)
	}
	return m
}

// mbOnceN: fortlaufende Einmal-Kennungen für die Testformulare.
var mbOnceN int

func (m *mbEnv) post(uid string, form url.Values) *httptest.ResponseRecorder {
	if _, ok := form["once"]; !ok { // das Formular sendet immer eine Einmal-Kennung
		mbOnceN++
		form.Set("once", fmt.Sprintf("mb-%s-%d", m.e.sfx, mbOnceN))
	}
	req := withUser(httptest.NewRequest(http.MethodPost, "/inventory/book", strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role(m.role)})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	m.h.MaterialBookWeb(rec, req)
	return rec
}

func (m *mbEnv) stock(part, node string) float64 {
	var q float64
	_ = m.e.pool.QueryRow(m.e.ctx, `SELECT COALESCE((SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)`, part, node).Scan(&q)
	return q
}

// redirectMsg: Meldung und Fehler aus der Weiterleitung (Fehler "" = Erfolg).
func redirectMsg(t *testing.T, rec *httptest.ResponseRecorder) (msg, errText string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	u, _ := url.Parse(rec.Header().Get("Location"))
	return u.Query().Get("msg"), u.Query().Get("err")
}

func pos(form url.Values, part, node, qty string) url.Values {
	form.Add("pos_part", part)
	form.Add("pos_loc", node)
	form.Add("pos_qty", qty)
	return form
}

func TestMaterialBookPositionsAndScope(t *testing.T) {
	m := newMBEnv(t)
	// zwei Positionen, die zweite zu viel: nichts wird gebucht
	f := url.Values{"art": {"out"}, "target": {"infra"}, "infrastructure_id": {m.infraA}}
	pos(pos(f, m.partA, m.n1, "2"), m.partA, m.n1, "9")
	if _, er := redirectMsg(t, m.post(m.booker, f)); !strings.Contains(er, "nicht genug") {
		t.Errorf("zu viel entnommen: %q", er)
	}
	if q := m.stock(m.partA, m.n1); q != 5 {
		t.Errorf("Teilbuchung trotz Fehler: Bestand %v", q)
	}
	// Erfolg: zwei Positionen, Bezug Anlage A, Lagerort wird leer
	f = url.Values{"art": {"out"}, "target": {"infra"}, "infrastructure_id": {m.infraA}}
	pos(pos(f, m.partA, m.n1, "2"), m.partA, m.n1, "3")
	msg, er := redirectMsg(t, m.post(m.booker, f))
	if er != "" || !strings.Contains(msg, "2 Position") || !strings.Contains(msg, "jetzt leer") {
		t.Errorf("Entnahme: msg %q err %q", msg, er)
	}
	var n int
	_ = m.e.pool.QueryRow(m.e.ctx, `SELECT COUNT(*) FROM stock_movements WHERE part_id = $1::uuid AND type = 'out' AND infrastructure_id = $2::uuid AND created_by = $3::uuid`, m.partA, m.infraA, m.booker).Scan(&n)
	if n != 2 || m.stock(m.partA, m.n1) != 0 {
		t.Errorf("Entnahme gebucht: %d Bewegungen, Bestand %v", n, m.stock(m.partA, m.n1))
	}
	// Teil der Abteilung B: kein Recht
	if rec := m.post(m.booker, pos(url.Values{"art": {"in"}}, m.partB, m.n1, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("Teil fremder Abteilung: HTTP %d", rec.Code)
	}
	// Bezug Anlage B: kein Recht
	f = pos(url.Values{"art": {"return"}, "target": {"infra"}, "infrastructure_id": {m.infraB}}, m.partA, m.n1, "1")
	if rec := m.post(m.booker, f); rec.Code != http.StatusForbidden {
		t.Errorf("Bezug fremder Abteilung: HTTP %d", rec.Code)
	}
	// Korrektur nur mit Korrektur-Recht, Grund Pflicht
	f = pos(url.Values{"art": {"correct"}, "reason": {"Zählfehler"}}, m.partA, m.n1, "4")
	if rec := m.post(m.booker, f); rec.Code != http.StatusForbidden {
		t.Errorf("Korrektur ohne Recht: HTTP %d", rec.Code)
	}
	if _, er := redirectMsg(t, m.post(m.corrector, pos(url.Values{"art": {"correct"}}, m.partA, m.n1, "4"))); !strings.Contains(er, "Grund") {
		t.Errorf("Korrektur ohne Grund: %q", er)
	}
	if _, er := redirectMsg(t, m.post(m.corrector, f)); er != "" || m.stock(m.partA, m.n1) != 4 {
		t.Errorf("Korrektur: err %q Bestand %v", er, m.stock(m.partA, m.n1))
	}
	// Zugang an einen neuen Lagerort, zweimal dieselbe Einmal-Kennung: nur einmal gebucht
	f = pos(url.Values{"art": {"in"}, "once": {"mb-once-" + m.e.sfx}, "reference": {"LS 4711"}}, m.partA, m.n2, "3")
	if _, er := redirectMsg(t, m.post(m.booker, f)); er != "" {
		t.Errorf("Zugang: %q", er)
	}
	if _, er := redirectMsg(t, m.post(m.booker, f)); !strings.Contains(er, "schon ausgeführt") || m.stock(m.partA, m.n2) != 3 {
		t.Errorf("doppelt abgeschickt: %q Bestand %v", er, m.stock(m.partA, m.n2))
	}
	// dauerhaft in der Datenbank (beide Server, auch nach einem Neustart): Eintrag in request_once
	var onceRows int
	_ = m.e.pool.QueryRow(m.e.ctx, `SELECT COUNT(*) FROM request_once WHERE token = $1::uuid AND path = '/inventory/book'`, bookOnceToken(m.booker, "mb-once-"+m.e.sfx)).Scan(&onceRows)
	if onceRows != 1 {
		t.Errorf("Einmal-Kennung nicht gespeichert: %d", onceRows)
	}
	// dieselbe Kennung einer anderen Person ist eine andere Buchung
	if _, er := redirectMsg(t, m.post(m.boss, f)); er != "" || m.stock(m.partA, m.n2) != 6 {
		t.Errorf("andere Person, gleiche Kennung: %q Bestand %v", er, m.stock(m.partA, m.n2))
	}
	// gescheiterte Buchung: Kennung bleibt frei, der zweite Versuch bucht
	f = pos(url.Values{"art": {"out"}, "target": {"infra"}, "infrastructure_id": {m.infraA}, "once": {"mb-retry-" + m.e.sfx}}, m.partA, m.n2, "99")
	if _, er := redirectMsg(t, m.post(m.booker, f)); !strings.Contains(er, "nicht genug") {
		t.Errorf("zu viel: %q", er)
	}
	f.Set("pos_qty", "1")
	if _, er := redirectMsg(t, m.post(m.booker, f)); er != "" || m.stock(m.partA, m.n2) != 5 {
		t.Errorf("zweiter Versuch nach Fehler: %q Bestand %v", er, m.stock(m.partA, m.n2))
	}
	// ohne Einmal-Kennung (alte Seite): abgelehnt, nichts gebucht
	f = pos(url.Values{"art": {"in"}, "once": {""}}, m.partA, m.n2, "1")
	if _, er := redirectMsg(t, m.post(m.booker, f)); !strings.Contains(er, "veraltet") || m.stock(m.partA, m.n2) != 5 {
		t.Errorf("ohne Einmal-Kennung: %q Bestand %v", er, m.stock(m.partA, m.n2))
	}
	// unvollständige Positionsliste
	bad := url.Values{"art": {"in"}, "pos_part": {m.partA, m.partA}, "pos_loc": {m.n1}, "pos_qty": {"1", "1"}}
	if _, er := redirectMsg(t, m.post(m.booker, bad)); !strings.Contains(er, "unvollständig") {
		t.Errorf("unvollständige Liste: %q", er)
	}
	// Seite ohne Recht: 403
	nobody := m.e.user("mbno", m.role, false)
	m.e.warm()
	rec := httptest.NewRecorder()
	m.h.MaterialBookPage(rec, withUser(httptest.NewRequest(http.MethodGet, "/inventory/book", nil), &users.User{ID: nobody, Role: users.Role(m.role)}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Seite ohne Recht: HTTP %d", rec.Code)
	}
}

func TestMaterialBookReturnAndReserve(t *testing.T) {
	m := newMBEnv(t)
	e := m.e
	closedRecent := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by, resolved_at) VALUES ('MB-zu-neu', 'resolved'::fault_status, $1::uuid, $2::uuid, now() - interval '10 days') RETURNING id::text`, m.infraA, m.boss)
	closedOld := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by, resolved_at) VALUES ('MB-zu-alt', 'resolved'::fault_status, $1::uuid, $2::uuid, now() - interval '100 days') RETURNING id::text`, m.infraA, m.boss)
	open := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('MB-offen', 'detected'::fault_status, $1::uuid, $2::uuid) RETURNING id::text`, m.infraA, m.boss)
	ids := []string{closedRecent, closedOld, open}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM fault_pending_parts WHERE fault_id = ANY($1::uuid[])`, ids)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Faults: ids})
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = ANY($1::uuid[])`, ids)
	})
	ret := func(fault string) string {
		f := pos(url.Values{"art": {"return"}, "target": {"record"}, "ref": {"fault:" + fault}}, m.partA, m.n1, "1")
		_, er := redirectMsg(t, m.post(m.boss, f))
		return er
	}
	if er := ret(closedRecent); er != "" {
		t.Errorf("Rückgabe auf vor 10 Tagen abgeschlossene Störung: %q", er)
	}
	if er := ret(closedOld); !strings.Contains(er, "90 Tagen") {
		t.Errorf("Rückgabe auf vor 100 Tagen abgeschlossene Störung: %q", er)
	}
	var in int
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM stock_movements WHERE fault_id = $1::uuid AND type = 'in'`, closedRecent).Scan(&in)
	if in != 1 {
		t.Errorf("Rückgabe als Zugang mit Bezug: %d", in)
	}
	// Entnahme auf eine abgeschlossene Störung geht nicht
	f := pos(url.Values{"art": {"out"}, "target": {"record"}, "ref": {"fault:" + closedRecent}}, m.partA, m.n1, "1")
	if _, er := redirectMsg(t, m.post(m.boss, f)); !strings.Contains(er, "abgeschlossen") {
		t.Errorf("Entnahme auf abgeschlossene Störung: %q", er)
	}
	// Reservierung: zwei Positionen, beide in der Merkliste und als Bewegung
	f = url.Values{"art": {"reserve"}, "target": {"record"}, "ref": {"fault:" + open}}
	pos(pos(f, m.partA, m.n1, "2"), m.partB, m.n1, "1")
	if _, er := redirectMsg(t, m.post(m.boss, f)); er != "" {
		t.Fatalf("Reservierung: %q", er)
	}
	var pp, mv int
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM fault_pending_parts WHERE fault_id = $1::uuid AND reserved`, open).Scan(&pp)
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM stock_movements WHERE fault_id = $1::uuid AND type = 'reserve'`, open).Scan(&mv)
	if pp != 2 || mv != 2 {
		t.Errorf("Reservierung: %d Merkposten, %d Bewegungen", pp, mv)
	}
	// Reservierung mit zu viel: nichts reserviert (ganz oder gar nicht)
	f = url.Values{"art": {"reserve"}, "target": {"record"}, "ref": {"fault:" + open}}
	pos(pos(f, m.partA, m.n1, "1"), m.partB, m.n1, "99")
	if _, er := redirectMsg(t, m.post(m.boss, f)); !strings.Contains(er, "nicht genug") {
		t.Errorf("zu viel reserviert: %q", er)
	}
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM fault_pending_parts WHERE fault_id = $1::uuid`, open).Scan(&pp)
	if pp != 2 {
		t.Errorf("Teil-Reservierung trotz Fehler: %d Merkposten", pp)
	}
}

func TestMaterialBookOldRouteAndAPI(t *testing.T) {
	m := newMBEnv(t)
	r := chi.NewRouter()
	r.Get("/inventory/{id}/booking", m.h.PartBookingRedirect)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory/"+m.partA+"/booking?loc="+m.n1+"&action=other", nil))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusFound || !strings.Contains(loc, "/inventory/book?") || !strings.Contains(loc, "loc="+m.n1) ||
		!strings.Contains(loc, "teil="+m.partA) || !strings.Contains(loc, "art=correct") {
		t.Errorf("alte Adresse: %d %s", rec.Code, loc)
	}
	req := func(uid string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodPost, "/api/v1/inventory/book", nil), &users.User{ID: uid, Role: users.Role(m.role)})
	}
	cases := []struct {
		name string
		uid  string
		in   inventory.BookMovementInput
		want int
	}{
		{"Korrektur nur mit Buchen-Recht", m.booker, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementCorrect, Qty: 1}, 403},
		{"Umlagerung ohne Ziel", m.booker, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementTransfer, Qty: 1}, 400},
		{"Umlagerung mit Buchen-Recht", m.booker, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, ToStorageNodeID: m.n2, Type: inventory.MovementTransfer, Qty: 1}, 0},
		{"Umlagerung eines Teils fremder Abteilung", m.booker, inventory.BookMovementInput{PartID: m.partB, StorageNodeID: m.n1, ToStorageNodeID: m.n2, Type: inventory.MovementTransfer, Qty: 1}, 403},
		{"Umlagerung nur mit Korrektur-Recht", m.corrector, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, ToStorageNodeID: m.n2, Type: inventory.MovementTransfer, Qty: 1}, 403},
		{"Teil fremder Abteilung", m.booker, inventory.BookMovementInput{PartID: m.partB, StorageNodeID: m.n1, Type: inventory.MovementIn, Qty: 1}, 403},
		{"Bezug fremder Abteilung", m.booker, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementOut, Qty: 1, InfrastructureID: m.infraB}, 403},
		{"zwei Bezüge", m.boss, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementOut, Qty: 1, InfrastructureID: m.infraA, TicketID: m.infraA}, 400},
		{"Reservierung über die Schnittstelle", m.boss, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementReserve, Qty: 1}, 400},
		{"erlaubt", m.booker, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementOut, Qty: 1, InfrastructureID: m.infraA}, 0},
		{"Korrektur mit Korrektur-Recht", m.corrector, inventory.BookMovementInput{PartID: m.partA, StorageNodeID: m.n1, Type: inventory.MovementCorrect, Qty: 3}, 0},
	}
	for _, c := range cases {
		in := c.in
		if code, msg := m.h.InventoryBookAllowed(req(c.uid), &in); code != c.want {
			t.Errorf("%s: %d %q, erwartet %d", c.name, code, msg, c.want)
		}
	}
	// Teilesuche: ein Teil der Abteilung B ist für das Recht nur in A nicht zu finden
	find := func(uid, q string) int {
		rec := httptest.NewRecorder()
		m.h.MaterialBookPartWeb(rec, withUser(httptest.NewRequest(http.MethodGet, "/inventory/book/part?q="+url.QueryEscape(q), nil), &users.User{ID: uid, Role: users.Role(m.role)}))
		return strings.Count(rec.Body.String(), `"number":`)
	}
	if find(m.booker, "MBB-"+m.e.sfx) != 0 || find(m.boss, "MBB-"+m.e.sfx) != 1 {
		t.Errorf("Teilesuche je Abteilung: booker %d, boss %d", find(m.booker, "MBB-"+m.e.sfx), find(m.boss, "MBB-"+m.e.sfx))
	}
}

func TestMaterialBookTerminal(t *testing.T) {
	x := newPDHEnv(t) // Systembenutzer mit Rolle „terminal“ (inventory.book seit Migration 240) und Gerät
	e := x.e
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('MBT-'||$1::text, 'Riemen', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('MBT Regal '||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_settings WHERE user_id = $1::uuid`, x.term)
	})
	x.h.inv = inventory.NewService(inventory.NewRepository(e.pool))
	r := chi.NewRouter()
	r.Use(x.h.authMiddleware)
	r.Post("/inventory/book", x.h.MaterialBookWeb)
	setFn := func(on bool) {
		e.exec(`INSERT INTO terminal_settings (user_id) VALUES ($1::uuid) ON CONFLICT (user_id) DO NOTHING`, x.term)
		e.exec(`UPDATE terminal_settings SET fn_material = $2, fn_material_at = now() WHERE user_id = $1::uuid`, x.term, on)
	}
	n := 0
	book := func() *httptest.ResponseRecorder {
		n++
		f := pos(url.Values{"art": {"in"}, "once": {fmt.Sprintf("mbt-%s-%d", e.sfx, n)}}, part, node, "2")
		q := httptest.NewRequest(http.MethodPost, "/inventory/book", strings.NewReader(f.Encode()))
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		q.AddCookie(x.devCookie)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, q)
		return rec
	}
	setFn(false)
	if rec := book(); rec.Code != http.StatusForbidden {
		t.Errorf("Schalter aus: HTTP %d", rec.Code)
	}
	setFn(true)
	e.must(x.h.saveTerminalVorgaengeModus(e.ctx, x.term, vorgModusNurKarte, x.person))
	if _, er := redirectMsg(t, book()); !strings.Contains(er, "Karte") {
		t.Errorf("nur mit Karte ohne Karte: %q", er)
	}
	// Karte steckt: die Person bucht, mit dem Recht des Terminals (die Person selbst hat kein Lager-Recht)
	e.must(x.h.cardSessionStart(e.ctx, x.term, x.person))
	if _, er := redirectMsg(t, book()); er != "" {
		t.Fatalf("mit Karte: %q", er)
	}
	var by, notes string
	e.must(e.pool.QueryRow(e.ctx, `SELECT created_by::text, COALESCE(notes, '') FROM stock_movements WHERE part_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, part).Scan(&by, &notes))
	if by != x.person || !strings.Contains(notes, "am Terminal") {
		t.Errorf("Buchender %s (erwartet die Person mit der Karte %s), Notiz %q", by, x.person, notes)
	}
}

// Terminal: Passwortsitzung (kein Gerät) bei „nur mit Karte“, Schnittstelle und andere Wege.
func TestMaterialBookTerminalOtherWays(t *testing.T) {
	x := newPDHEnv(t)
	e := x.e
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_settings WHERE user_id = $1::uuid`, x.term)
	})
	x.h.inv = inventory.NewService(inventory.NewRepository(e.pool))
	e.exec(`INSERT INTO terminal_settings (user_id) VALUES ($1::uuid) ON CONFLICT (user_id) DO NOTHING`, x.term)
	sys := &users.User{ID: x.term, Role: users.Role("terminal"), IsSystemUser: true}
	req := func() *http.Request {
		return withUser(httptest.NewRequest(http.MethodGet, "/inventory/book", nil), sys)
	}
	// Schalter aus: kein Buchen über irgendeinen Weg, der canBookParts nutzt (Vorgangssuche, Kanban)
	e.exec(`UPDATE terminal_settings SET fn_material = false WHERE user_id = $1::uuid`, x.term)
	if x.h.canBookParts(req()) {
		t.Error("Schalter aus: canBookParts erlaubt")
	}
	// Schalter an, Passwortsitzung (ohne Gerät), Betriebsart nur mit Karte: gesperrt
	e.exec(`UPDATE terminal_settings SET fn_material = true WHERE user_id = $1::uuid`, x.term)
	e.must(x.h.saveTerminalVorgaengeModus(e.ctx, x.term, vorgModusNurKarte, x.person))
	if x.h.canBookParts(req()) {
		t.Error("nur mit Karte ohne Karte (Passwortsitzung): canBookParts erlaubt")
	}
	term, _, ok := x.h.bookTerminalFor(req())
	if !ok || term == nil || !term.NeedCard {
		t.Errorf("Passwortsitzung: NeedCard fehlt (%+v %v)", term, ok)
	}
	// ohne Karte keine Teile und Bestände – weder Suche noch Scan noch Kennung
	for _, q := range []string{"q=Riemen", "code=4711", "id=" + x.plant} {
		rec := httptest.NewRecorder()
		x.h.MaterialBookPartWeb(rec, withUser(httptest.NewRequest(http.MethodGet, "/inventory/book/part?"+q, nil), sys))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Karte") {
			t.Errorf("Teilesuche ohne Karte (%s): HTTP %d %s", q, rec.Code, rec.Body.String())
		}
	}
	// ohne Karte erlaubt (Betriebsart ohne_karte): Seite ja
	e.must(x.h.saveTerminalVorgaengeModus(e.ctx, x.term, vorgModusOhneKarte, x.person))
	if !x.h.canBookParts(req()) {
		t.Error("ohne_karte: canBookParts gesperrt")
	}
	// Schnittstelle: Systembenutzer immer gesperrt
	in := inventory.BookMovementInput{PartID: x.plant, StorageNodeID: x.plant, Type: inventory.MovementIn, Qty: 1}
	if code, _ := x.h.InventoryBookAllowed(req(), &in); code != http.StatusForbidden {
		t.Errorf("Schnittstelle für Terminal: %d", code)
	}
}

func TestMaterialBookEdgeCases(t *testing.T) {
	m := newMBEnv(t)
	e := m.e
	// ungültige Mengen
	for _, q := range []string{"NaN", "Inf", "1e308", "2000000"} {
		f := pos(url.Values{"art": {"in"}}, m.partA, m.n1, q)
		if _, er := redirectMsg(t, m.post(m.boss, f)); er == "" {
			t.Errorf("Menge %s wurde gebucht", q)
		}
	}
	if q := m.stock(m.partA, m.n1); q != 5 {
		t.Errorf("Bestand nach ungültigen Mengen: %v", q)
	}
	// Teil ohne Anlage: Recht nur in Abteilung A genügt (keine Abteilung = gilt für alle mit dem Recht)
	free := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('MBF-'||$1::text, 'Schraube', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, m.boss)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure_pending_parts WHERE part_id = $1::uuid`, free)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{free}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, free)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, free)
	})
	if _, er := redirectMsg(t, m.post(m.booker, pos(url.Values{"art": {"in"}}, free, m.n1, "4"))); er != "" {
		t.Errorf("Teil ohne Anlage: %q", er)
	}
	// Reservierung auf eine Anlage
	f := pos(url.Values{"art": {"reserve"}, "target": {"infra"}, "infrastructure_id": {m.infraA}}, free, m.n1, "2")
	if _, er := redirectMsg(t, m.post(m.booker, f)); er != "" {
		t.Fatalf("Reservierung auf Anlage: %q", er)
	}
	var pp int
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure_pending_parts WHERE part_id = $1::uuid AND reserved`, free).Scan(&pp)
	if pp != 1 {
		t.Errorf("Reservierung auf Anlage: %d Merkposten", pp)
	}
	// Lagerort in laufender Inventur: gesperrt, nichts gebucht
	sess := e.id(`INSERT INTO inventory_sessions (from_node_id, to_node_id, created_by) VALUES ($1::uuid, $1::uuid, $2::uuid) RETURNING id::text`, m.n2, m.boss)
	e.exec(`INSERT INTO inventory_session_items (session_id, storage_node_id) VALUES ($1::uuid, $2::uuid)`, sess, m.n2)
	e.exec(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid)`, sess, m.n2)
	t.Cleanup(func() {
		_ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Sessions: []string{sess}})
	})
	f = url.Values{"art": {"in"}}
	pos(pos(f, m.partA, m.n1, "1"), m.partA, m.n2, "1")
	if _, er := redirectMsg(t, m.post(m.boss, f)); !strings.Contains(er, "inventur") && !strings.Contains(er, "Inventur") {
		t.Errorf("Inventursperre: %q", er)
	}
	if q := m.stock(m.partA, m.n1); q != 5 {
		t.Errorf("Teilbuchung trotz Inventursperre: %v", q)
	}
	// Rückgabe zählt im Vorgang als Gegenbuchung
	open := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('MB-Saldo', 'detected'::fault_status, $1::uuid, $2::uuid) RETURNING id::text`, m.infraA, m.boss)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Faults: []string{open}})
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, open)
	})
	if _, er := redirectMsg(t, m.post(m.boss, pos(url.Values{"art": {"out"}, "target": {"record"}, "ref": {"fault:" + open}}, m.partA, m.n1, "3"))); er != "" {
		t.Fatalf("Entnahme: %q", er)
	}
	if _, er := redirectMsg(t, m.post(m.boss, pos(url.Values{"art": {"return"}, "target": {"record"}, "ref": {"fault:" + open}}, m.partA, m.n1, "1"))); er != "" {
		t.Fatalf("Rückgabe: %q", er)
	}
	var net float64
	_ = e.pool.QueryRow(e.ctx, `SELECT SUM(CASE WHEN type::text IN ('in', 'unreserve') THEN -qty ELSE qty END)::float8 FROM stock_movements WHERE fault_id = $1::uuid`, open).Scan(&net)
	if net != 2 {
		t.Errorf("Verbrauch nach Rückgabe: %v, erwartet 2", net)
	}
	// Fehler bei fremdem Vorgang nennt keinen Titel
	foreign := e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('MB-GEHEIM-B', 'resolved'::fault_status, $1::uuid, $2::uuid) RETURNING id::text`, m.infraB, m.boss)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, foreign) })
	rec := m.post(m.booker, pos(url.Values{"art": {"out"}, "target": {"record"}, "ref": {"fault:" + foreign}}, m.partA, m.n1, "1"))
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "GEHEIM") {
		t.Errorf("fremder Vorgang: HTTP %d %q", rec.Code, rec.Body.String())
	}
}

// Vorbelegung ?anlage= nur mit Recht an der Anlage, Teil per Kennung (?id=), Scan ohne
// Buchungsrecht öffnet das Teil statt „Material buchen“.
func TestMaterialBookPrefillAndLookup(t *testing.T) {
	m := newMBEnv(t)
	req := func(uid, target string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodGet, target, nil), &users.User{ID: uid, Role: users.Role(m.role)})
	}
	// Anlage fremder Abteilung: kein Pfad (still weggelassen), eigene Abteilung: Pfad
	if got := m.h.bookInfraPrefill(req(m.booker, "/inventory/book"), m.infraB, true); got != "" {
		t.Errorf("Anlage fremder Abteilung vorbelegt: %q", got)
	}
	if got := m.h.bookInfraPrefill(req(m.booker, "/inventory/book"), m.infraA, true); !strings.Contains(got, "MB-A") {
		t.Errorf("eigene Anlage nicht vorbelegt: %q", got)
	}
	if got := m.h.bookInfraPrefill(req(m.corrector, "/inventory/book"), m.infraA, false); got != "" {
		t.Errorf("ohne Buchen-Recht vorbelegt: %q", got)
	}
	// Teil per Kennung: gleiche Antwort wie ein eindeutiger Scan, nur in der Abteilung des Rechts
	byID := func(uid, id string) string {
		rec := httptest.NewRecorder()
		m.h.MaterialBookPartWeb(rec, req(uid, "/inventory/book/part?id="+url.QueryEscape(id)))
		if rec.Code != http.StatusOK {
			t.Fatalf("?id=: HTTP %d", rec.Code)
		}
		return rec.Body.String()
	}
	if b := byID(m.booker, m.partA); strings.Count(b, `"number":`) != 1 || !strings.Contains(b, `"exact":true`) || !strings.Contains(b, `"qty":5`) {
		t.Errorf("Teil per Kennung: %s", b)
	}
	if b := byID(m.booker, strings.ToUpper(m.partA)); strings.Count(b, `"number":`) != 1 {
		t.Errorf("Teil per Kennung in Großbuchstaben: %s", b)
	}
	if b := byID(m.booker, m.partB); strings.Count(b, `"number":`) != 0 {
		t.Errorf("Teil fremder Abteilung per Kennung: %s", b)
	}
	if b := byID(m.booker, "kein-teil"); strings.Count(b, `"number":`) != 0 {
		t.Errorf("ungültige Kennung: %s", b)
	}
	// Scan: eindeutiger Treffer → buchen nur mit Buchungsrecht, sonst das Teil ansehen
	nobody := m.e.user("mbsc", m.role, false)
	m.e.grant(nobody, "inventory.view", "", true)
	m.e.warm()
	lookup := func(uid, code string) string {
		rec := httptest.NewRecorder()
		m.h.InventoryLookupWeb(rec, req(uid, "/inventory/lookup?code="+url.QueryEscape(code)))
		return rec.Header().Get("Location")
	}
	if loc := lookup(m.boss, "MBA-"+m.e.sfx); !strings.HasPrefix(loc, "/inventory/book?teil="+m.partA) {
		t.Errorf("Scan mit Buchungsrecht: %q", loc)
	}
	if loc := lookup(nobody, "MBA-"+m.e.sfx); loc != "/inventory/"+m.partA+"?tab=stock" {
		t.Errorf("Scan ohne Buchungsrecht: %q", loc)
	}
	if loc := lookup(nobody, "https://pdh.example/inventory/"+m.partA+"/booking?loc="+m.n1); loc != "/inventory/"+m.partA+"?tab=stock" {
		t.Errorf("eigener QR ohne Buchungsrecht: %q", loc)
	}
	if loc := lookup(m.boss, "/inventory/"+m.partA+"?loc="+m.n1); !strings.Contains(loc, "/inventory/book?") || !strings.Contains(loc, "loc="+m.n1) {
		t.Errorf("eigener QR mit Buchungsrecht: %q", loc)
	}
}
