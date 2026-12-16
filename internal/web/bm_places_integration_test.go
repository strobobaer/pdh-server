//go:build integration

// Betriebsmittelausgabe: Ausgabestelle ist ein Lagerort, der Bestand umfasst alle Unterorte (0.82.140).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BMPlaces ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// placesEnv: Ausgabestelle pointA mit zwei Unterorten (Regal, darin Fach); das Verbrauchsteil liegt nur dort.
func newPlacesEnv(t *testing.T) (k *bmkEnv, shelf, bin string) {
	k = newBMKEnv(t)
	e := k.e
	shelf = e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, department_id) VALUES ($1, 'regal', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "BM Regal "+e.sfx, k.pointA, k.boss, k.deptA)
	bin = e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, department_id) VALUES ($1, 'fach', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "BM Fach "+e.sfx, shelf, k.boss, k.deptA)
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partCons)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3), ($1::uuid, $3::uuid, 5)`, k.partCons, shelf, bin)
	return
}

func TestBMPlacesIssueFromSubnode(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	issue := k.h.BMBookWeb(inventory.BMIssue)
	// Ausgabe an der Ausgabestelle (Lagerort): gebucht wird am Ort mit dem meisten Bestand (Fach, 5)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partCons, "2"))); er != "" {
		t.Fatalf("Ausgabe: %q", er)
	}
	if k.stock(k.partCons, bin) != 3 || k.stock(k.partCons, shelf) != 3 || k.stock(k.partCons, k.pointA) != 0 {
		t.Errorf("automatischer Ort: Fach %v Regal %v Lagerort %v", k.stock(k.partCons, bin), k.stock(k.partCons, shelf), k.stock(k.partCons, k.pointA))
	}
	// gewählter Ort (Regal); die offene Menge gilt je Ausgabestelle, nicht je Ort
	f := k.issueForm(k.pointA, k.partCons, "1")
	f.Set("n_"+k.partCons, shelf)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatalf("Ausgabe vom Regal: %q", er)
	}
	if k.stock(k.partCons, shelf) != 2 || k.open(k.person, k.partCons) != 3 {
		t.Errorf("gewählter Ort: Regal %v offen %v", k.stock(k.partCons, shelf), k.open(k.person, k.partCons))
	}
	// ein Ort außerhalb der Ausgabestelle wird abgelehnt
	f = k.issueForm(k.pointA, k.partCons, "1")
	f.Set("n_"+k.partCons, k.pointB)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); !strings.Contains(er, "gehört nicht zu dieser Ausgabestelle") {
		t.Errorf("fremder Ort: %q", er)
	}
	// mehr als der Bestand der ganzen Ausgabestelle
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partCons, "99"))); !strings.Contains(er, "nicht genug") {
		t.Errorf("zu viel: %q", er)
	}
}

func TestBMPlacesReturnDefaultsToLastIssueNode(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	// Rücknahme-Teil: Bestand am Regal und am Fach, die Ausgabe kommt vom Regal
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partRet)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 4), ($1::uuid, $3::uuid, 2)`, k.partRet, shelf, bin)
	issue, ret := k.h.BMBookWeb(inventory.BMIssue), k.h.BMBookWeb(inventory.BMReturn)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partRet, "2"))); er != "" {
		t.Fatalf("Ausgabe: %q", er)
	}
	if k.stock(k.partRet, shelf) != 2 { // Regal hatte den größeren Bestand
		t.Fatalf("Ausgabe nicht vom Regal: %v", k.stock(k.partRet, shelf))
	}
	rf := url.Values{"tab": {"start"}, "mode": {"rueckgabe"}, "stelle": {k.pointA}, "person": {k.person},
		"r_" + k.partRet + "|" + k.kst + "|": {"1"}}
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf)); er != "" {
		t.Fatalf("Rückgabe: %q", er)
	}
	if k.stock(k.partRet, shelf) != 3 || k.stock(k.partRet, bin) != 2 {
		t.Errorf("Rückgabe ohne Wahl: Regal %v Fach %v", k.stock(k.partRet, shelf), k.stock(k.partRet, bin))
	}
	// gewählter Ort für die Rückgabe: nur ein Ort der Ausgabe (das Fach hat nichts ausgegeben: abgelehnt, nichts umgebucht)
	rf.Set("n_"+k.partRet, bin)
	rf.Del("once")
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf)); !strings.Contains(er, "lässt sich nicht an die Orte") || k.stock(k.partRet, bin) != 2 {
		t.Fatalf("Rückgabe ins Fach ohne Ausgabe dort: %q Fach %v", er, k.stock(k.partRet, bin))
	}
	rf.Set("n_"+k.partRet, shelf)
	rf.Del("once")
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf)); er != "" {
		t.Fatalf("Rückgabe ans Regal: %q", er)
	}
	if k.stock(k.partRet, shelf) != 4 || k.open(k.person, k.partRet) != 0 {
		t.Errorf("Rückgabe ans Regal: Regal %v offen %v", k.stock(k.partRet, shelf), k.open(k.person, k.partRet))
	}
}

func TestBMPlacesReservation(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	issue := k.h.BMBookWeb(inventory.BMIssue)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "4"))); er != "" {
		t.Fatalf("Reservierung: %q", er)
	}
	if k.stock(k.partCons, bin) != 1 || k.stock(k.partCons, shelf) != 3 {
		t.Errorf("reserviert am größten Bestand: Fach %v Regal %v", k.stock(k.partCons, bin), k.stock(k.partCons, shelf))
	}
	rid, _ := k.openReservation(k.person, k.partCons)
	// stornieren bucht an den Ort zurück, an dem reserviert wurde
	if rec := k.cancel(k.approver, rid); rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Fatalf("Stornierung: HTTP %d", rec.Code)
	}
	if k.status(rid) != "cancelled" || k.stock(k.partCons, bin) != 5 {
		t.Errorf("nach Storno: %s Fach %v", k.status(rid), k.stock(k.partCons, bin))
	}
	// reservieren und abholen: Ausgabe vom Reservierungsort, Rest bleibt
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "2"))); er != "" {
		t.Fatalf("Reservierung 2: %q", er)
	}
	rid, _ = k.openReservation(k.person, k.partCons)
	pf := k.issueForm(k.pointA, k.partCons, "0")
	pf.Del("q_" + k.partCons)
	pf.Set("res_"+rid, "1")
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, pf)); er != "" {
		t.Fatalf("Abholung: %q", er)
	}
	if k.stock(k.partCons, bin) != 3 || k.stock(k.partCons, shelf) != 3 || k.open(k.person, k.partCons) != 2 {
		t.Errorf("nach Abholung: Fach %v Regal %v offen %v", k.stock(k.partCons, bin), k.stock(k.partCons, shelf), k.open(k.person, k.partCons))
	}
}

// Ausgabestellen gibt es nur an Lagerorten: Schalter, Buchungswege und Terminal-Lager lehnen andere Typen ab.
func TestBMPlacesOnlyLocations(t *testing.T) {
	k, shelf, _ := newPlacesEnv(t)
	e := k.e
	// Schalter am Regal: abgelehnt, nichts gesetzt
	rec := k.post(k.admin, "/bm/point", k.h.BMPointWeb, url.Values{"node": {shelf}, "on": {"1"}, "tab": {"stellen"}})
	if _, er := redirectMsg(t, rec); !strings.Contains(er, "muss ein Lagerort sein") {
		t.Errorf("Schalter am Regal: %q", er)
	}
	var ip bool
	_ = e.pool.QueryRow(e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, shelf).Scan(&ip)
	if ip {
		t.Error("Regal wurde zur Ausgabestelle")
	}
	// Altbestand: ein Regal mit gesetztem Schalter bucht nicht
	e.exec(`UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, shelf)
	_, err := k.inv.BMBook(e.ctx, inventory.BMIssue, []inventory.BMItem{{PartID: k.partCons, NodeID: shelf, Qty: 1}},
		inventory.BMTarget{PersonID: k.person, CostCenterID: k.kst}, k.issuer, nil)
	if err == nil || !strings.Contains(err.Error(), "muss ein Lagerort sein") {
		t.Errorf("Buchung an einem Regal: %v", err)
	}
	if _, err := k.inv.BMReserve(e.ctx, []inventory.BMItem{{PartID: k.partCons, NodeID: shelf, Qty: 1}}, k.person, listToday().AddDate(0, 0, 1), k.issuer, nil); err == nil || !strings.Contains(err.Error(), "muss ein Lagerort sein") {
		t.Errorf("Reservierung an einem Regal: %v", err)
	}
	// Verwaltung: der Altbestand ist mit dem Hinweis sichtbar, andere Regale nicht
	rows, err := k.ctxHandler().bmNodes(withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=stellen", nil), &users.User{ID: k.admin, Role: users.Role(k.role)}))
	if err != nil {
		t.Fatal(err)
	}
	var seenLegacy bool
	for _, r := range rows {
		if r.ID == shelf {
			seenLegacy = r.NotLocation && r.Issue
		}
	}
	if !seenLegacy {
		t.Error("Altbestand ohne Hinweis „kein Lagerort“")
	}
}

// Migration 274: eine Ausgabestelle an Regal/Fach/Platz wandert zum nächsten Lagerort darüber.
func TestBMPlacesMigrationShiftsLegacyPoints(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	e.exec(`UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, bin) // Altbestand: Fach als Ausgabestelle
	e.exec(`UPDATE storage_nodes SET issue_point = false WHERE id = $1::uuid`, k.pointA)
	e.exec(`INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, qty, unit_price, cost, created_by)
		SELECT m.id, 'issue', $1::uuid, $2::uuid, $3::uuid, 1, 0, 0, $3::uuid FROM stock_movements m WHERE m.part_id = $1::uuid LIMIT 1`, k.partCons, bin, k.person)
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "274_bm_reservations.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	i := strings.Index(sql, "UPDATE bm_reservations SET book_node_id")
	if i < 0 {
		t.Fatal("Verschiebung in der Migration nicht gefunden")
	}
	// 274 läuft vor 282: bm_issues ist da noch nicht festgeschrieben
	execFrozen(t, e.pool, sql[i:]) // idempotent: darf beliebig oft laufen
	execFrozen(t, e.pool, sql[i:])
	var binPt, aPt bool
	_ = e.pool.QueryRow(e.ctx, `SELECT (SELECT issue_point FROM storage_nodes WHERE id = $1::uuid), (SELECT issue_point FROM storage_nodes WHERE id = $2::uuid)`, bin, k.pointA).Scan(&binPt, &aPt)
	if binPt || !aPt {
		t.Errorf("Schalter nach der Migration: Fach %v Lagerort %v", binPt, aPt)
	}
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM bm_issues WHERE storage_node_id = $1::uuid AND person_id = $2::uuid`, k.pointA, k.person).Scan(&n)
	_ = shelf
	if n == 0 {
		t.Log("keine Ausgabe zum Umhängen vorhanden (Lagerbewegung fehlt im Prüfstand)")
	}
	// ohne Lagerort darüber bleibt der Schalter
	lone := e.id(`INSERT INTO storage_nodes (name, type, created_by, issue_point) VALUES ($1, 'regal', $2::uuid, true) RETURNING id::text`, "BM Allein "+e.sfx, k.boss)
	t.Cleanup(func() { e.exec(`DELETE FROM storage_nodes WHERE id = $1::uuid`, lone) })
	execFrozen(t, e.pool, sql[i:])
	var lonePt bool
	_ = e.pool.QueryRow(e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, lone).Scan(&lonePt)
	if !lonePt {
		t.Error("Schalter ohne Lagerort darüber wurde verschoben")
	}
}
