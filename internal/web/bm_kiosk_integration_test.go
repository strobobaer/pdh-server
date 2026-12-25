//go:build integration

// Betriebsmittelausgabe im Kiosk-Stil (0.82.141): Reservierungen, Verfügbarkeit, Rechte, Terminal, Häufigkeit,
// Einmal-Kennung und Kostenstelle aus der Anlage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BMKiosk ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/pkg/testdb"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

type bmkEnv struct {
	*bmEnv
	orderer, approver string
}

func newBMKEnv(t *testing.T) *bmkEnv {
	b := newBMEnv(t)
	k := &bmkEnv{bmEnv: b}
	b.h.infra = infrastructure.NewService(infrastructure.NewRepository(b.e.pool))
	k.orderer = b.e.user("bmord", b.role, false)
	b.e.grant(k.orderer, "bm.order", b.deptA, true)
	b.e.grant(k.orderer, "bm.issue", b.deptA, true) // für andere reservieren nur mit Ausgaberecht an der Stelle
	k.approver = b.e.user("bmapp", b.role, false)
	b.e.grant(k.approver, "bm.approve", b.deptA, true)
	b.e.warm()
	t.Cleanup(func() {
		_, _ = b.e.pool.Exec(b.e.ctx, `DELETE FROM bm_reservations WHERE part_id = ANY($1::uuid[])`, []string{b.partRet, b.partCons})
	})
	return k
}

func (k *bmkEnv) reserveForm(node, part, qty string) url.Values {
	return url.Values{"tab": {"start"}, "mode": {"reservierung"}, "stelle": {node}, "person": {k.person},
		"abholung": {listToday().AddDate(0, 0, 1).Format("2006-01-02")}, "q_" + part: {qty}}
}

func (k *bmkEnv) openReservation(person, part string) (id string, qty float64) {
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT id::text, qty::float8 FROM bm_reservations WHERE person_id = $1::uuid AND part_id = $2::uuid AND status = 'open'`, person, part).Scan(&id, &qty)
	return
}

func (k *bmkEnv) status(id string) string {
	var s string
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT status FROM bm_reservations WHERE id = $1::uuid`, id).Scan(&s)
	return s
}

func (k *bmkEnv) cancel(uid, id string) *httptest.ResponseRecorder {
	return k.post(uid, "/bm/reservation/cancel", k.h.BMReservationCancelWeb, url.Values{"id": {id}})
}

func TestBMKioskReservationLifecycle(t *testing.T) {
	k := newBMKEnv(t)
	reserve := k.h.BMReserveWeb
	issue := k.h.BMBookWeb(inventory.BMIssue)
	// anlegen: Menge wird sofort abgebucht, Bestand = frei verfügbar
	msg, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", reserve, k.reserveForm(k.pointA, k.partCons, "8")))
	if er != "" || !strings.Contains(msg, "reserviert") {
		t.Fatalf("Reservierung: msg %q err %q", msg, er)
	}
	if q := k.stock(k.partCons, k.pointA); q != 2 {
		t.Errorf("Bestand nach Reservierung: %v", q)
	}
	rid, rq := k.openReservation(k.person, k.partCons)
	if rid == "" || rq != 8 {
		t.Fatalf("Reservierung fehlt: %q %v", rid, rq)
	}
	// Verfügbarkeit: eine andere Ausgabe kann die reservierte Menge nicht nehmen
	other := k.e.user("bmoth", k.role, false)
	f := k.issueForm(k.pointA, k.partCons, "5")
	f.Set("person", other)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); !strings.Contains(er, "nicht genug") || k.stock(k.partCons, k.pointA) != 2 {
		t.Errorf("reservierte Menge ausgegeben: %q Bestand %v", er, k.stock(k.partCons, k.pointA))
	}
	// reservierte Menge auch in der Sicht für Lager und Inventur
	var viewQty float64
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT COALESCE(SUM(qty),0)::float8 FROM spare_part_reservations WHERE kind = 'bm' AND part_id = $1::uuid`, k.partCons).Scan(&viewQty)
	if viewQty != 8 {
		t.Errorf("Sicht spare_part_reservations: %v", viewQty)
	}
	// abholen: die Person bekommt die reservierte Menge, Bestand bleibt 2
	pf := k.issueForm(k.pointA, k.partCons, "0")
	pf.Del("q_" + k.partCons)
	pf.Set("res_"+rid, "1")
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, pf)); er != "" {
		t.Fatalf("Abholung: %q", er)
	}
	if k.status(rid) != "picked" || k.stock(k.partCons, k.pointA) != 2 || k.open(k.person, k.partCons) != 8 {
		t.Errorf("nach Abholung: Status %s Bestand %v offen %v", k.status(rid), k.stock(k.partCons, k.pointA), k.open(k.person, k.partCons))
	}
	// eine abgeholte Reservierung lässt sich nicht noch einmal abholen oder stornieren
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, pf)); er == "" {
		t.Error("zweite Abholung wurde nicht abgelehnt")
	}
	if rec := k.cancel(k.approver, rid); rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound {
		t.Logf("Stornierung einer abgeholten Reservierung: HTTP %d", rec.Code)
	}
	if k.status(rid) != "picked" || k.stock(k.partCons, k.pointA) != 2 {
		t.Errorf("abgeholte Reservierung verändert: %s %v", k.status(rid), k.stock(k.partCons, k.pointA))
	}
}

func TestBMKioskReservationCancelAndRights(t *testing.T) {
	k := newBMKEnv(t)
	reserve := k.h.BMReserveWeb
	// ohne bm.order keine Reservierung
	if rec := k.post(k.issuer, "/bm/reserve", reserve, k.reserveForm(k.pointA, k.partCons, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("Reservieren ohne bm.order: HTTP %d", rec.Code)
	}
	// Stelle der anderen Abteilung: auch mit bm.order nicht
	if rec := k.post(k.orderer, "/bm/reserve", reserve, k.reserveForm(k.pointB, k.partCons, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("Reservieren an fremder Stelle: HTTP %d", rec.Code)
	}
	// zu viel
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", reserve, k.reserveForm(k.pointA, k.partCons, "99"))); !strings.Contains(er, "nicht genug") {
		t.Errorf("zu viel reserviert: %q", er)
	}
	// Abholtag in der Vergangenheit
	f := k.reserveForm(k.pointA, k.partCons, "1")
	f.Set("abholung", listToday().AddDate(0, 0, -1).Format("2006-01-02"))
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", reserve, f)); er == "" {
		t.Error("Abholtag in der Vergangenheit angenommen")
	}
	// eine für eine Person angelegte Reservierung: Stornieren nur mit bm.approve (oder die Person mit bm.order)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", reserve, k.reserveForm(k.pointA, k.partCons, "3"))); er != "" {
		t.Fatal(er)
	}
	rid, _ := k.openReservation(k.person, k.partCons)
	if rec := k.cancel(k.issuer, rid); rec.Code != http.StatusForbidden || k.status(rid) != "open" {
		t.Errorf("Stornieren ohne bm.approve: HTTP %d Status %s", rec.Code, k.status(rid))
	}
	third := k.e.user("bmthird", k.role, false) // bm.order, hat sie aber weder angelegt noch ist sie für ihn
	k.e.grant(third, "bm.order", k.deptA, true)
	k.e.warm()
	if rec := k.cancel(third, rid); rec.Code != http.StatusForbidden || k.status(rid) != "open" {
		t.Errorf("fremde Reservierung mit bm.order storniert: HTTP %d Status %s", rec.Code, k.status(rid))
	}
	if msg, er := redirectMsg(t, k.cancel(k.approver, rid)); er != "" || !strings.Contains(msg, "storniert") {
		t.Fatalf("Stornieren mit bm.approve: %q %q", msg, er)
	}
	if k.status(rid) != "cancelled" || k.stock(k.partCons, k.pointA) != 10 {
		t.Errorf("nach Storno: %s Bestand %v", k.status(rid), k.stock(k.partCons, k.pointA))
	}
	// die Person storniert ihre eigene Reservierung (bm.order)
	own := k.reserveForm(k.pointA, k.partCons, "2")
	own.Set("person", k.orderer)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", reserve, own)); er != "" {
		t.Fatal(er)
	}
	rid2, _ := k.openReservation(k.orderer, k.partCons)
	if _, er := redirectMsg(t, k.cancel(k.orderer, rid2)); er != "" || k.status(rid2) != "cancelled" || k.stock(k.partCons, k.pointA) != 10 {
		t.Errorf("eigene Reservierung: %q %s Bestand %v", er, k.status(rid2), k.stock(k.partCons, k.pointA))
	}
}

func TestBMKioskReservationExpires(t *testing.T) {
	k := newBMKEnv(t)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, k.reserveForm(k.pointA, k.partCons, "4"))); er != "" {
		t.Fatal(er)
	}
	rid, _ := k.openReservation(k.person, k.partCons)
	// noch innerhalb der Frist: bleibt
	if n, err := k.h.runBMExpiry(k.e.ctx); err != nil || k.status(rid) != "open" {
		t.Fatalf("zu früh verfallen: n=%d err=%v status=%s", n, err, k.status(rid))
	}
	k.e.exec(`UPDATE bm_reservations SET pickup_on = CURRENT_DATE - 30 WHERE id = $1::uuid`, rid)
	if _, err := k.h.runBMExpiry(k.e.ctx); err != nil {
		t.Fatal(err)
	}
	if k.status(rid) != "expired" || k.stock(k.partCons, k.pointA) != 10 {
		t.Errorf("nach Verfall: %s Bestand %v", k.status(rid), k.stock(k.partCons, k.pointA))
	}
	// Tage einstellen: 1–90
	if _, er := redirectMsg(t, k.post(k.admin, "/bm/settings", k.h.BMSettingsWeb, url.Values{"days": {"0"}})); er == "" {
		t.Error("0 Tage angenommen")
	}
	if _, er := redirectMsg(t, k.post(k.admin, "/bm/settings", k.h.BMSettingsWeb, url.Values{"days": {"3"}})); er != "" || k.h.bmReserveDays(k.e.ctx) != 3 {
		t.Errorf("Tage speichern: %q %d", er, k.h.bmReserveDays(k.e.ctx))
	}
	if rec := k.post(k.issuer, "/bm/settings", k.h.BMSettingsWeb, url.Values{"days": {"5"}}); rec.Code != http.StatusForbidden {
		t.Errorf("Einstellung ohne bm.admin: HTTP %d", rec.Code)
	}
	k.e.exec(`DELETE FROM app_settings WHERE key = $1`, bmReserveDaysKey)
}

func TestBMKioskOnceToken(t *testing.T) {
	k := newBMKEnv(t)
	f := k.reserveForm(k.pointA, k.partCons, "2")
	f.Set("once", "bmk-once-"+k.e.sfx)
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, f)); er != "" {
		t.Fatal(er)
	}
	if _, er := redirectMsg(t, k.post(k.orderer, "/bm/reserve", k.h.BMReserveWeb, f)); !strings.Contains(er, "schon ausgeführt") || k.stock(k.partCons, k.pointA) != 8 {
		t.Errorf("doppelt reserviert: %q Bestand %v", er, k.stock(k.partCons, k.pointA))
	}
	var n int
	_ = k.e.pool.QueryRow(k.e.ctx, `SELECT COUNT(*) FROM bm_reservations WHERE person_id = $1::uuid AND part_id = $2::uuid`, k.person, k.partCons).Scan(&n)
	if n != 1 {
		t.Errorf("Reservierungen: %d", n)
	}
}

// Am Terminal gilt nur das eigene Terminal-Lager.
func TestBMKioskTerminalOnlyOwnStore(t *testing.T) {
	k := newBMKEnv(t)
	term := k.e.user("bmterm", k.role, true)
	k.e.grant(term, "bm.order", "", true)
	k.e.exec(`INSERT INTO terminal_settings (user_id, fn_bm, bm_node_id) VALUES ($1::uuid, true, $2::uuid)
		ON CONFLICT (user_id) DO UPDATE SET fn_bm = true, bm_node_id = EXCLUDED.bm_node_id`, term, k.pointA)
	k.e.warm()
	own, err := k.inv.BMReserve(k.e.ctx, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 1}}, term, listToday().AddDate(0, 0, 1), k.boss, nil)
	if err != nil || len(own) != 1 {
		t.Fatalf("Reservierung am eigenen Lager: %v %v", own, err)
	}
	foreign, err := k.inv.BMReserve(k.e.ctx, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointB, Qty: 1}}, term, listToday().AddDate(0, 0, 1), k.boss, nil)
	if err != nil || len(foreign) != 1 {
		t.Fatalf("Reservierung am fremden Lager: %v %v", foreign, err)
	}
	post := func(path string, h http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode())), &users.User{ID: term, Role: users.Role(k.role), IsSystemUser: true})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	if rec := post("/bm/reservation/cancel", k.h.BMReservationCancelWeb, url.Values{"id": {foreign[0]}}); rec.Code != http.StatusForbidden || k.status(foreign[0]) != "open" {
		t.Errorf("Terminal storniert am fremden Lager: HTTP %d Status %s", rec.Code, k.status(foreign[0]))
	}
	if rec := post("/bm/reservation/cancel", k.h.BMReservationCancelWeb, url.Values{"id": {own[0]}}); rec.Code == http.StatusForbidden || k.status(own[0]) != "cancelled" {
		t.Errorf("Terminal storniert am eigenen Lager: HTTP %d Status %s", rec.Code, k.status(own[0]))
	}
	// Reservieren an der fremden Stelle: Ausgabestelle gehört nicht zum Terminal
	f := k.reserveForm(k.pointB, k.partCons, "1")
	f.Set("once", "bmk-t-"+k.e.sfx)
	if rec := post("/bm/reserve", k.h.BMReserveWeb, f); rec.Code != http.StatusForbidden {
		t.Errorf("Terminal reserviert am fremden Lager: HTTP %d", rec.Code)
	}
}

// „Häufig genutzt“: Zahl der Ausgaben der letzten 90 Tage an dieser Ausgabestelle.
func TestBMKioskFrequencySorting(t *testing.T) {
	k := newBMKEnv(t)
	issue := k.h.BMBookWeb(inventory.BMIssue)
	for i := 0; i < 3; i++ {
		if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partCons, "1"))); er != "" {
			t.Fatal(er)
		}
	}
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, k.issueForm(k.pointA, k.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	// Ausgabe an der anderen Stelle zählt hier nicht
	if _, er := redirectMsg(t, k.post(k.issuerB, "/bm/issue", issue, k.issueForm(k.pointB, k.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	// älter als 90 Tage zählt nicht
	execFrozen(t, k.e.pool, `UPDATE bm_issues SET created_at = NOW() - interval '120 days' WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, k.partRet, k.pointA)
	req := withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=start", nil), &users.User{ID: k.issuer, Role: users.Role(k.role)})
	d := &BMData{Stelle: k.pointA}
	kk := &bmKiosk{Mode: "ausgabe", Step: "2", Basket: map[string]string{}}
	k.h.bmKioskStep2(req, d, kk, func(what string, err error) { t.Fatalf("%s: %v", what, err) })
	if len(kk.Top) != 1 || kk.Top[0].ID != k.partCons || kk.Top[0].Freq != 3 {
		t.Fatalf("Häufig genutzt: %+v", kk.Top)
	}
	if len(kk.All) != 1 || kk.All[0].ID != k.partRet || kk.All[0].Freq != 0 {
		t.Errorf("übrige Artikel: %+v", kk.All)
	}
	// ausverkauft: nicht in „Häufig genutzt“, grau
	k.e.exec(`UPDATE spare_part_stock SET qty = 0 WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, k.partCons, k.pointA)
	kk = &bmKiosk{Mode: "ausgabe", Step: "2", Basket: map[string]string{}}
	k.h.bmKioskStep2(req, d, kk, func(what string, err error) { t.Fatalf("%s: %v", what, err) })
	if len(kk.Top) != 0 {
		t.Errorf("ausverkaufter Artikel in Häufig genutzt: %+v", kk.Top)
	}
	for _, x := range kk.All {
		if x.ID == k.partCons && !x.Out {
			t.Error("ausverkaufter Artikel nicht als nicht vorrätig markiert")
		}
	}
}

// Kostenstelle aus der Anlage: eigene, von der übergeordneten Anlage geerbt, keine vorhanden, Anlage vor Handwahl.
func TestBMKioskCostCenterFromInfra(t *testing.T) {
	k := newBMKEnv(t)
	issue := k.h.BMBookWeb(inventory.BMIssue)
	ccA := k.e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('BMA'||$1::text, 'BM Anlage', $2::uuid) RETURNING id::text`, k.e.sfx, k.boss)
	ccP := k.e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('BMP'||$1::text, 'BM Eltern', $2::uuid) RETURNING id::text`, k.e.sfx, k.boss)
	t.Cleanup(func() {
		_ = testdb.ExecFrozen(k.e.ctx, k.e.pool, `DELETE FROM bm_issues WHERE cost_center_id = ANY($1::uuid[])`, []string{ccA, ccP})
		_, _ = k.e.pool.Exec(k.e.ctx, `UPDATE infrastructure SET cost_center_id = NULL WHERE cost_center_id = ANY($1::uuid[])`, []string{ccA, ccP})
		_, _ = k.e.pool.Exec(k.e.ctx, `DELETE FROM cost_centers WHERE id = ANY($1::uuid[])`, []string{ccA, ccP})
	})
	parent := k.e.infra("BMK Halle ", k.deptA, "")
	child := k.e.infra("BMK Presse ", k.deptA, parent)
	own := k.e.infra("BMK Fräse ", k.deptA, parent)
	k.e.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, parent, ccP)
	k.e.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, own, ccA)
	lastCC := func() string {
		var s string
		_ = k.e.pool.QueryRow(k.e.ctx, `SELECT COALESCE(cost_center_id::text, '') FROM bm_issues ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&s)
		return s
	}
	form := func(anlage, kst string) url.Values {
		f := k.issueForm(k.pointA, k.partCons, "1")
		f.Del("kst")
		if anlage != "" {
			f.Set("anlage", anlage)
		}
		if kst != "" {
			f.Set("kst", kst)
		}
		return f
	}
	// Anlage mit eigener Kostenstelle
	msg, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form(own, "")))
	if er != "" || lastCC() != ccA || !strings.Contains(msg, "BM Anlage") {
		t.Errorf("eigene Kostenstelle: msg %q err %q gebucht %s (erwartet %s)", msg, er, lastCC(), ccA)
	}
	// geerbt von der übergeordneten Anlage
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form(child, ""))); er != "" || lastCC() != ccP {
		t.Errorf("geerbte Kostenstelle: err %q gebucht %s (erwartet %s)", er, lastCC(), ccP)
	}
	// die Kostenstelle kommt aus der Anlage: eine andere Wahl wird abgelehnt (nicht stillschweigend ersetzt) ...
	beforeX := k.stock(k.partCons, k.pointA)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form(own, k.kst))); !strings.Contains(er, "passt nicht zur gewählten Anlage") || k.stock(k.partCons, k.pointA) != beforeX {
		t.Errorf("Anlage mit fremder Kostenstelle: err %q Bestand %v→%v", er, beforeX, k.stock(k.partCons, k.pointA))
	}
	// ... die zur Anlage passende Kostenstelle geht durch
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form(own, ccA))); er != "" || lastCC() != ccA {
		t.Errorf("Anlage mit passender Kostenstelle: err %q gebucht %s", er, lastCC())
	}
	// Anlage ohne Kostenstelle in der ganzen Kette: die Ausgabe geht durch (ohne Kostenstelle) ...
	bare := k.e.infra("BMK Leer ", k.deptA, "")
	before := k.stock(k.partCons, k.pointA)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form(bare, ""))); er != "" || k.stock(k.partCons, k.pointA) != before-1 || lastCC() != "" {
		t.Errorf("Anlage ohne Kostenstelle: %q Bestand %v→%v Kostenstelle %q", er, before, k.stock(k.partCons, k.pointA), lastCC())
	}
	// ... und die Kostenstelle ist dann optional von Hand wählbar
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form(bare, k.kst))); er != "" || lastCC() != k.kst {
		t.Errorf("Anlage ohne Kostenstelle, Handwahl: %q gebucht %s", er, lastCC())
	}
	// weder Anlage noch Kostenstelle: Fehlermeldung, nichts gebucht
	before = k.stock(k.partCons, k.pointA)
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form("", ""))); !strings.Contains(er, "Kostenstelle oder eine Anlage") || k.stock(k.partCons, k.pointA) != before {
		t.Errorf("ohne alles: %q", er)
	} // Handwahl ohne Anlage
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, form("", k.kst))); er != "" || lastCC() != k.kst {
		t.Errorf("Handwahl: %q gebucht %s", er, lastCC())
	}
	// dieselbe Ableitung für Aufrufer des Dienstes (Schnittstelle)
	for anl, want := range map[string]string{own: ccA, child: ccP, bare: ""} {
		got, err := k.inv.InfraCostCenter(k.e.ctx, anl)
		if err != nil || got != want {
			t.Errorf("InfraCostCenter(%s) = %q, %v (erwartet %q)", anl, got, err, want)
		}
	}
	_, err := k.inv.BMBook(k.e.ctx, inventory.BMIssue, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 1}},
		inventory.BMTarget{PersonID: k.person, InfraID: bare}, k.issuer, nil)
	if err != nil {
		t.Errorf("Dienst: Anlage ohne Kostenstelle darf nicht scheitern: %v", err)
	}
	if _, err := k.inv.BMBook(k.e.ctx, inventory.BMIssue, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 1}},
		inventory.BMTarget{PersonID: k.person}, k.issuer, nil); err != inventory.ErrBMNoCostCenter {
		t.Errorf("Dienst ohne Anlage und Kostenstelle: %v", err)
	}
	res, err := k.inv.BMBook(k.e.ctx, inventory.BMIssue, []inventory.BMItem{{PartID: k.partCons, NodeID: k.pointA, Qty: 1}},
		inventory.BMTarget{PersonID: k.person, InfraID: child}, k.issuer, nil)
	if err != nil || len(res) != 1 || res[0].CostCenterID != ccP {
		t.Errorf("Dienst mit geerbter Kostenstelle: %+v %v", res, err)
	}
}
