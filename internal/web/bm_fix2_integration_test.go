//go:build integration

// Betriebsmittelausgabe 0.82.141, Nacharbeit der externen Prüfung (Runde 2): Ortsrechte nie „keine Einschränkung“,
// verschobene Orte, Recht am belasteten Ort beim Reservieren für andere, Rückgabe an die Ursprungsorte,
// Abschalten der Ausgabestelle gegen gleichzeitige Reservierung, Migration 274, Kostenstelle aus der Anlage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BMFix2 ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// Punkt 1a: Scheitert die Abfrage der Unterorte, gibt es keine leere Ausschlussliste, sondern einen Fehler.
func TestBMFix2ScopeFailsClosed(t *testing.T) {
	k := newBMKEnv(t)
	req := k.getReq(k.issuer, false)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	req = req.WithContext(ctx)
	if ex, err := k.ctxHandler().bmExcluded(req, k.pointA, "bm.issue"); err == nil {
		t.Errorf("bmExcluded bei Datenbankfehler: keine Fehlermeldung (Ausschlüsse %v)", ex)
	}
	if err := k.ctxHandler().bmScope(req, k.pointA, "bm.issue"); err == nil {
		t.Error("bmScope bei Datenbankfehler: keine Fehlermeldung")
	}
}

// Punkt 1b: Ein Ort, der nach der Rechteprüfung der Anfrage unter die Ausgabestelle verschoben wird, wird nicht belastet.
func TestBMFix2MovedNodeNotCharged(t *testing.T) {
	k, shelf, _ := newFix1Env(t)
	e := k.e
	outside := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ($1, 'lagerort', $2::uuid, $3::uuid) RETURNING id::text`, "BM F2 Draussen "+e.sfx, k.boss, k.deptB)
	t.Cleanup(func() { e.exec(`DELETE FROM spare_part_stock WHERE storage_node_id = $1::uuid`, outside) })
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 9)`, k.partCons, outside)
	req := k.getReq(k.issuer, false)
	h := k.ctxHandler()
	if err := h.bmScope(req, k.pointA, "bm.issue"); err != nil { // Ausschlussliste ohne den späteren Gast
		t.Fatal(err)
	}
	e.exec(`UPDATE storage_nodes SET parent_id = $2::uuid WHERE id = $1::uuid`, outside, k.pointA) // verschoben, danach gebucht
	tg := inventory.BMTarget{PersonID: k.person, CostCenterID: k.kst}
	for _, bookNode := range []string{"", outside} { // automatisch und ausdrücklich
		_, err := k.inv.BMBook(req.Context(), inventory.BMIssue, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 4, BookNodeID: bookNode}}, tg, k.issuer, nil)
		if err == nil {
			t.Errorf("Ausgabe (Ort %q) vom verschobenen fremden Ort wurde gebucht", bookNode)
		}
		if _, err := k.inv.BMReserve(req.Context(), []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 4, BookNodeID: bookNode}}, k.person, time.Now().AddDate(0, 0, 1), k.issuer, nil); err == nil {
			t.Errorf("Reservierung (Ort %q) am verschobenen fremden Ort wurde gebucht", bookNode)
		}
	}
	if k.stock(k.partCons, outside) != 9 {
		t.Errorf("fremder Ort belastet: Bestand %v", k.stock(k.partCons, outside))
	}
	_ = shelf
}

// Punkt 2: Für andere reservieren verlangt am belasteten Unterort bm.issue; für sich selbst genügt bm.order.
func TestBMFix2ReserveForOthersNeedsIssueAtBookingNode(t *testing.T) {
	k, _, foreign := newFix1Env(t) // Regal (A) 3, Fach der Abteilung B darin 5
	both := k.e.user("bmordiss", k.role, false)
	k.e.grant(both, "bm.order", "", true) // bm.order überall (auch B), bm.issue nur in A
	k.e.grant(both, "bm.issue", k.deptA, true)
	k.e.warm()
	reserve := k.h.BMReserveWeb
	if _, er := redirectMsg(t, k.post(both, "/bm/reserve", reserve, k.reserveForm(k.pointA, k.partCons, "4"))); er == "" || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("für andere am Fach ohne bm.issue: %q Fach %v", er, k.stock(k.partCons, foreign))
	}
	f := k.reserveForm(k.pointA, k.partCons, "4")
	f.Set("person", both) // für sich selbst: bm.order in B genügt
	if _, er := redirectMsg(t, k.post(both, "/bm/reserve", reserve, f)); er != "" {
		t.Errorf("für sich selbst: %q", er)
	}
	if k.stock(k.partCons, foreign) != 1 { // 5 − 4: der größte Ort, an dem die Menge reicht
		t.Errorf("für sich selbst sollte auch das Fach der Abteilung B zählen: Fach %v", k.stock(k.partCons, foreign))
	}
}

// Punkt 3: Rückgabe nur an die Ursprungsorte, je Ort höchstens die dort ausgegebene Menge; nie stillschweigend das Hauptlager.
func TestBMFix2ReturnToOriginNodes(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partRet)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3), ($1::uuid, $3::uuid, 5)`, k.partRet, shelf, bin)
	issue, ret := k.h.BMBookWeb(inventory.BMIssue), k.h.BMBookWeb(inventory.BMReturn)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partRet, "7"))); er != "" {
		t.Fatalf("Ausgabe über zwei Orte: %q", er)
	}
	if k.stock(k.partRet, bin) != 0 || k.stock(k.partRet, shelf) != 1 {
		t.Fatalf("Verteilung: Fach %v Regal %v", k.stock(k.partRet, bin), k.stock(k.partRet, shelf))
	}
	rf := func(q string) url.Values {
		return url.Values{"tab": {"start"}, "mode": {"rueckgabe"}, "stelle": {k.pointA}, "person": {k.person}, "r_" + k.partRet + "|" + k.kst + "|": {q}}
	}
	// teilweise: höchstens die ausgegebene Menge je Ort (Fach 5, Regal 2), nichts am Hauptlager
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf("3"))); er != "" {
		t.Fatalf("Teilrückgabe: %q", er)
	}
	backBin, backShelf := k.stock(k.partRet, bin), k.stock(k.partRet, shelf)-1
	if backBin+backShelf != 3 || backBin > 5 || backShelf > 2 || k.stock(k.partRet, k.pointA) != 0 {
		t.Errorf("Teilrückgabe verteilt: Fach +%v Regal +%v Hauptlager %v", backBin, backShelf, k.stock(k.partRet, k.pointA))
	}
	// der Rest: jeder Ort bekommt genau seine Menge zurück
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf("4"))); er != "" {
		t.Fatalf("Rückgabe des Rests: %q", er)
	}
	if k.stock(k.partRet, bin) != 5 || k.stock(k.partRet, shelf) != 3 || k.stock(k.partRet, k.pointA) != 0 {
		t.Errorf("Rest: Fach %v Regal %v Hauptlager %v (erwartet 5, 3, 0)", k.stock(k.partRet, bin), k.stock(k.partRet, shelf), k.stock(k.partRet, k.pointA))
	}
	// Ursprungsort nicht mehr aktiv: ablehnen statt Hauptlager
	f := k.issueForm(k.pointA, k.partRet, "2")
	f.Set("n_"+k.partRet, shelf)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatalf("Ausgabe vom Regal: %q", er)
	}
	e.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, shelf)
	before := k.stock(k.partRet, shelf)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf("2"))); !strings.Contains(er, "lässt sich nicht an die Orte") {
		t.Errorf("Rückgabe an inaktiven Ursprungsort: %q", er)
	}
	if k.stock(k.partRet, k.pointA) != 0 || k.stock(k.partRet, shelf) != before || k.open(k.person, k.partRet) != 2 {
		t.Errorf("trotz Ablehnung gebucht: Hauptlager %v Regal %v offen %v", k.stock(k.partRet, k.pointA), k.stock(k.partRet, shelf), k.open(k.person, k.partRet))
	}
}

// Punkt 4: Abschalten der Ausgabestelle und Reservieren nehmen dieselbe Sperre; eine gerade angelegte (noch nicht
// festgeschriebene) Reservierung wird gezählt.
func TestBMFix2PointOffWaitsForReservation(t *testing.T) {
	k := newBMKEnv(t)
	e := k.e
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `SELECT 1 FROM storage_nodes WHERE id = $1::uuid FOR SHARE`, k.pointA); err != nil { // wie BMReserve
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `INSERT INTO bm_reservations (part_id, storage_node_id, book_node_id, person_id, qty, pickup_on, created_by)
		VALUES ($1::uuid, $2::uuid, $2::uuid, $3::uuid, 1, CURRENT_DATE + 1, $4::uuid)`, k.partCons, k.pointA, k.person, k.boss); err != nil {
		t.Fatal(err)
	}
	type out struct{ er string }
	done := make(chan *out, 1)
	go func() {
		rec := k.post(k.admin, "/bm/point", k.h.BMPointWeb, url.Values{"node": {k.pointA}, "on": {"0"}, "tab": {"stellen"}})
		_, er := redirectMsg(t, rec)
		done <- &out{er}
	}()
	select {
	case <-done:
		t.Fatal("das Abschalten hat nicht auf die laufende Reservierung gewartet")
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-done:
		if !strings.Contains(o.er, "offene Reservierungen") {
			t.Errorf("Abschalten nach der Reservierung: %q", o.er)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Abschalten bleibt hängen")
	}
	var ip bool
	_ = e.pool.QueryRow(e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, k.pointA).Scan(&ip)
	if !ip {
		t.Error("Ausgabestelle trotz Reservierung abgeschaltet")
	}
}

// Punkt 5: Fremdschlüssel werden ausdrücklich auf RESTRICT gesetzt (auch nach einer Fassung mit CASCADE); Terminal-Lager
// und Bezugslager unter demselben Elternort fallen nicht zusammen; die Ansicht zählt die Reservierung.
func TestBMFix2MigrationKeysAndSourceTarget(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	raw := readMigration274(t)
	// frühere Fassung: Schlüssel mit CASCADE
	e.exec(`ALTER TABLE bm_reservations DROP CONSTRAINT IF EXISTS bm_reservations_part_id_fkey,
		ADD CONSTRAINT bm_reservations_part_id_fkey FOREIGN KEY (part_id) REFERENCES spare_parts(id) ON DELETE CASCADE`)
	e.exec(`ALTER TABLE bm_reservations DROP CONSTRAINT IF EXISTS bm_reservations_storage_node_id_fkey,
		ADD CONSTRAINT bm_reservations_storage_node_id_fkey FOREIGN KEY (storage_node_id) REFERENCES storage_nodes(id) ON DELETE CASCADE`)
	// Terminal-Lager am Regal, Bezugslager = Fach darunter (beide Ausgabestellen an Unterorten, beide würden zu pointA)
	e.exec(`UPDATE storage_nodes SET issue_point = true WHERE id = ANY($1::uuid[])`, []string{shelf, bin})
	e.exec(`INSERT INTO bm_stores (storage_node_id, source_node_id) VALUES ($1::uuid, $2::uuid)`, shelf, bin)
	t.Cleanup(func() { e.exec(`DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, shelf) })
	e.exec(raw)
	e.exec(raw) // wiederholbar
	rows, err := e.pool.Query(e.ctx, `SELECT a.attname, c.confdeltype::text FROM pg_constraint c
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.conrelid = 'bm_reservations'::regclass AND c.contype = 'f' AND a.attname IN ('part_id', 'storage_node_id', 'book_node_id')`)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for rows.Next() {
		var col, del string
		if err := rows.Scan(&col, &del); err != nil {
			t.Fatal(err)
		}
		seen++
		if del != "r" {
			t.Errorf("Fremdschlüssel %s: Löschregel %q statt RESTRICT", col, del)
		}
	}
	rows.Close()
	if seen != 3 {
		t.Errorf("Fremdschlüssel gefunden: %d (erwartet 3)", seen)
	}
	var src, dst string
	if err := e.pool.QueryRow(e.ctx, `SELECT storage_node_id::text, COALESCE(source_node_id::text, '') FROM bm_stores WHERE storage_node_id IN ($1::uuid, $2::uuid, $3::uuid)`, shelf, bin, k.pointA).Scan(&dst, &src); err != nil {
		t.Fatalf("Terminal-Lager verschwunden: %v", err)
	}
	if dst == src {
		t.Errorf("Quelle und Ziel fielen zusammen: %s", dst)
	}
	if dst != shelf || src != bin {
		t.Errorf("Terminal-Lager sollte unverändert bleiben (Regal/Fach), ist %s / %s", dst, src)
	}
	// die Ansicht zählt eine Reservierung der Ausgabestelle mit
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "1"))); er != "" {
		t.Fatalf("Reservierung: %q", er)
	}
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM spare_part_reservations WHERE kind = 'bm' AND part_id = $1::uuid`, k.partCons).Scan(&n)
	if n != 1 {
		t.Errorf("Ansicht spare_part_reservations zählt %d Reservierungen (erwartet 1)", n)
	}
}

// Punkt 6: Die Kostenstelle kommt aus der Anlage; eine andere Kostenstelle in der Anfrage wird abgelehnt, eine nicht
// sichtbare Anlage der letzten Ausgabe belegt auch die Kostenstelle nicht vor.
func TestBMFix2CostCenterFromInfra(t *testing.T) {
	k := newBMKEnv(t)
	e := k.e
	cc := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('BF2'||$1::text, 'BM F2', $2::uuid) RETURNING id::text`, e.sfx, k.boss)
	t.Cleanup(func() {
		execFrozen(t, e.pool, `DELETE FROM bm_issues WHERE cost_center_id = $1::uuid`, cc)
		e.exec(`DELETE FROM cost_centers WHERE id = $1::uuid`, cc)
	})
	anl := e.infra("BMF2 Anlage ", k.deptA, "")
	e.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, anl, cc)
	t.Cleanup(func() { // zuerst die Buchungen: eine Anlage mit Lagerbuchungen lässt sich nicht löschen
		if err := testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Parts: []string{k.partCons}}); err != nil {
			t.Error(err)
		}
	})
	issue := k.h.BMBookWeb(inventory.BMIssue)
	f := k.issueForm(k.pointA, k.partCons, "1")
	f.Set("anlage", anl) // Kostenstelle der Anfrage ist k.kst, die der Anlage cc
	before := k.stock(k.partCons, k.pointA)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); !strings.Contains(er, "passt nicht zur gewählten Anlage") || k.stock(k.partCons, k.pointA) != before {
		t.Errorf("fremde Kostenstelle zur Anlage: %q Bestand %v→%v", er, before, k.stock(k.partCons, k.pointA))
	}
	f.Set("kst", cc)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Errorf("passende Kostenstelle: %q", er)
	}
}

// Runde 3, Punkt 1: Das Recht gilt für die ganze Kette – ein erlaubtes Fach unter einem nach der Vorprüfung unter die
// Ausgabestelle verschobenen, gesperrten Regal wird nicht belastet.
func TestBMFix2MovedBranchChain(t *testing.T) {
	k := newBMKEnv(t)
	e := k.e
	blocked := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ($1, 'lagerort', $2::uuid, $3::uuid) RETURNING id::text`, "BM F3 Zweig "+e.sfx, k.boss, k.deptB)
	bin := e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by, department_id) VALUES ($1, 'fach', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "BM F3 Fach "+e.sfx, blocked, k.boss, k.deptA)
	t.Cleanup(func() { e.exec(`DELETE FROM spare_part_stock WHERE storage_node_id = $1::uuid`, bin) })
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partCons) // nur das Fach unter dem Zweig hat Bestand
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 9)`, k.partCons, bin)
	req := k.getReq(k.issuer, false)
	if err := k.ctxHandler().bmScope(req, k.pointA, "bm.issue"); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE storage_nodes SET parent_id = $2::uuid WHERE id = $1::uuid`, blocked, k.pointA)
	tg := inventory.BMTarget{PersonID: k.person, CostCenterID: k.kst}
	for _, bookNode := range []string{"", bin} {
		if _, err := k.inv.BMBook(req.Context(), inventory.BMIssue, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 4, BookNodeID: bookNode}}, tg, k.issuer, nil); err == nil {
			t.Errorf("Ausgabe (Ort %q) unter dem verschobenen gesperrten Zweig wurde gebucht", bookNode)
		}
	}
	if k.stock(k.partCons, bin) != 9 {
		t.Errorf("Fach unter gesperrtem Zweig belastet: %v", k.stock(k.partCons, bin))
	}
}

// Runde 3, Punkt 2: Für andere reservieren braucht am belasteten Ort bm.order UND bm.issue.
func TestBMFix2ReserveForOthersNeedsBothRights(t *testing.T) {
	k, _, foreign := newFix1Env(t) // Regal (A) 3, Fach der Abteilung B darin 5
	u := k.e.user("bmissall", k.role, false)
	k.e.grant(u, "bm.issue", "", true) // bm.issue überall, bm.order nur in A
	k.e.grant(u, "bm.order", k.deptA, true)
	k.e.warm()
	if _, er := redirectMsg(t, k.post(u, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "4"))); er == "" || k.stock(k.partCons, foreign) != 5 {
		t.Errorf("für andere am Fach ohne bm.order: %q Fach %v", er, k.stock(k.partCons, foreign))
	}
}

// Runde 3, Punkt 3: offene Menge je Ursprungsort; ältere Ausgabe an einem gesperrten Ort, jüngere an einem erlaubten –
// der erlaubte Ort bekommt nie mehr zurück, als dort ausgegeben wurde; ein vorgegebener Ort wird gegen die Liste geprüft.
func TestBMFix2ReturnOpenPerOrigin(t *testing.T) {
	k, shelf, blocked := newFix1Env(t) // Regal (A) 3, Fach der Abteilung B (gesperrt für den Ausgebenden) 5
	both := k.e.user("bmbothr", k.role, false)
	k.e.grant(both, "bm.issue", "", true)
	k.e.warm()
	issue, ret := k.h.BMBookWeb(inventory.BMIssue), k.h.BMBookWeb(inventory.BMReturn)
	f := k.issueForm(k.pointA, k.partRet, "2") // ältere Ausgabe am gesperrten Ort
	f.Set("n_"+k.partRet, blocked)
	if _, er := redirectMsg(t, k.post(both, "/bm/issue", issue, f)); er != "" {
		t.Fatal(er)
	}
	f = k.issueForm(k.pointA, k.partRet, "3") // jüngere am erlaubten Ort
	f.Set("n_"+k.partRet, shelf)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatal(er)
	}
	rf := func(q string) url.Values {
		return url.Values{"tab": {"start"}, "mode": {"rueckgabe"}, "stelle": {k.pointA}, "person": {k.person}, "r_" + k.partRet + "|" + k.kst + "|": {q}}
	}
	for i, q := range []string{"2", "1"} { // zwei Rückgaben nacheinander: zusammen genau die Ausgabe am erlaubten Ort
		if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf(q))); er != "" {
			t.Fatalf("Rückgabe %d: %q", i+1, er)
		}
		if k.stock(k.partRet, shelf) > 3 || k.stock(k.partRet, blocked) != 3 {
			t.Fatalf("nach Rückgabe %d: Regal %v gesperrter Ort %v", i+1, k.stock(k.partRet, shelf), k.stock(k.partRet, blocked))
		}
	}
	// der Rest (2) ist nur am gesperrten Ort offen: ablehnen, nichts am Regal oder Lagerort buchen
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf("1"))); !strings.Contains(er, "lässt sich nicht an die Orte") {
		t.Errorf("Rückgabe der Menge vom gesperrten Ort: %q", er)
	}
	if k.stock(k.partRet, shelf) != 3 || k.stock(k.partRet, blocked) != 3 || k.stock(k.partRet, k.pointA) != 0 {
		t.Errorf("trotz Ablehnung gebucht: Regal %v gesperrt %v Lagerort %v", k.stock(k.partRet, shelf), k.stock(k.partRet, blocked), k.stock(k.partRet, k.pointA))
	}
}
// Runde 4: Die Ortsgrenze allein greift – je 2 offen an Regal und Fach, Rückgabe von 3 mit vorgegebenem Fach wird abgelehnt.
func TestBMFix2ReturnRequestedNodeCap(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partRet)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 5), ($1::uuid, $3::uuid, 5)`, k.partRet, shelf, bin)
	issue, ret := k.h.BMBookWeb(inventory.BMIssue), k.h.BMBookWeb(inventory.BMReturn)
	for _, n := range []string{shelf, bin} {
		f := k.issueForm(k.pointA, k.partRet, "2")
		f.Set("n_"+k.partRet, n)
		if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
			t.Fatal(er)
		}
	}
	rf := func(q, node string) url.Values {
		v := url.Values{"tab": {"start"}, "mode": {"rueckgabe"}, "stelle": {k.pointA}, "person": {k.person}, "r_" + k.partRet + "|" + k.kst + "|": {q}}
		v.Set("n_"+k.partRet, node)
		return v
	}
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf("3", bin))); er == "" || k.stock(k.partRet, bin) != 3 || k.stock(k.partRet, shelf) != 3 {
		t.Errorf("3 an das Fach mit 2 offen: %q Fach %v Regal %v", er, k.stock(k.partRet, bin), k.stock(k.partRet, shelf))
	}
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/return", ret, rf("2", bin))); er != "" || k.stock(k.partRet, bin) != 5 || k.stock(k.partRet, shelf) != 3 {
		t.Errorf("2 an das Fach: %q Fach %v Regal %v", er, k.stock(k.partRet, bin), k.stock(k.partRet, shelf))
	}
}

// Runde 4: Altdaten – an einen Ort wurde zuerst zurückgegeben und später von dort ausgegeben: seine offene Menge ist
// rückgabefähig.
func TestBMFix2ReturnLegacyReturnBeforeIssue(t *testing.T) {
	k, shelf, bin := newPlacesEnv(t)
	e := k.e
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, k.partRet)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 5), ($1::uuid, $3::uuid, 5)`, k.partRet, shelf, bin)
	issue, ret := k.h.BMBookWeb(inventory.BMIssue), k.h.BMBookWeb(inventory.BMReturn)
	book := func(h func(http.ResponseWriter, *http.Request), path string, f url.Values) {
		t.Helper()
		f.Del("once")
		if _, er := redirectMsg(t, k.post(k.issuer, path, h, f)); er != "" {
			t.Fatal(er)
		}
	}
	f := k.issueForm(k.pointA, k.partRet, "2")
	f.Set("n_"+k.partRet, bin)
	book(issue, "/bm/issue", f)
	rf := url.Values{"tab": {"start"}, "mode": {"rueckgabe"}, "stelle": {k.pointA}, "person": {k.person}, "r_" + k.partRet + "|" + k.kst + "|": {"2"}}
	book(ret, "/bm/return", rf)
	f = k.issueForm(k.pointA, k.partRet, "3")
	f.Set("n_"+k.partRet, bin)
	book(issue, "/bm/issue", f)
	// die erste Ausgabe liegt zeitlich hinter Rückgabe und zweiter Ausgabe: die Zeilen dieses Ortes beginnen mit einer Rückgabe
	execFrozen(t, e.pool, `UPDATE bm_issues SET created_at = created_at + interval '1 day' WHERE id = (SELECT id FROM bm_issues WHERE person_id = $1::uuid AND part_id = $2::uuid ORDER BY created_at, id LIMIT 1)`, k.person, k.partRet)
	rf.Set("r_"+k.partRet+"|"+k.kst+"|", "3")
	book(ret, "/bm/return", rf)
	if k.stock(k.partRet, bin) != 5 || k.open(k.person, k.partRet) != 0 || k.stock(k.partRet, k.pointA) != 0 {
		t.Errorf("Altdaten-Rückgabe: Fach %v offen %v Lagerort %v", k.stock(k.partRet, bin), k.open(k.person, k.partRet), k.stock(k.partRet, k.pointA))
	}
}

// Runde 4: Fehler beim Lesen der Abteilungen ergibt Ablehnung mit Fehler (nie „erlaubt“).
func TestBMFix2NodeAllowedFailsClosed(t *testing.T) {
	k, shelf, _ := newPlacesEnv(t)
	h := k.ctxHandler()
	if ok, err := h.bmNodeAllowed(k.getReq(k.issuer, false), shelf, []string{"bm.issue"}); !ok || err != nil {
		t.Fatalf("Normalfall: erlaubt %v Fehler %v", ok, err)
	}
	req := k.getReq(k.issuer, false)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	if ok, err := h.bmNodeAllowed(req.WithContext(ctx), shelf, []string{"bm.issue"}); ok || err == nil {
		t.Errorf("bei Lesefehler: erlaubt %v Fehler %v", ok, err)
	}
}
func readMigration274(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "274_bm_reservations.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
