//go:build integration

// Betriebsmittelausgabe (0.82.136) Teil 1: Ausgabe, Rückgabe, Zu- und Abgang, Rechte je Ausgabestelle,
// Einmal-Kennung, Auswertung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BM ./internal/web/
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

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

type bmEnv struct {
	e                            *atEnv
	h                            *Handler
	inv                          *inventory.Service
	role                         string
	deptA, deptB                 string
	pointA, pointB, plain        string // Ausgabestelle A (Abteilung A), Ausgabestelle B, Lagerort ohne Ausgabestelle
	partRet, partCons            string // Rücknahme-Artikel (2,50 €), Verbrauchsartikel (1,00 €)
	kst                          string
	issuer, issuerB, admin, boss string
	person                       string
}

var bmOnceN int

func newBMEnv(t *testing.T) *bmEnv {
	e := newATEnv(t)
	b := &bmEnv{e: e, role: "bmtest" + e.sfx}
	b.deptA, b.deptB = e.dept("BMA"), e.dept("BMB")
	b.boss = e.user("bmboss", b.role, false)
	e.grant(b.boss, "inventory.book", "", true)
	b.issuer = e.user("bmiss", b.role, false)
	e.grant(b.issuer, "bm.issue", b.deptA, true)
	b.issuerB = e.user("bmissb", b.role, false)
	e.grant(b.issuerB, "bm.issue", b.deptB, true)
	b.admin = e.user("bmadm", b.role, false)
	e.grant(b.admin, "bm.admin", "", true)
	b.person = e.user("bmper", b.role, false)
	e.warm()
	node := func(name, dept string, point bool) string {
		return e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, NULLIF($3,'')::uuid, $4) RETURNING id::text`,
			name+e.sfx, b.boss, dept, point)
	}
	b.pointA, b.pointB, b.plain = node("BM Stelle A ", b.deptA, true), node("BM Stelle B ", b.deptB, true), node("BM Regal ", b.deptA, false)
	b.partRet = e.id(`INSERT INTO spare_parts (part_number, name, unit, price, returnable, created_by) VALUES ('BMR-'||$1::text, 'Schürze', 'Stk', 2.50, true, $2::uuid) RETURNING id::text`, e.sfx, b.boss)
	b.partCons = e.id(`INSERT INTO spare_parts (part_number, name, unit, price, returnable, created_by) VALUES ('BMC-'||$1::text, 'Handschuh', 'Paar', 1.00, false, $2::uuid) RETURNING id::text`, e.sfx, b.boss)
	b.kst = e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('BM'||$1::text, 'BM Test', $2::uuid) RETURNING id::text`, e.sfx, b.boss)
	b.inv = inventory.NewService(inventory.NewRepository(e.pool))
	b.h = &Handler{db: e.pool, rbac: e.rb, inv: b.inv, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	for _, p := range []string{b.partRet, b.partCons} {
		for _, n := range []string{b.pointA, b.pointB, b.plain} {
			_, err := b.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: p, Type: inventory.MovementIn, Qty: 10, StorageNodeID: n, Reference: "BM-Start"}, b.boss)
			e.must(err)
		}
	}
	t.Cleanup(func() {
		bg := context.Background()
		parts := []string{b.partRet, b.partCons}
		_ = testdb.ExecFrozen(bg, e.pool, `DELETE FROM bm_issues WHERE part_id = ANY($1::uuid[])`, parts)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: parts})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = ANY($1::uuid[])`, parts)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = ANY($1::uuid[])`, parts)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, []string{b.pointA, b.pointB, b.plain})
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_centers WHERE id = $1::uuid`, b.kst)
		_, _ = e.pool.Exec(bg, `DELETE FROM request_once WHERE path = '/bm'`)
	})
	return b
}

func (b *bmEnv) stock(part, node string) float64 {
	var q float64
	_ = b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE((SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)`, part, node).Scan(&q)
	return q
}

func (b *bmEnv) post(uid, path string, handler http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	if _, ok := form["once"]; !ok {
		bmOnceN++
		form.Set("once", fmt.Sprintf("bm-%s-%d", b.e.sfx, bmOnceN))
	}
	req := withUser(httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role(b.role)})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func (b *bmEnv) issueForm(node, part, qty string) url.Values {
	return url.Values{"tab": {"ausgabe"}, "stelle": {node}, "person": {b.person}, "kst": {b.kst}, "q_" + part: {qty}}
}

func (b *bmEnv) open(person, part string) float64 {
	var q float64
	_ = b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(SUM(CASE kind WHEN 'issue' THEN qty ELSE -qty END), 0)::float8 FROM bm_issues WHERE person_id = $1::uuid AND part_id = $2::uuid`, person, part).Scan(&q)
	return q
}

func TestBMIssueAndReturn(t *testing.T) {
	b := newBMEnv(t)
	issue := b.h.BMBookWeb(inventory.BMIssue)
	ret := b.h.BMBookWeb(inventory.BMReturn)
	// Ausgabe: Bestand sinkt, Kosten = Menge × Preis, Person und Kostenstelle stehen dabei
	msg, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, "3")))
	if er != "" {
		t.Fatalf("Ausgabe: msg %q err %q", msg, er)
	}
	b.asOld(t)
	if q := b.stock(b.partRet, b.pointA); q != 7 {
		t.Errorf("Bestand nach Ausgabe: %v", q)
	}
	var cost, price float64
	var kst string
	if err := b.e.pool.QueryRow(b.e.ctx, `SELECT cost::float8, unit_price::float8, cost_center_id::text FROM bm_issues WHERE person_id = $1::uuid AND part_id = $2::uuid`, b.person, b.partRet).Scan(&cost, &price, &kst); err != nil {
		t.Fatal(err)
	}
	if cost != 7.5 || price != 2.5 || kst != b.kst {
		t.Errorf("bm_issues: Kosten %v Preis %v Kostenstelle %s", cost, price, kst)
	}
	// ohne Kostenstelle und Anlage: abgelehnt, nichts gebucht
	f := b.issueForm(b.pointA, b.partRet, "1")
	f.Del("kst")
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); !strings.Contains(er, "Kostenstelle") || b.stock(b.partRet, b.pointA) != 7 {
		t.Errorf("ohne Ziel: %q Bestand %v", er, b.stock(b.partRet, b.pointA))
	}
	b.asOld(t)
	// zu viel: nichts gebucht (auch die erste Position nicht)
	f = b.issueForm(b.pointA, b.partRet, "1")
	f.Set("q_"+b.partCons, "99")
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); !strings.Contains(er, "nicht genug") || b.stock(b.partRet, b.pointA) != 7 || b.stock(b.partCons, b.pointA) != 10 {
		t.Errorf("zu viel: %q Bestände %v/%v", er, b.stock(b.partRet, b.pointA), b.stock(b.partCons, b.pointA))
	}
	b.asOld(t)
	// Lagerort ohne Ausgabestelle: abgelehnt
	if rec := b.post(b.boss, "/bm/issue", issue, b.issueForm(b.plain, b.partRet, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht bm.issue: HTTP %d", rec.Code)
	}
	b.asOld(t)
	// Rückgabe: höchstens die offene Menge
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, b.issueForm(b.pointA, b.partRet, "4"))); !strings.Contains(er, "nur noch 3") {
		t.Errorf("Rückgabe zu hoch: %q", er)
	}
	msg, er = redirectMsg(t, b.post(b.issuer, "/bm/return", ret, b.issueForm(b.pointA, b.partRet, "2")))
	if er != "" || !strings.Contains(msg, "5,00") || b.stock(b.partRet, b.pointA) != 9 || b.open(b.person, b.partRet) != 1 {
		t.Errorf("Rückgabe: msg %q err %q Bestand %v offen %v", msg, er, b.stock(b.partRet, b.pointA), b.open(b.person, b.partRet))
	}
	// Verbrauchsartikel (ohne Haken „Rücknahme“): keine Rückgabe
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partCons, "2"))); er != "" {
		t.Fatalf("Ausgabe Verbrauchsartikel: %q", er)
	}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, b.issueForm(b.pointA, b.partCons, "1"))); !strings.Contains(er, "Rückgabeartikel") {
		t.Errorf("Rückgabe Verbrauchsartikel: %q", er)
	}
	// dieselbe Einmal-Kennung bucht nur einmal
	f = b.issueForm(b.pointA, b.partCons, "1")
	f.Set("once", "bm-once-"+b.e.sfx)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatalf("erste Ausgabe: %q", er)
	}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); !strings.Contains(er, "schon ausgeführt") || b.stock(b.partCons, b.pointA) != 7 {
		t.Errorf("doppelt: %q Bestand %v", er, b.stock(b.partCons, b.pointA))
	}
	// Rückgabe ohne Kennung (alte Seite): abgelehnt
	f = b.issueForm(b.pointA, b.partRet, "1")
	f.Set("once", "")
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, f)); !strings.Contains(er, "veraltet") {
		t.Errorf("ohne Kennung: %q", er)
	}
}

func TestBMRightsPerPoint(t *testing.T) {
	b := newBMEnv(t)
	issue := b.h.BMBookWeb(inventory.BMIssue)
	// Ausgabestelle B gehört zur Abteilung B: wer nur in A ausgeben darf, bekommt dort 403 – und umgekehrt
	if rec := b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointB, b.partCons, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("Stelle der anderen Abteilung: HTTP %d", rec.Code)
	}
	if rec := b.post(b.issuerB, "/bm/issue", issue, b.issueForm(b.pointA, b.partCons, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("Stelle der anderen Abteilung (B→A): HTTP %d", rec.Code)
	}
	if _, er := redirectMsg(t, b.post(b.issuerB, "/bm/issue", issue, b.issueForm(b.pointB, b.partCons, "1"))); er != "" {
		t.Errorf("eigene Stelle: %q", er)
	}
	// Ausgabestelle festlegen und Rücknahme-Haken nur mit bm.admin
	form := url.Values{"node": {b.plain}, "on": {"1"}}
	if rec := b.post(b.issuer, "/bm/point", b.h.BMPointWeb, form); rec.Code != http.StatusForbidden {
		t.Errorf("Ausgabestelle ohne bm.admin: HTTP %d", rec.Code)
	}
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/point", b.h.BMPointWeb, form)); er != "" {
		t.Fatalf("Ausgabestelle festlegen: %q", er)
	}
	var on bool
	_ = b.e.pool.QueryRow(b.e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, b.plain).Scan(&on)
	if !on {
		t.Error("issue_point nicht gesetzt")
	}
	// Zugang und Abgang ohne Person
	move := url.Values{"tab": {"bestand"}, "stelle": {b.pointA}, "art": {"in"}, "q_" + b.partCons: {"5"}}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/move", b.h.BMMoveWeb, move)); er != "" || b.stock(b.partCons, b.pointA) != 15 {
		t.Errorf("Zugang: %q Bestand %v", er, b.stock(b.partCons, b.pointA))
	}
	move.Set("art", "out")
	move.Set("once", "bm-out-"+b.e.sfx)
	move.Set("q_"+b.partCons, "20")
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/move", b.h.BMMoveWeb, move)); !strings.Contains(er, "nicht genug") || b.stock(b.partCons, b.pointA) != 15 {
		t.Errorf("Abgang zu hoch: %q Bestand %v", er, b.stock(b.partCons, b.pointA))
	}
	// eine Person ohne Ausgabestelle: der Rücknahme-Haken
	rr := url.Values{"on": {"0"}}
	req := withUser(httptest.NewRequest(http.MethodPost, "/bm/part/"+b.partRet+"/returnable", strings.NewReader(rr.Encode())), &users.User{ID: b.issuer, Role: users.Role(b.role)})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withChiParam(req, "id", b.partRet)
	rec := httptest.NewRecorder()
	b.h.BMReturnableWeb(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("Rücknahme-Haken ohne bm.admin: HTTP %d", rec.Code)
	}
}

func TestBMReport(t *testing.T) {
	b := newBMEnv(t)
	issue := b.h.BMBookWeb(inventory.BMIssue)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, "2"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	// die Auswertung zeigt nur Ausgabestellen, an denen die Person Rechte hat
	for _, c := range []struct {
		uid  string
		want int
	}{{b.issuer, 1}, {b.issuerB, 0}} {
		req := withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=auswertung", nil), &users.User{ID: c.uid, Role: users.Role(b.role)})
		d := &BMData{}
		var failed bool
		b.h.bmReport(httptest.NewRecorder(), req, d, func(string, error) { failed = true })
		if failed || len(d.Report) != c.want {
			t.Errorf("Auswertung für %s: %d Zeilen (erwartet %d), Fehler %v", c.uid, len(d.Report), c.want, failed)
		}
		if c.want == 1 && (d.Total != "5,00" || d.Report[0].Cost != "5,00") {
			t.Errorf("Kosten in der Auswertung: gesamt %s, Zeile %s", d.Total, d.Report[0].Cost)
		}
	}
	// CSV
	req := withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=auswertung&export=csv", nil), &users.User{ID: b.issuer, Role: users.Role(b.role)})
	rec := httptest.NewRecorder()
	b.h.bmReport(rec, req, &BMData{}, func(string, error) {})
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") || !strings.Contains(rec.Body.String(), "Schürze") {
		t.Errorf("CSV: %q %q", rec.Header().Get("Content-Type"), rec.Body.String())
	}
}
