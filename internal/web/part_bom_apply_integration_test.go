//go:build integration

// Stücklisten im Vorgang (0.82.313): Übernehmen mit und ohne Reservieren, Teilmenge bei Mangel, Freitext als Bedarf,
// Bedarf reservieren und entfernen, Rechte und erledigter Vorgang, Speichern aus dem Vorgang, Löschen von Teil, Stückliste
// und Vorgang.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BomApply ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// bomApplyServer: die Wege des Kastens hinter Anmeldung und Rechte-Sperre wie im Programm.
func (e *matEnv) bomApplyServer() http.Handler {
	h := e.h
	rt := chi.NewRouter()
	rt.Use(NonCanonicalUUIDPathMiddleware, h.PermissionGateMiddleware, h.ArchivedWriteGuard)
	rt.With(h.authMiddleware).Get("/inventory/boms/card/{type}/{id}", h.BomCard)
	rt.With(h.authMiddleware).Post("/inventory/boms/apply", h.BomApply)
	rt.With(h.authMiddleware).Post("/inventory/boms/from-record", h.BomFromRecord)
	rt.With(h.authMiddleware).Post("/inventory/boms/needs/{nid}/reserve", h.BomNeedReserve)
	rt.With(h.authMiddleware).Post("/inventory/boms/needs/{nid}/delete", h.BomNeedDelete)
	return rt
}

func (e *matEnv) bomForm(srv http.Handler, uid, method, path string, f url.Values) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	var r *http.Request
	if f != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.AddCookie(e.cookie(uid))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w, m
}

func (e *matEnv) bomItem(bom string, pos int, part, number, name string, qty float64) {
	e.t.Helper()
	if part != "" {
		e.exec(`INSERT INTO part_bom_items (bom_id, pos, part_id, free_number, free_name, qty, unit)
			SELECT $1::uuid, $2, id, part_number, name, $4, 'Stk' FROM spare_parts WHERE id = $3::uuid`, bom, pos, part, qty)
		return
	}
	e.exec(`INSERT INTO part_bom_items (bom_id, pos, free_number, free_name, qty, unit) VALUES ($1::uuid, $2, $3, $4, $5, 'Stk')`, bom, pos, number, name, qty)
}

func (e *matEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *matEnv) needQty(kind, ref, where string, args ...any) float64 {
	e.t.Helper()
	var q float64
	a := append([]any{kind, ref}, args...)
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(sum(qty), 0)::float8 FROM record_part_needs WHERE kind = $1 AND ref_id = $2::uuid AND `+where, a...).Scan(&q))
	return q
}

func TestBomApply(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM part_boms WHERE name LIKE '%' || $1`, e.sfx)
	})
	srv := e.bomApplyServer()
	tech := e.person("bat", "inventory.view", "inventory.bom")
	fremd := e.person("baf", "inventory.view")
	root := e.node("BA-Lager ", "lagerort", "", "")
	fach := e.node("BA-Fach ", "fach", root, "")
	p1 := e.part("BA-P1 ", "")
	p2 := e.part("BA-P2 ", "")
	e.stock(p1, fach, 10)
	e.stock(p2, fach, 3)
	e.warm()

	bom := e.id(`INSERT INTO part_boms (name) VALUES ('Satz ' || $1::text) RETURNING id::text`, e.sfx)
	e.bomItem(bom, 1, p1, "", "", 4)
	e.bomItem(bom, 2, p2, "", "", 5)
	e.bomItem(bom, 3, "", "FR-1", "Dichtung frei", 2)
	k := matKinds[0] // Störung
	fault := e.record(k, "", tech)

	apply := func(uid, rec string, f url.Values) (*httptest.ResponseRecorder, map[string]any) {
		v := url.Values{"type": {"fault"}, "id": {rec}, "bom": {bom}}
		for key, val := range f {
			v[key] = val
		}
		return e.bomForm(srv, uid, "POST", "/inventory/boms/apply", v)
	}

	// Fremde Person ohne Bezug zum Vorgang darf nichts übernehmen
	if w, _ := apply(fremd, fault, url.Values{"reserve": {"1"}}); w.Code != http.StatusForbidden {
		t.Errorf("Person ohne Bezug: %d %s", w.Code, w.Body.String())
	}
	if e.stockAt(p1, fach) != 10 {
		t.Error("Bestand nach verweigertem Übernehmen verändert")
	}
	// Übernehmen mit Reservieren: P1 ganz, P2 nur 3 von 5, Freitext als Bedarf
	w, m := apply(tech, fault, url.Values{"reserve": {"1"}})
	if w.Code != 200 || m["success"] != true {
		t.Fatalf("übernehmen: %d %s", w.Code, w.Body.String())
	}
	if q := e.stockAt(p1, fach); q != 6 {
		t.Errorf("Bestand P1 %v, erwartet 6", q)
	}
	if q := e.stockAt(p2, fach); q != 0 {
		t.Errorf("Bestand P2 %v, erwartet 0", q)
	}
	if n := e.pendingCount(k, fault); n != 2 {
		t.Errorf("Reservierungen am Vorgang: %d, erwartet 2", n)
	}
	if q := e.needQty("fault", fault, `part_id = $3::uuid`, p2); q != 2 {
		t.Errorf("Bedarf P2 %v, erwartet 2", q)
	}
	if q := e.needQty("fault", fault, `part_id IS NULL AND free_number = 'FR-1'`); q != 2 {
		t.Errorf("Bedarf Freitext %v, erwartet 2", q)
	}
	if q := e.needQty("fault", fault, `part_id = $3::uuid`, p1); q != 0 {
		t.Errorf("Bedarf P1 %v, erwartet 0", q)
	}
	// Karte zeigt die Bedarfe
	if w, _ := e.bomForm(srv, tech, "GET", "/inventory/boms/card/fault/"+fault, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Dichtung frei") || !strings.Contains(w.Body.String(), "nicht im Lager") {
		t.Errorf("Karte: %d %s", w.Code, w.Body.String())
	}
	// Wieder übernehmen ohne Reservieren, Faktor 2: nur Bedarf, Hinweis, Mengen addiert
	w, m = apply(tech, fault, url.Values{"factor": {"2"}})
	if w.Code != 200 || m["repeat"] != true {
		t.Fatalf("zweites Übernehmen: %d %s", w.Code, w.Body.String())
	}
	if q := e.needQty("fault", fault, `part_id = $3::uuid`, p1); q != 8 {
		t.Errorf("Bedarf P1 %v, erwartet 8", q)
	}
	if q := e.needQty("fault", fault, `part_id = $3::uuid`, p2); q != 12 {
		t.Errorf("Bedarf P2 %v, erwartet 12", q)
	}
	if q := e.needQty("fault", fault, `part_id IS NULL`); q != 6 {
		t.Errorf("Bedarf Freitext %v, erwartet 6", q)
	}
	if e.stockAt(p1, fach) != 6 {
		t.Error("Übernehmen ohne Reservieren hat gebucht")
	}
	if n := e.count(`SELECT count(*) FROM part_bom_uses WHERE ref_id = $1::uuid AND kind = 'fault'`, fault); n != 2 {
		t.Errorf("Verlauf: %d Einträge, erwartet 2", n)
	}
	// Bedarf reservieren: P2 hat keinen Bestand → nichts, Bedarf bleibt
	need2 := e.id(`SELECT id::text FROM record_part_needs WHERE ref_id = $1::uuid AND part_id = $2::uuid`, fault, p2)
	w, m = e.bomForm(srv, tech, "POST", "/inventory/boms/needs/"+need2+"/reserve", url.Values{})
	if w.Code != 200 || m["success"] != false {
		t.Errorf("Bedarf ohne Bestand: %d %s", w.Code, w.Body.String())
	}
	e.exec(`DELETE FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, p2, fach)
	e.stock(p2, fach, 5) // jetzt 5 da
	w, m = e.bomForm(srv, tech, "POST", "/inventory/boms/needs/"+need2+"/reserve", url.Values{})
	if w.Code != 200 || m["success"] != true || e.stockAt(p2, fach) != 0 {
		t.Errorf("Bedarf teilweise: %d %s, Bestand %v", w.Code, w.Body.String(), e.stockAt(p2, fach))
	}
	if q := e.needQty("fault", fault, `part_id = $3::uuid`, p2); q != 7 {
		t.Errorf("Bedarf P2 nach Teilreservierung %v, erwartet 7", q)
	}
	// Freitext lässt sich nicht reservieren
	needF := e.id(`SELECT id::text FROM record_part_needs WHERE ref_id = $1::uuid AND part_id IS NULL`, fault)
	if w, _ := e.bomForm(srv, tech, "POST", "/inventory/boms/needs/"+needF+"/reserve", url.Values{}); w.Code != http.StatusBadRequest {
		t.Errorf("Freitext reservieren: %d", w.Code)
	}
	// Bedarf entfernen: fremde Person nicht, Beteiligte ja
	if w, _ := e.bomForm(srv, fremd, "POST", "/inventory/boms/needs/"+needF+"/delete", url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Bedarf entfernen ohne Bezug: %d", w.Code)
	}
	if w, _ := e.bomForm(srv, tech, "POST", "/inventory/boms/needs/"+needF+"/delete", url.Values{}); w.Code != 200 {
		t.Errorf("Bedarf entfernen: %d %s", w.Code, w.Body.String())
	}
	// Stückliste aus dem Vorgang speichern: braucht inventory.bom
	save := url.Values{"type": {"fault"}, "id": {fault}, "name": {"Aus Vorgang " + e.sfx}}
	if w, _ := e.bomForm(srv, fremd, "POST", "/inventory/boms/from-record", save); w.Code != http.StatusForbidden {
		t.Errorf("speichern ohne inventory.bom: %d", w.Code)
	}
	w, m = e.bomForm(srv, tech, "POST", "/inventory/boms/from-record", save)
	if w.Code != 200 || m["success"] != true {
		t.Fatalf("speichern: %d %s", w.Code, w.Body.String())
	}
	nb := m["bom"].(string)
	if n := e.count(`SELECT count(*) FROM part_bom_items WHERE bom_id = $1::uuid`, nb); n < 2 {
		t.Errorf("gespeicherte Stückliste hat %d Positionen", n)
	}
	// Stückliste löschen: Bedarf bleibt, Verweis ist leer
	e.exec(`DELETE FROM part_boms WHERE id = $1::uuid`, bom)
	if n := e.count(`SELECT count(*) FROM record_part_needs WHERE ref_id = $1::uuid AND bom_id IS NOT NULL`, fault); n != 0 {
		t.Errorf("Bedarf verweist noch auf die gelöschte Stückliste (%d)", n)
	}
	if n := e.count(`SELECT count(*) FROM record_part_needs WHERE ref_id = $1::uuid`, fault); n == 0 {
		t.Error("Bedarf ging mit der Stückliste verloren")
	}
	// Erledigter Vorgang: nicht mehr übernehmen
	bom2 := e.id(`INSERT INTO part_boms (name) VALUES ('Zwei ' || $1::text) RETURNING id::text`, e.sfx)
	e.bomItem(bom2, 1, p1, "", "", 1)
	e.exec(`UPDATE faults SET status = 'resolved' WHERE id = $1::uuid`, fault)
	w, _ = e.bomForm(srv, tech, "POST", "/inventory/boms/apply", url.Values{"type": {"fault"}, "id": {fault}, "bom": {bom2}, "reserve": {"1"}})
	if w.Code == 200 {
		t.Errorf("erledigter Vorgang: Übernehmen ging durch: %s", w.Body.String())
	}
	// Vorgang löschen räumt Bedarf und Verlauf mit auf
	other := e.record(k, "", tech) // ohne Buchungen: lässt sich löschen
	if w, _ := e.bomForm(srv, tech, "POST", "/inventory/boms/apply", url.Values{"type": {"fault"}, "id": {other}, "bom": {bom2}}); w.Code != 200 {
		t.Fatalf("zweiter Vorgang: %d %s", w.Code, w.Body.String())
	}
	if n := e.count(`SELECT count(*) FROM record_part_needs WHERE ref_id = $1::uuid`, other); n != 1 {
		t.Fatalf("Bedarf am zweiten Vorgang: %d", n)
	}
	e.exec(`DELETE FROM faults WHERE id = $1::uuid`, other)
	if n := e.count(`SELECT (SELECT count(*) FROM record_part_needs WHERE ref_id = $1::uuid) + (SELECT count(*) FROM part_bom_uses WHERE ref_id = $1::uuid)`, other); n != 0 {
		t.Errorf("nach dem Löschen des Vorgangs bleiben %d Zeilen", n)
	}
}

func TestBomApplyVisibilityAndDeletedPart(t *testing.T) {
	e := newMatEnv(t)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM part_boms WHERE name LIKE '%' || $1`, e.sfx)
	})
	srv := e.bomApplyServer()
	viewA := e.person("bva", "inventory.view@"+e.dA)
	root := e.node("BV-Lager ", "lagerort", "", "")
	fach := e.node("BV-Fach ", "fach", root, "")
	p := e.part("BV-P ", "")
	e.stock(p, fach, 4)
	e.warm()
	bB := e.id(`INSERT INTO part_boms (name, department_id) VALUES ('Fremd ' || $1::text, $2::uuid) RETURNING id::text`, e.sfx, e.dB)
	e.bomItem(bB, 1, p, "", "", 1)
	bFree := e.id(`INSERT INTO part_boms (name) VALUES ('Frei ' || $1::text) RETURNING id::text`, e.sfx)
	e.bomItem(bFree, 1, p, "", "", 1)
	e.bomItem(bFree, 2, "", "X-9", "Teil unbekannt", 3)
	k := matKinds[1] // Ticket
	tk := e.record(k, "", viewA)

	// Stückliste einer fremden Abteilung: wie unbekannt
	w, _ := e.bomForm(srv, viewA, "POST", "/inventory/boms/apply", url.Values{"type": {"ticket"}, "id": {tk}, "bom": {bB}, "reserve": {"1"}})
	if w.Code != http.StatusNotFound {
		t.Errorf("fremde Stückliste: %d %s", w.Code, w.Body.String())
	}
	// Die Liste der Karte zeigt sie nicht
	w, _ = e.bomForm(srv, viewA, "GET", "/inventory/boms/card/ticket/"+tk, nil)
	if strings.Contains(w.Body.String(), "Fremd "+e.sfx) || !strings.Contains(w.Body.String(), "Frei "+e.sfx) {
		t.Errorf("Karte zeigt falsche Stücklisten: %d", w.Code)
	}
	// Nur Bedarf, dann das Teil löschen: Bedarf bleibt als Freitext stehen
	w, _ = e.bomForm(srv, viewA, "POST", "/inventory/boms/apply", url.Values{"type": {"ticket"}, "id": {tk}, "bom": {bFree}})
	if w.Code != 200 {
		t.Fatalf("übernehmen: %d %s", w.Code, w.Body.String())
	}
	e.exec(`DELETE FROM part_bom_items WHERE part_id = $1::uuid`, p)
	e.exec(`UPDATE record_part_needs SET part_id = NULL WHERE part_id = $1::uuid`, p) // wie ON DELETE SET NULL, ohne Bestandsbewegungen zu löschen
	if n := e.count(`SELECT count(*) FROM record_part_needs WHERE ref_id = $1::uuid AND part_id IS NULL AND free_name <> ''`, tk); n != 2 {
		t.Errorf("Bedarfe als Freitext: %d, erwartet 2", n)
	}
	// Zu großer Faktor, unbekannte Stückliste
	if w, _ := e.bomForm(srv, viewA, "POST", "/inventory/boms/apply", url.Values{"type": {"ticket"}, "id": {tk}, "bom": {bFree}, "factor": {"0"}}); w.Code != http.StatusBadRequest {
		t.Errorf("Faktor 0: %d", w.Code)
	}
	if w, _ := e.bomForm(srv, viewA, "POST", "/inventory/boms/apply", url.Values{"type": {"ticket"}, "id": {tk}, "bom": {"00000000-0000-4000-8000-000000000000"}}); w.Code != http.StatusNotFound {
		t.Errorf("unbekannte Stückliste: %d", w.Code)
	}
}
