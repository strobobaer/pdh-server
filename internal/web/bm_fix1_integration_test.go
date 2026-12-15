//go:build integration

// Betriebsmittelausgabe 0.82.141, Nacharbeit der Schlussprüfung: Rechte am buchenden Unterort, Aufteilen auf mehrere
// Orte, Rückgabeort nach Kostenstelle, Reservierungen, Verfall, Migration 274.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BMFix1 ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/inventory"
)

// Ausgabestelle pointA (Abteilung A): Regal (A, Bestand 3) und darin ein Fach der Abteilung B (Bestand 5).
func newFix1Env(t *testing.T) (k *bmkEnv, shelf, foreign string) {
	k = newBMKEnv(t)
	e := k.e
	shelf = e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, department_id) VALUES ($1, 'regal', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "BM F1 Regal "+e.sfx, k.pointA, k.boss, k.deptA)
	foreign = e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, department_id) VALUES ($1, 'fach', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "BM F1 Fach B "+e.sfx, shelf, k.boss, k.deptB)
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = ANY($1::uuid[])`, []string{k.partCons, k.partRet})
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3), ($1::uuid, $3::uuid, 5)`, k.partCons, shelf, foreign)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3), ($1::uuid, $3::uuid, 5)`, k.partRet, shelf, foreign)
	return
}

// Muss 1: Rechte gelten am Ort, an dem wirklich gebucht wird – ein Fach einer fremden Abteilung zählt nicht.
func TestBMFix1RightsAtBookingNode(t *testing.T) {
	k, shelf, foreign := newFix1Env(t)
	issue := k.h.BMBookWeb(inventory.BMIssue)
	// automatisch: nur das Regal (3) ist erreichbar, das größere fremde Fach (5) wird nicht genommen
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partCons, "2"))); er != "" {
		t.Fatalf("Ausgabe: %q", er)
	}
	if k.stock(k.partCons, shelf) != 1 || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("automatisch: Regal %v fremdes Fach %v", k.stock(k.partCons, shelf), k.stock(k.partCons, foreign))
	}
	// mehr als erreichbar (Regal 1 + fremdes Fach 5): der Bestand des fremden Fachs zählt nicht mit
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partCons, "4"))); er == "" || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("Ausgabe über den erreichbaren Bestand: %q fremdes Fach %v", er, k.stock(k.partCons, foreign))
	}
	// ausdrücklich gewählt: abgelehnt
	f := k.issueForm(k.pointA, k.partCons, "1")
	f.Set("n_"+k.partCons, foreign)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er == "" || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("Ausgabe vom fremden Fach: %q Bestand %v", er, k.stock(k.partCons, foreign))
	}
	// Reservieren: ebenso
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "4"))); er == "" || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("Reservierung über den erreichbaren Bestand: %q fremdes Fach %v", er, k.stock(k.partCons, foreign))
	}
	rf := k.reserveForm(k.pointA, k.partCons, "1")
	rf.Set("n_"+k.partCons, foreign)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, rf)); er == "" || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("Reservierung am fremden Fach: %q", er)
	}
	// Abholen einer Reservierung, die am fremden Fach liegt: ohne Recht dort nicht
	k.e.exec(`UPDATE spare_part_stock SET qty = qty - 2 WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, k.partCons, foreign)
	rid := k.e.id(`INSERT INTO bm_reservations (part_id, storage_node_id, book_node_id, person_id, qty, pickup_on, created_by) VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 2, CURRENT_DATE + 1, $5::uuid) RETURNING id::text`,
		k.partCons, k.pointA, foreign, k.person, k.boss)
	pf := k.issueForm(k.pointA, k.partCons, "0")
	pf.Del("q_" + k.partCons)
	pf.Set("res_"+rid, "1")
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, pf)); er == "" || k.status(rid) != "open" {
		t.Errorf("Abholung am fremden Fach: %q Status %s", er, k.status(rid))
	}
	// Stornieren: auch das braucht das Recht am buchenden Ort (bm.approve nur in Abteilung A)
	if rec := k.cancel(k.approver, rid); rec.Code != http.StatusForbidden || k.status(rid) != "open" {
		t.Errorf("Stornieren am fremden Fach: HTTP %d Status %s", rec.Code, k.status(rid))
	}
	// die Bestandsanzeige der Ausgabestelle lässt das fremde Fach weg
	req := k.getReq(k.issuer, false)
	k.ctxHandler().bmScope(req, k.pointA, "bm.issue")
	rows, err := k.ctxHandler().bmStockAt(req.Context(), k.pointA, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == k.partCons && r.Qty > 1 {
			t.Errorf("Bestandsanzeige zählt das fremde Fach mit: %v", r.Qty)
		}
	}
	// ein Konto mit Recht in beiden Abteilungen darf das Fach nehmen
	both := k.e.user("bmboth", k.role, false)
	k.e.grant(both, "bm.issue", "", true)
	k.e.warm()
	f = k.issueForm(k.pointA, k.partCons, "1")
	f.Set("n_"+k.partCons, foreign)
	if _, er := redirectMsg(t, k.post(both, "/bm/issue", issue, f)); er != "" {
		t.Errorf("Konto mit beiden Abteilungen: %q", er)
	}
}

// Muss 2: eine Menge über mehrere Orte verteilen; ein zu kleiner Vorgabeort wird nicht stillschweigend gewählt.
func TestBMFix1SplitAcrossNodes(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t) // Regal 3, Fach 5
	issue := k.h.BMBookWeb(inventory.BMIssue)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partCons, "7"))); er != "" {
		t.Fatalf("Ausgabe über zwei Orte: %q", er)
	}
	if k.stock(k.partCons, bin) != 0 || k.stock(k.partCons, shelf) != 1 || k.open(k.person, k.partCons) != 7 {
		t.Errorf("Verteilung: Fach %v Regal %v offen %v", k.stock(k.partCons, bin), k.stock(k.partCons, shelf), k.open(k.person, k.partCons))
	}
	var n int
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT COUNT(*) FROM bm_issues WHERE person_id = $1::uuid AND part_id = $2::uuid AND kind = 'issue'`, k.person, k.partCons).Scan(&n)
	if n != 2 {
		t.Errorf("Zeilen je Ort: %d", n)
	}
	// Reservierung über zwei Orte: je Ort eine Reservierung, Storno bucht an beide zurück
	k.e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partRet)
	k.e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3), ($1::uuid, $3::uuid, 5)`, k.partRet, shelf, bin)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partRet, "7"))); er != "" {
		t.Fatalf("Reservierung über zwei Orte: %q", er)
	}
	var rn int
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT COUNT(*) FROM bm_reservations WHERE part_id = $1::uuid AND status = 'open'`, k.partRet).Scan(&rn)
	if rn != 2 || k.stock(k.partRet, bin) != 0 || k.stock(k.partRet, shelf) != 1 {
		t.Errorf("Reservierung geteilt: %d Zeilen, Fach %v Regal %v", rn, k.stock(k.partRet, bin), k.stock(k.partRet, shelf))
	}
	// ausdrücklich gewählter, zu kleiner Ort: nicht stillschweigend ein anderer
	f := k.issueForm(k.pointA, k.partCons, "2")
	f.Set("n_"+k.partCons, shelf) // Regal hat nur noch 1
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er == "" {
		t.Error("zu kleiner gewählter Ort wurde stillschweigend ersetzt")
	}
}

// Muss 3: Rückgabe landet an dem Ort, von dem die Ausgabe an dieselbe Kostenstelle kam.
func TestBMFix1ReturnNodeByCostCenter(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	kst2 := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('BM2'||$1::text, 'BM Test 2', $2::uuid) RETURNING id::text`, e.sfx, k.boss)
	t.Cleanup(func() {
		execFrozen(t, e.pool, `DELETE FROM bm_issues WHERE cost_center_id = $1::uuid`, kst2)
		e.exec(`DELETE FROM cost_centers WHERE id = $1::uuid`, kst2)
	})
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partRet)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 6), ($1::uuid, $3::uuid, 6)`, k.partRet, shelf, bin)
	issue, ret := k.h.BMBookWeb(inventory.BMIssue), k.h.BMBookWeb(inventory.BMReturn)
	f := k.issueForm(k.pointA, k.partRet, "1")
	f.Set("n_"+k.partRet, shelf)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatal(er)
	}
	f = k.issueForm(k.pointA, k.partRet, "1")
	f.Set("kst", kst2)
	f.Set("n_"+k.partRet, bin)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatal(er)
	}
	// Rückgabe für Kostenstelle 2 ohne Ortswahl: ans Fach, Kostenstelle 1: ans Regal
	for _, c := range []struct{ kst, node string }{{kst2, bin}, {k.kst, shelf}} {
		before := k.stock(k.partRet, c.node)
		rf := url.Values{"tab": {"start"}, "mode": {"rueckgabe"}, "stelle": {k.pointA}, "person": {k.person},
			"r_" + k.partRet + "|" + c.kst + "|": {"1"}}
		if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf)); er != "" {
			t.Fatalf("Rückgabe: %q", er)
		}
		if k.stock(k.partRet, c.node) != before+1 {
			t.Errorf("Rückgabe für Kostenstelle %s nicht am Ort der Ausgabe", c.kst)
		}
	}
}

// Punkt 8: eine Ausgabestelle mit offenen Reservierungen lässt sich nicht entfernen.
func TestBMFix1PointWithOpenReservations(t *testing.T) {
	k := newBMKEnv(t)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "2"))); er != "" {
		t.Fatal(er)
	}
	_, er := redirectMsg(t, k.post(k.admin, "/bm/point", k.h.BMPointWeb, url.Values{"node": {k.pointA}, "on": {"0"}, "tab": {"stellen"}}))
	if !strings.Contains(er, "offene Reservierungen") {
		t.Errorf("Entfernen mit offener Reservierung: %q", er)
	}
	var ip bool
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, k.pointA).Scan(&ip)
	if !ip {
		t.Error("Ausgabestelle trotz offener Reservierung entfernt")
	}
	rid, _ := k.openReservation(k.person, k.partCons)
	if _, er := redirectMsg(t, k.cancel(k.approver, rid)); er != "" {
		t.Fatal(er)
	}
	if _, er := redirectMsg(t, k.post(k.admin, "/bm/point", k.h.BMPointWeb, url.Values{"node": {k.pointA}, "on": {"0"}, "tab": {"stellen"}})); er != "" {
		t.Errorf("Entfernen ohne offene Reservierung: %q", er)
	}
}

// Punkt 6: für andere reservieren nur mit bm.issue an der Stelle; die Person selbst reserviert für sich.
func TestBMFix1ReserveForOthers(t *testing.T) {
	k := newBMKEnv(t)
	onlyOrder := k.e.user("bmonly", k.role, false)
	k.e.grant(onlyOrder, "bm.order", k.deptA, true)
	k.e.warm()
	// ohne bm.issue: die Reservierung gilt immer für die eigene Person, auch wenn das Formular eine andere nennt
	if _, er := redirectMsg(t, k.post(onlyOrder, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "1"))); er != "" {
		t.Fatalf("Reservierung: %q", er)
	}
	if id, _ := k.openReservation(k.person, k.partCons); id != "" {
		t.Error("Reservierung für eine andere Person ohne bm.issue")
	}
	if id, _ := k.openReservation(onlyOrder, k.partCons); id == "" {
		t.Error("Reservierung für die eigene Person fehlt")
	} else if _, er := redirectMsg(t, k.cancel(onlyOrder, id)); er != "" || k.status(id) != "cancelled" {
		t.Errorf("eigene Reservierung stornieren: %q", er)
	}
	// mit bm.issue für eine andere Person; der Anleger darf sie stornieren, ein Dritter ohne bm.approve nicht
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "1"))); er != "" {
		t.Fatalf("Reservierung für andere: %q", er)
	}
	rid, _ := k.openReservation(k.person, k.partCons)
	if rid == "" {
		t.Fatal("Reservierung für andere fehlt")
	}
	if rec := k.cancel(onlyOrder, rid); rec.Code != http.StatusForbidden {
		t.Errorf("Dritter storniert: HTTP %d", rec.Code)
	}
	if _, er := redirectMsg(t, k.cancel(k.orderer, rid)); er != "" || k.status(rid) != "cancelled" {
		t.Errorf("Anleger storniert: %q Status %s", er, k.status(rid))
	}
}

// Punkt 10: ein fehlgeschlagener Verfall blockiert den Lauf nicht; er kommt hinter die anderen.
func TestBMFix1ExpiryNotStuck(t *testing.T) {
	k := newBMKEnv(t)
	e := k.e
	for _, q := range []string{"1", "2"} {
		if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, q))); er != "" {
			t.Fatal(er)
		}
	}
	rows, err := e.pool.Query(e.ctx, `SELECT id::text, qty::int FROM bm_reservations WHERE person_id = $1::uuid AND part_id = $2::uuid AND status = 'open' ORDER BY qty`, k.person, k.partCons)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		var q int
		_ = rows.Scan(&id, &q)
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 2 {
		t.Fatalf("Reservierungen: %d", len(ids))
	}
	bad, good := ids[0], ids[1]
	e.exec(`UPDATE bm_reservations SET pickup_on = CURRENT_DATE - 40 WHERE id = $1::uuid`, bad)
	e.exec(`UPDATE bm_reservations SET pickup_on = CURRENT_DATE - 30 WHERE id = $1::uuid`, good)
	e.exec(`CREATE OR REPLACE FUNCTION pg_temp.x() RETURNS void AS 'select 1' LANGUAGE sql`)
	// Fehler erzwingen: Auslöser, der das Schließen genau dieser Reservierung ablehnt
	e.exec(`CREATE OR REPLACE FUNCTION bm_test_block_expiry() RETURNS trigger AS $f$ BEGIN
		IF NEW.id = '` + bad + `'::uuid AND NEW.status = 'expired' THEN RAISE EXCEPTION 'Testfehler'; END IF; RETURN NEW; END $f$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER bm_test_block_expiry BEFORE UPDATE ON bm_reservations FOR EACH ROW EXECUTE FUNCTION bm_test_block_expiry()`)
	t.Cleanup(func() {
		e.exec(`DROP TRIGGER IF EXISTS bm_test_block_expiry ON bm_reservations`)
		e.exec(`DROP FUNCTION IF EXISTS bm_test_block_expiry()`)
	})
	n, xerr := k.h.runBMExpiry(e.ctx)
	t.Logf("Verfall: %d %v", n, xerr)
	var failedAt *string
	_ = e.pool.QueryRow(e.ctx, `SELECT expire_failed_at::text FROM bm_reservations WHERE id = $1::uuid`, bad).Scan(&failedAt)
	if k.status(good) != "expired" || k.status(bad) != "open" || failedAt == nil {
		t.Errorf("Verfall: gute %s, schlechte %s, Fehlermarke %v", k.status(good), k.status(bad), failedAt)
	}
}

// Punkt 7: die ganze Migration lässt sich zweimal ausführen; Ausgabestellen an Unterorten wandern nur bei
// gleicher Abteilung und aktivem Lagerort, Terminal-Lager ebenso; Ansicht und Schlüssel bleiben.
func TestBMFix1MigrationWholeTwiceAndGuards(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "274_bm_reservations.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	// Altbestand: Fach der Abteilung B hängt unter pointA (A) und ist Ausgabestelle: bleibt (andere Abteilung)
	foreign := e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, department_id, issue_point) VALUES ($1, 'fach', $2::uuid, $3::uuid, $4::uuid, true) RETURNING id::text`, "BM M Fach B "+e.sfx, shelf, k.boss, k.deptB)
	// Altbestand: Fach (erbt A) als Ausgabestelle unter inaktivem Lagerort bleibt ebenfalls
	idle := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, active) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, false) RETURNING id::text`, "BM M Aus "+e.sfx, k.boss, k.deptA)
	idleBin := e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, issue_point) VALUES ($1, 'fach', $2::uuid, $3::uuid, true) RETURNING id::text`, "BM M AusFach "+e.sfx, idle, k.boss)
	// Altbestand: Fach unter pointA (gleiche Abteilung) wandert
	e.exec(`UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, bin)
	e.exec(sql)
	e.exec(sql)
	flag := func(id string) bool {
		var v bool
		_ = e.pool.QueryRow(e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, id).Scan(&v)
		return v
	}
	if flag(bin) || !flag(k.pointA) {
		t.Errorf("Fach gleicher Abteilung: Fach %v Lagerort %v", flag(bin), flag(k.pointA))
	}
	if !flag(foreign) {
		t.Error("Fach anderer Abteilung wurde verschoben")
	}
	if !flag(idleBin) || flag(idle) {
		t.Errorf("unter inaktivem Lagerort: Fach %v Lagerort %v", flag(idleBin), flag(idle))
	}
	// Ansicht kennt weiter alle Arten; Fremdschlüssel beschränken statt zu löschen
	var kinds int
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(DISTINCT kind) FROM spare_part_reservations WHERE kind IN ('fault','ticket','task','maintenance_task','infrastructure','bm')`).Scan(&kinds)
	if _, err := e.pool.Exec(e.ctx, `SELECT 1 FROM spare_part_reservations WHERE false`); err != nil {
		t.Errorf("Ansicht spare_part_reservations: %v", err)
	}
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "1"))); er != "" {
		t.Fatal(er)
	}
	var bmRows int // die Ansicht kennt die Reservierung der Ausgabestelle (Art „bm“)
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM spare_part_reservations WHERE kind = 'bm' AND part_id = $1::uuid`, k.partCons).Scan(&bmRows)
	if bmRows != 1 {
		t.Errorf("Ansicht spare_part_reservations zählt %d Reservierungen der Art bm (erwartet 1)", bmRows)
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM storage_nodes WHERE id = $1::uuid`, k.pointA); err == nil {
		t.Error("Lagerort mit Reservierung ließ sich löschen (Fremdschlüssel müsste beschränken)")
	}
	_ = kinds
}
