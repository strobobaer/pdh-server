//go:build integration

// Ersatzteile in der PDH-App: Lageransicht und Buchen gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppStock ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

type appStockEnv struct {
	*appWorkEnv
	parts, nodes []string
}

func newAppStockEnv(t *testing.T, perms ...string) *appStockEnv {
	s := &appStockEnv{appWorkEnv: newAppLibraryEnv(t)}
	s.h.inv = inventory.NewService(inventory.NewRepository(s.pool))
	r := s.router.(interface {
		http.Handler
		Get(string, http.HandlerFunc)
		Post(string, http.HandlerFunc)
	})
	auth := func(h http.HandlerFunc) http.HandlerFunc { return s.h.AppAuth(h).ServeHTTP }
	r.Get("/api/app/v1/stock/places", auth(s.h.AppStockPlacesAPI))
	r.Get("/api/app/v1/stock/places/{id}", auth(s.h.AppStockPlaceAPI))
	r.Get("/api/app/v1/stock/targets", auth(s.h.AppStockTargetsAPI))
	r.Get("/api/app/v1/stock/parts", auth(s.h.AppStockPartsAPI))
	r.Get("/api/app/v1/stock/refs", auth(s.h.AppStockRefsAPI))
	r.Post("/api/app/v1/stock/bookings", auth(s.h.AppWrite(http.HandlerFunc(s.h.AppStockBookAPI)).ServeHTTP))
	s.deny(append([]string{"inventory.book", "inventory.correct"}, inventoryPagePerms...)...)
	if len(perms) > 0 {
		s.allow(perms...)
	}
	t.Cleanup(func() {
		bg := context.Background()
		// Lagerbuchungen sind festgeschrieben: Aufräumen nur über den gemeinsamen Helfer
		if err := testdb.PurgeStock(bg, s.pool, testdb.Scope{Parts: s.parts}); err != nil {
			t.Errorf("Lagerbuchungen aufräumen: %v", err)
		}
		tx, err := s.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		for _, id := range s.parts {
			_, _ = tx.Exec(bg, `DELETE FROM fault_pending_parts WHERE part_id = $1::uuid`, id)
			_, _ = tx.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, id)
			_, _ = tx.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, id)
		}
		for i := len(s.nodes) - 1; i >= 0; i-- {
			_, _ = tx.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, s.nodes[i])
		}
		if err := tx.Commit(bg); err != nil {
			t.Logf("aufräumen: %v", err)
		}
	})
	return s
}

func (s *appStockEnv) node(name, typ, parent, dept string) string {
	s.t.Helper()
	id := s.id(`INSERT INTO storage_nodes (name, type, parent_id, department_id, created_by)
		VALUES ($1 || $2::text, $3::storage_node_type, NULLIF($4,'')::uuid, NULLIF($5,'')::uuid, $6::uuid) RETURNING id::text`,
		name, s.sfx, typ, parent, dept, s.other)
	s.nodes = append(s.nodes, id)
	return id
}

func (s *appStockEnv) part(name, node string, qty float64) string {
	s.t.Helper()
	id := s.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ($1 || $2::text, $1 || $2::text, 'Stk', $3::uuid) RETURNING id::text`, name, s.sfx, s.other)
	s.parts = append(s.parts, id)
	if node != "" {
		if _, err := s.h.inv.BookBatch(s.ctx, []inventory.BatchItem{{Move: &inventory.BookMovementInput{PartID: id, Type: inventory.MovementIn, Qty: qty, StorageNodeID: node}}}, s.other); err != nil {
			s.t.Fatal(err)
		}
	}
	return id
}

func (s *appStockEnv) qty(part, node string) float64 {
	s.t.Helper()
	var q float64
	s.must(s.pool.QueryRow(s.ctx, `SELECT COALESCE((SELECT qty FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)::float8`, part, node).Scan(&q))
	return q
}

func (s *appStockEnv) book(want int, body map[string]any, once string) string {
	s.t.Helper()
	rec, m := s.post("/api/app/v1/stock/bookings", body, once)
	if rec.Code != want {
		s.t.Fatalf("buchen %v: %d statt %d: %v", body, rec.Code, want, m)
	}
	return fmt.Sprint(m["message"], m["error"])
}

func appPos(part, place, qty string) []map[string]string {
	return []map[string]string{{"part": part, "place": place, "qty": qty}}
}

func TestAppStockRightsAndTree(t *testing.T) {
	s := newAppStockEnv(t)
	for _, p := range []string{"stock/places", "stock/places/ohne", "stock/targets?art=in", "stock/parts?art=out&q=xx", "stock/refs"} {
		s.lib(p, 403)
	}
	s.book(403, map[string]any{"art": "in"}, "")
	me := s.lib("me", 200)["stock"].(map[string]any)
	if me["view"] != false || len(me["arts"].([]any)) != 0 {
		t.Errorf("ohne Recht: %v", me)
	}
	s.allow("inventory.view")
	s.lib("stock/targets?art=in", 403) // ansehen heißt nicht buchen
	hall := s.node("Halle ", "lagerort", "", "")
	shelf := s.node("Regal ", "regal", hall, "")
	a, b := s.part("Lager A ", shelf, 5), s.part("Lager B ", hall, 1)
	c := s.part("Lager C ", "", 0)
	places := map[string]map[string]any{}
	for _, x := range s.lib("stock/places", 200)["items"].([]any) {
		m := x.(map[string]any)
		places[m["id"].(string)] = m
	}
	if places[hall]["parts"] != 2.0 || places[shelf]["parts"] != 1.0 || places[shelf]["parent"] != hall || places[shelf]["type_label"] != "Regal" {
		t.Errorf("orte: %v / %v", places[hall], places[shelf])
	}
	at := fmt.Sprint(s.lib("stock/places/"+hall, 200))
	if !strings.Contains(at, b) || strings.Contains(at, a) || !strings.Contains(at, "below:[map[") {
		t.Errorf("teile in der halle: %s", at)
	}
	if none := fmt.Sprint(s.lib("stock/places/ohne", 200)); !strings.Contains(none, c) || strings.Contains(none, a) {
		t.Errorf("ohne lagerort: %s", none)
	}
	s.lib("stock/places/"+a, 404)
	s.lib("stock/places/x", 404)
}

func TestAppStockForeignPlace(t *testing.T) {
	s := newAppStockEnv(t)
	dA, dB := s.dept("SA"), s.dept("SB")
	own, foreign := s.node("Eigen ", "lagerort", "", dA), s.node("Fremd ", "lagerort", "", dB)
	s.part("NurFremd ", foreign, 3)
	p := s.part("Teil ", own, 3)
	s.deptUser(dA)
	for _, k := range []string{"inventory.view", "inventory.book"} {
		s.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, s.uid, k)
		s.grant(s.uid, k, dA, true)
	}
	s.warm()
	if all := fmt.Sprint(s.lib("stock/places", 200), s.lib("stock/targets?art=in", 200)); !strings.Contains(all, own) || strings.Contains(all, foreign) {
		t.Error("fremder Ort sichtbar oder eigener fehlt")
	}
	s.lib("stock/places/"+foreign, 404)
	s.book(422, map[string]any{"art": "in", "items": appPos(p, foreign, "1")}, "")
	if s.qty(p, foreign) != 0 {
		t.Error("am fremden Ort gebucht")
	}
	s.book(200, map[string]any{"art": "in", "items": appPos(p, own, "1")}, "")
}

func TestAppStockBook(t *testing.T) {
	s := newAppStockEnv(t, "inventory.view", "inventory.book")
	n1 := s.node("Halle ", "lagerort", "", "")
	p := s.part("Dichtung ", n1, 5)
	fault := s.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ($1, 'x', 'high', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, s.title("Leck"), s.infra, s.uid)
	ref := "fault:" + fault

	// suchen: Text, Etikett mit Ort, Kennung
	for _, q := range []string{"q=" + url.QueryEscape("dichtung "+s.sfx), "code=" + url.QueryEscape("https://x/inventory/"+p+"/booking?loc="+n1), "id=" + p} {
		if m := fmt.Sprint(s.lib("stock/parts?art=out&"+q, 200)); !strings.Contains(m, p) || !strings.Contains(m, "qty:5") {
			t.Errorf("%s: %s", q, m)
		}
	}
	if m := fmt.Sprint(s.lib("stock/refs?art=out&q="+url.QueryEscape(s.sfx), 200)); !strings.Contains(m, ref) {
		t.Errorf("bezug fehlt: %s", m)
	}

	// Entnahme; dieselbe Kennung noch einmal bucht nichts
	once := s.once()
	out := map[string]any{"art": "out", "ref": ref, "items": appPos(p, n1, "1,5")}
	s.book(200, out, once)
	s.book(200, out, once)
	if q := s.qty(p, n1); q != 3.5 {
		t.Errorf("nach Entnahme und Wiederholung: %v", q)
	}
	var moves int
	s.must(s.pool.QueryRow(s.ctx, `SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid AND fault_id = $2::uuid AND created_by = $3::uuid`, p, fault, s.uid).Scan(&moves))
	if moves != 1 {
		t.Errorf("%d Bewegungen am Vorgang", moves)
	}

	// Kennung angenommen, aber nie gebucht (Ausfall dazwischen): die Wiederholung bucht
	once = s.once()
	s.exec(`INSERT INTO app_steps (id, user_id, device_id, path) VALUES ($1::uuid, $2::uuid, $3::uuid, '/api/app/v1/stock/bookings')`, once, s.uid, s.devID)
	s.book(200, out, once)
	if q := s.qty(p, n1); q != 2 {
		t.Errorf("nach dem Ausfall: %v", q)
	}

	// abgelehnt: nichts gebucht, dieselbe Kennung darf danach buchen
	once = s.once()
	if m := s.book(422, map[string]any{"art": "out", "ref": ref, "items": append(appPos(p, n1, "1"), appPos(p, n1, "99")...)}, once); !strings.Contains(m, "Position 2") || !strings.Contains(m, "nicht genug Bestand") {
		t.Errorf("meldung: %s", m)
	}
	if q := s.qty(p, n1); q != 2 {
		t.Errorf("teilweise gebucht: %v", q)
	}
	if m := s.book(200, map[string]any{"art": "out", "infra": s.infra, "items": appPos(p, n1, "2")}, once); !strings.Contains(m, "jetzt leer: Halle") {
		t.Errorf("leer nicht gemeldet: %s", m)
	}

	for name, body := range map[string]map[string]any{
		"ohne Bezug":     {"art": "out", "items": appPos(p, n1, "1")},
		"ohne Teile":     {"art": "in"},
		"Menge 0":        {"art": "in", "items": appPos(p, n1, "0")},
		"Menge NaN":      {"art": "in", "items": appPos(p, n1, "NaN")},
		"Text als Menge": {"art": "in", "items": appPos(p, n1, "viel")},
		"Ort unbekannt":  {"art": "in", "items": appPos(p, p, "1")},
		"Teil unbekannt": {"art": "in", "items": appPos(n1, n1, "1")},
	} {
		if m := s.book(422, body, ""); m == "" {
			t.Errorf("%s: ohne Text", name)
		}
	}
	s.book(403, map[string]any{"art": "correct", "reason": "Fund", "items": appPos(p, n1, "7")}, "")

	s.book(200, map[string]any{"art": "return", "ref": ref, "items": appPos(p, n1, "2")}, "")
	s.book(200, map[string]any{"art": "reserve", "ref": ref, "items": appPos(p, n1, "1")}, "")
	s.allow("inventory.correct")
	s.book(422, map[string]any{"art": "correct", "items": appPos(p, n1, "7")}, "") // Grund fehlt
	s.book(200, map[string]any{"art": "correct", "reason": "Fund", "items": appPos(p, n1, "7")}, "")
	if q := s.qty(p, n1); q != 7 {
		t.Errorf("nach Korrektur: %v", q)
	}

	// Gerät ohne Störungen: kein Bezug darauf
	s.exec(`UPDATE app_devices SET allowed_types = '{ticket}' WHERE id = $1::uuid`, s.devID)
	appDeviceCache.forget(s.devID)
	if m := fmt.Sprint(s.lib("stock/refs?art=out&q="+url.QueryEscape(s.sfx), 200)); strings.Contains(m, ref) {
		t.Error("gesperrte Vorgangsart in der Auswahl")
	}
	s.book(422, out, "")
}
