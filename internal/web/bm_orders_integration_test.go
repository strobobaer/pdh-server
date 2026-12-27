//go:build integration

// Betriebsmittel-Bestellung (0.82.455): Auftrag, Freigabe, Reservierung, Stornieren, Buchen genau einmal,
// Min/Max-Automatik, Sicht und Rechte, Terminal, Übersicht und Widgets.
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"pdh/pkg/testdb"
	"strings"
	"sync"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

type bmOrderEnv struct {
	*bmEnv
	store, sub, infra       string // Terminal-Lager (Abteilung A), Unterort, Anlage des Verantwortlichen
	orderer, approver, resp string // bm.order bzw. bm.approve in Abteilung A, Anlagenverantwortliche ohne BM-Recht
	outsider                string // bm.order/bm.issue/bm.approve nur in Abteilung B
	central                 string // bm.issue am Zentrallager (Abteilung B)
}

// newBMOrderEnv: Zentrallager ist die Ausgabestelle B (10 je Teil), Terminal-Lager in Abteilung A (leer).
func newBMOrderEnv(t *testing.T, approval bool) *bmOrderEnv {
	b := newBMEnv(t)
	e := b.e
	// andere Tests führen Migration 274 erneut aus und setzen damit die Ansicht zurück: Stand 530 herstellen
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "530_bm_order_reservations.up.sql"))
	e.must(err)
	i := strings.Index(string(raw), "CREATE OR REPLACE VIEW")
	e.exec(string(raw)[i:])
	o := &bmOrderEnv{bmEnv: b}
	o.resp = e.user("bmresp", b.role, false)
	o.infra = e.id(`INSERT INTO infrastructure (name, type, responsible_to, department_id) VALUES ($1, 'plant', $2::uuid, $3::uuid) RETURNING id::text`,
		"BM Linie "+e.sfx, o.resp, b.deptA)
	o.store = e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, true) RETURNING id::text`,
		"BM Terminal-Lager "+e.sfx, b.boss, b.deptA)
	o.sub = e.id(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ($1, 'regal', $2::uuid, $3::uuid) RETURNING id::text`,
		"BM Fach "+e.sfx, b.boss, o.store)
	e.exec(`INSERT INTO bm_stores (storage_node_id, source_node_id, approval_required, infrastructure_id) VALUES ($1::uuid, $2::uuid, $3, $4::uuid)`,
		o.store, b.pointB, approval, o.infra)
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range bmOrderCleanup() {
			_, _ = e.pool.Exec(bg, q, o.store)
		}
		_, _ = e.pool.Exec(bg, `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`, o.store)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_part_levels WHERE storage_node_id = $1::uuid`, o.store)
		_, _ = e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, o.store)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Nodes: []string{o.sub, o.store}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE storage_node_id = ANY($1::uuid[])`, []string{o.sub, o.store})
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, []string{o.sub, o.store})
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, o.infra)
	})
	o.orderer = e.user("bmorder", b.role, false)
	e.grant(o.orderer, "bm.order", b.deptA, true)
	o.approver = e.user("bmappr", b.role, false)
	e.grant(o.approver, "bm.approve", b.deptA, true)
	o.outsider = e.user("bmout", b.role, false)
	for _, p := range []string{"bm.order", "bm.issue", "bm.approve"} {
		e.grant(o.outsider, p, b.deptB, true)
	}
	o.central = e.user("bmcen", b.role, false)
	e.grant(o.central, "bm.issue", b.deptB, true)
	e.warm()
	return o
}

// bmOrderCleanup: Aufräumen der Bestellungen eines Terminal-Lagers ($1).
func bmOrderCleanup() []string {
	return []string{
		`DELETE FROM bm_order_reservations WHERE item_id IN (SELECT id FROM bm_order_items WHERE target_node_id = $1::uuid)`,
		`DELETE FROM bm_orders WHERE target_node_id = $1::uuid`,
	}
}

// order legt eine Bestellung über die Oberfläche an und gibt ihre Kennung zurück.
func (o *bmOrderEnv) order(t *testing.T, qty string) string {
	t.Helper()
	msg, er := redirectMsg(t, o.post(o.orderer, "/bm/order/create", o.h.BMOrderCreateWeb, o.orderForm(qty)))
	if er != "" || msg == "" {
		t.Fatalf("Bestellung: msg %q err %q", msg, er)
	}
	var id string
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT id::text FROM bm_orders WHERE target_node_id = $1::uuid ORDER BY created_at DESC, id DESC LIMIT 1`, o.store).Scan(&id))
	return id
}

func (o *bmOrderEnv) orderForm(qty string) url.Values {
	return url.Values{"tab": {"start"}, "mode": {"bestellung"}, "stelle": {o.store}, "q_" + o.partCons: {qty}}
}

func (o *bmOrderEnv) act(t *testing.T, uid, action, id string) (int, string, string) {
	t.Helper()
	hf := map[string]http.HandlerFunc{"approve": o.h.BMOrderApproveWeb, "cancel": o.h.BMOrderCancelWeb, "book": o.h.BMOrderBookWeb}[action]
	rec := o.post(uid, "/bm/order/"+action, hf, url.Values{"id": {id}})
	if rec.Code != http.StatusSeeOther {
		return rec.Code, "", ""
	}
	msg, er := redirectMsg(t, rec)
	return rec.Code, msg, er
}

func (o *bmOrderEnv) state(t *testing.T, id string) (status string, reserved float64, open int) {
	t.Helper()
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT o.status, COALESCE(SUM(i.reserved_qty), 0)::float8, COUNT(*) FILTER (WHERE i.is_open)
		FROM bm_orders o JOIN bm_order_items i ON i.order_id = o.id WHERE o.id = $1::uuid GROUP BY o.status`, id).Scan(&status, &reserved, &open))
	return
}

func (o *bmOrderEnv) viewQty() float64 {
	var q float64
	_ = o.e.pool.QueryRow(o.e.ctx, `SELECT COALESCE(SUM(qty), 0)::float8 FROM spare_part_reservations WHERE kind = 'bm_order' AND part_id = $1::uuid`, o.partCons).Scan(&q)
	return q
}

func TestBMOrderApproveAndBook(t *testing.T) {
	o := newBMOrderEnv(t, true)
	// bestellen darf nur, wer in der Abteilung des Terminal-Lagers bestellen darf
	if rec := o.post(o.outsider, "/bm/order/create", o.h.BMOrderCreateWeb, o.orderForm("3")); rec.Code != http.StatusForbidden {
		t.Fatalf("fremde Abteilung bestellt: HTTP %d", rec.Code)
	}
	id := o.order(t, "3")
	if s, res, open := o.state(t, id); s != "pending" || res != 0 || open != 1 || o.stock(o.partCons, o.pointB) != 10 {
		t.Fatalf("mit Freigabe: %s reserviert %v offen %d Bestand %v", s, res, open, o.stock(o.partCons, o.pointB))
	}
	// Buchen geht erst nach der Freigabe
	if code, _, er := o.act(t, o.central, "book", id); code != http.StatusSeeOther || er == "" {
		t.Errorf("vor der Freigabe gebucht: %d %q", code, er)
	}
	for name, uid := range map[string]string{"ohne Recht": o.orderer, "fremde Abteilung am Ziel": o.issuer} {
		if code, _, _ := o.act(t, uid, "approve", id); code != http.StatusForbidden {
			t.Errorf("%s gibt frei: HTTP %d", name, code)
		}
	}
	if code, _, er := o.act(t, o.approver, "approve", id); code != http.StatusSeeOther || er != "" {
		t.Fatalf("Freigabe: %d %q", code, er)
	}
	if s, res, _ := o.state(t, id); s != "released" || res != 3 || o.stock(o.partCons, o.pointB) != 7 || o.viewQty() != 3 {
		t.Fatalf("nach der Freigabe: %s reserviert %v Bestand %v Ansicht %v", s, res, o.stock(o.partCons, o.pointB), o.viewQty())
	}
	// ein zweites Freigeben reserviert nicht noch einmal
	if _, _, er := o.act(t, o.approver, "approve", id); er == "" || o.stock(o.partCons, o.pointB) != 7 {
		t.Errorf("zweite Freigabe: %q Bestand %v", er, o.stock(o.partCons, o.pointB))
	}
	// Buchen nur mit „ausgeben“ am Zentrallager
	for name, uid := range map[string]string{"Bestellende": o.orderer, "Ausgabe in Abteilung A": o.issuer, "nur Freigabe": o.approver} {
		if code, _, _ := o.act(t, uid, "book", id); code != http.StatusForbidden {
			t.Errorf("%s bucht: HTTP %d", name, code)
		}
	}
	// gleichzeitig: genau eine Umbuchung
	var wg sync.WaitGroup
	ok := make(chan bool, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := o.inv.BMBookOrder(o.e.ctx, id, o.central, func(string) (bool, error) { return true, nil })
			ok <- err == nil
		}()
	}
	wg.Wait()
	close(ok)
	n := 0
	for x := range ok {
		if x {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d Umbuchungen statt genau einer", n)
	}
	if s, res, open := o.state(t, id); s != "booked" || res != 0 || open != 0 {
		t.Errorf("nach dem Buchen: %s %v %d", s, res, open)
	}
	if src, dst := o.stock(o.partCons, o.pointB), o.stock(o.partCons, o.store); src != 7 || dst != 3 || o.viewQty() != 0 {
		t.Errorf("Bestände: Zentrallager %v Terminal-Lager %v Reservierung %v", src, dst, o.viewQty())
	}
	var moves int
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT COUNT(*) FROM stock_movements m JOIN bm_orders x ON x.transfer_id = m.transfer_id WHERE x.id = $1::uuid`, id).Scan(&moves))
	if moves != 2 {
		t.Errorf("Umbuchung hat %d Bewegungen", moves)
	}
	if code, _, er := o.act(t, o.approver, "cancel", id); code != http.StatusSeeOther || er == "" {
		t.Errorf("gebuchten Auftrag storniert: %d %q", code, er)
	}
}

func TestBMOrderImmediateCancelAndShortfall(t *testing.T) {
	o := newBMOrderEnv(t, false)
	id := o.order(t, "4")
	if s, res, _ := o.state(t, id); s != "released" || res != 4 || o.stock(o.partCons, o.pointB) != 6 {
		t.Fatalf("ohne Freigabe: %s %v Bestand %v", s, res, o.stock(o.partCons, o.pointB))
	}
	// Nachricht an die Anlagenverantwortliche, die ohne Betriebsmittelrecht stornieren darf
	var msgs int
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT COUNT(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
		WHERE c.user_id = $1::uuid AND m.body LIKE '%/bm?tab=bestellungen%'`, o.resp).Scan(&msgs))
	if msgs != 1 {
		t.Errorf("%d Nachrichten an die Anlagenverantwortliche", msgs)
	}
	if code, _, _ := o.act(t, o.issuer, "cancel", id); code != http.StatusForbidden { // nur „ausgeben“ am Ziel
		t.Errorf("ohne Freigabe- und Bestellrecht storniert: HTTP %d", code)
	}
	if code, _, er := o.act(t, o.resp, "cancel", id); code != http.StatusSeeOther || er != "" {
		t.Fatalf("Anlagenverantwortliche storniert: %d %q", code, er)
	}
	if s, res, open := o.state(t, id); s != "cancelled" || res != 0 || open != 0 || o.stock(o.partCons, o.pointB) != 10 || o.viewQty() != 0 {
		t.Fatalf("nach dem Stornieren: %s %v %d Bestand %v", s, res, open, o.stock(o.partCons, o.pointB))
	}
	// mehr bestellt als frei: reserviert, was da ist; Buchen erst, wenn alles da ist
	id = o.order(t, "12")
	if s, res, _ := o.state(t, id); s != "released" || res != 10 || o.stock(o.partCons, o.pointB) != 0 {
		t.Fatalf("Fehlmenge: %s %v", s, res)
	}
	if _, _, er := o.act(t, o.central, "book", id); !strings.Contains(er, "fehlen 2") {
		t.Errorf("Buchen mit Fehlmenge: %q", er)
	}
	if s, res, _ := o.state(t, id); s != "released" || res != 10 || o.stock(o.partCons, o.store) != 0 {
		t.Errorf("Fehlmenge hat etwas gebucht: %s %v", s, res)
	}
	_, err := o.inv.Book(o.e.ctx, &inventory.BookMovementInput{PartID: o.partCons, Type: inventory.MovementIn, Qty: 5, StorageNodeID: o.pointB, Reference: "BM-Start"}, o.boss)
	o.e.must(err)
	if _, _, er := o.act(t, o.central, "book", id); er != "" {
		t.Fatalf("Buchen nach Zugang: %q", er)
	}
	if src, dst := o.stock(o.partCons, o.pointB), o.stock(o.partCons, o.store); src != 3 || dst != 12 {
		t.Errorf("Bestände %v / %v", src, dst)
	}
}

func TestBMOrderAuto(t *testing.T) {
	o := newBMOrderEnv(t, false)
	count := func(where string) int {
		var n int
		o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT COUNT(*) FROM bm_orders o JOIN bm_order_items i ON i.order_id = o.id
			WHERE o.target_node_id = $1::uuid AND o.origin = 'auto' `+where, o.store).Scan(&n))
		return n
	}
	o.e.exec(`INSERT INTO storage_part_levels (part_id, storage_node_id, min_qty, max_qty) VALUES ($1::uuid, $2::uuid, 5, 8)`, o.partCons, o.store)
	// viele Läufe gleichzeitig: ein Auftrag
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := o.inv.BMAutoOrder(o.e.ctx, o.store, pdhSystemUserID); err != nil {
				t.Errorf("Automatik: %v", err)
			}
		}()
	}
	wg.Wait()
	var id string
	var qty float64
	if count("") != 1 {
		t.Fatalf("%d Automatik-Aufträge", count(""))
	}
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT o.id::text, i.qty::float8 FROM bm_orders o JOIN bm_order_items i ON i.order_id = o.id WHERE o.target_node_id = $1::uuid`, o.store).Scan(&id, &qty))
	if qty != 8 || o.stock(o.partCons, o.pointB) != 2 {
		t.Errorf("Menge %v, Zentrallager %v", qty, o.stock(o.partCons, o.pointB))
	}
	// storniert: kommt nicht sofort wieder, erst nach einer Bewegung am Terminal-Lager
	o.e.must(o.inv.BMCancelOrder(o.e.ctx, id, o.resp))
	o.h.runBMAutoOrders(o.e.ctx)
	if count("") != 1 {
		t.Fatalf("nach dem Stornieren sofort neu: %d", count(""))
	}
	_, err := o.inv.Book(o.e.ctx, &inventory.BookMovementInput{PartID: o.partCons, Type: inventory.MovementIn, Qty: 2, StorageNodeID: o.sub, Reference: "BM-Start"}, o.boss)
	o.e.must(err)
	o.h.runBMAutoOrders(o.e.ctx)
	if count(`AND i.is_open`) != 1 || count("") != 2 {
		t.Fatalf("nach einer Bewegung: offen %d gesamt %d", count(`AND i.is_open`), count(""))
	}
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT i.qty::float8 FROM bm_order_items i WHERE i.target_node_id = $1::uuid AND i.is_open`, o.store).Scan(&qty))
	if qty != 6 { // Höchstbestand 8 minus 2 im Unterort
		t.Errorf("Menge %v statt 6", qty)
	}
	// eine offene Bestellung von Hand zählt mit: kein Automatik-Auftrag
	o.e.exec(`UPDATE bm_order_items SET is_open = false WHERE target_node_id = $1::uuid`, o.store)
	o.e.exec(`UPDATE bm_orders SET status = 'booked' WHERE target_node_id = $1::uuid AND status = 'released'`, o.store)
	o.e.exec(`DELETE FROM bm_order_reservations WHERE item_id IN (SELECT id FROM bm_order_items WHERE target_node_id = $1::uuid)`, o.store)
	o.order(t, "3")
	before := count("")
	o.h.runBMAutoOrders(o.e.ctx)
	if count("") != before {
		t.Errorf("Bestand 2 + offen 3 = 5: trotzdem ein Automatik-Auftrag")
	}
}

func TestBMOrderSightTerminalAndWidgets(t *testing.T) {
	o := newBMOrderEnv(t, true)
	id := o.order(t, "2")
	load := func(uid string) (statData, []listItem) {
		t.Helper()
		h := o.ctxHandler()
		ctx := context.WithValue(context.Background(), "user", &users.User{ID: uid, Role: users.Role(o.role)})
		s, err := loadStatBMOrders(h, ctx, uid, WidgetInstance{}, nil)
		o.e.must(err)
		l, err := loadListBMOrders(h, ctx, uid, WidgetInstance{}, nil)
		o.e.must(err)
		return s.(statData), l.([]listItem)
	}
	for name, uid := range map[string]string{"Bestellende": o.orderer, "Freigabe": o.approver, "Zentrallager": o.central, "Anlagenverantwortliche": o.resp} {
		if s, l := load(uid); s.Value != "1" || len(l) != 1 {
			t.Errorf("%s: %+v, %d Zeilen", name, s, len(l))
		}
	}
	stranger := o.e.user("bmfremd", o.role, false)
	o.e.warm()
	if s, l := load(stranger); s.Value != "0" || len(l) != 0 {
		t.Errorf("ohne Recht sieht Bestellungen: %+v %+v", s, l)
	}

	// Terminal: bestellt aus seinem Lager, gibt nicht frei und bucht nicht
	term := o.e.user("bmterm", o.role, true)
	o.e.grant(term, "bm.order", "", true)
	o.e.exec(`INSERT INTO terminal_settings (user_id, fn_bm, bm_node_id) VALUES ($1::uuid, true, $2::uuid) ON CONFLICT (user_id) DO UPDATE SET fn_bm = true, bm_node_id = $2::uuid`, term, o.store)
	o.e.warm()
	if msg, er := redirectMsg(t, o.postSys(term, "/bm/order/create", o.h.BMOrderCreateWeb, o.orderForm("1"))); er != "" || msg == "" {
		t.Fatalf("Terminal bestellt: %q %q", msg, er)
	}
	var origin string
	o.e.must(o.e.pool.QueryRow(o.e.ctx, `SELECT origin FROM bm_orders WHERE target_node_id = $1::uuid AND requested_by = $2::uuid`, o.store, term).Scan(&origin))
	if origin != "terminal" {
		t.Errorf("Herkunft %q", origin)
	}
	other := o.orderForm("1")
	other.Set("stelle", o.pointB)
	if rec := o.postSys(term, "/bm/order/create", o.h.BMOrderCreateWeb, other); rec.Code != http.StatusForbidden {
		t.Errorf("Terminal bestellt für ein fremdes Lager: HTTP %d", rec.Code)
	}
	for action, hf := range map[string]http.HandlerFunc{"approve": o.h.BMOrderApproveWeb, "book": o.h.BMOrderBookWeb} {
		if rec := o.postSys(term, "/bm/order/"+action, hf, url.Values{"id": {id}}); rec.Code != http.StatusForbidden {
			t.Errorf("Terminal %s: HTTP %d", action, rec.Code)
		}
	}
	if rec := o.postSys(term, "/bm/order/cancel", o.h.BMOrderCancelWeb, url.Values{"id": {id}}); rec.Code != http.StatusForbidden {
		t.Errorf("Terminal storniert eine fremde Bestellung: HTTP %d", rec.Code)
	}
}

// Übersicht und Bestell-Kacheln zählen keinen Bestand aus Unterlagerorten, die man nicht sehen darf.
func TestBMOrderOverviewHiddenPlaces(t *testing.T) {
	o := newBMOrderEnv(t, true)
	foreign := o.e.id(`INSERT INTO storage_nodes (name, type, created_by, parent_id, department_id) VALUES ($1, 'regal', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		"BM Sperrfach "+o.e.sfx, o.boss, o.store, o.deptB)
	t.Cleanup(func() {
		_ = testdb.PurgeStock(context.Background(), o.e.pool, testdb.Scope{Nodes: []string{foreign}})
		o.e.exec(`UPDATE storage_nodes SET active = false, parent_id = NULL WHERE id = $1::uuid`, foreign)
	})
	_, err := o.inv.Book(o.e.ctx, &inventory.BookMovementInput{PartID: o.partCons, Type: inventory.MovementIn, Qty: 7, StorageNodeID: foreign, Reference: "BM-Start"}, o.boss)
	o.e.must(err)
	o.e.exec(`INSERT INTO storage_part_levels (part_id, storage_node_id, min_qty, max_qty) VALUES ($1::uuid, $2::uuid, 5, 8)`, o.partCons, o.store)

	overview := func(uid string) bmOvStore {
		t.Helper()
		h := o.ctxHandler()
		r, err := h.areaRequest(context.WithValue(context.Background(), "user", &users.User{ID: uid, Role: users.Role(o.role)}), uid, "")
		o.e.must(err)
		list, err := h.bmOverview(r)
		o.e.must(err)
		for _, s := range list {
			if s.Node == o.store {
				return s
			}
		}
		t.Fatalf("Terminal-Lager fehlt in der Übersicht")
		return bmOvStore{}
	}
	// Freigabe nur in Abteilung A: das Fach der Abteilung B bleibt verborgen – keine Zahl, keine Ampel
	s := overview(o.approver)
	if len(s.Rows) != 1 || !s.Rows[0].Partial || s.Rows[0].Stock != "" || s.Rows[0].State != "" || s.Low != 0 || len(s.Places) != 0 {
		t.Errorf("verborgener Bestand: %+v", s)
	}
	// wer das Fach sehen darf, bekommt Summe und Ampel
	s = overview(o.central)
	if len(s.Rows) != 1 || s.Rows[0].Partial || s.Rows[0].Stock != "7" || s.Rows[0].State != "ok" || len(s.Places) != 1 {
		t.Errorf("sichtbarer Bestand: %+v", s)
	}
	// ohne Min/Max verrät die Übersicht das Teil nicht
	o.e.exec(`DELETE FROM storage_part_levels WHERE storage_node_id = $1::uuid`, o.store)
	if s = overview(o.approver); len(s.Rows) != 0 {
		t.Errorf("Teil aus gesperrtem Fach sichtbar: %+v", s.Rows)
	}
	// die Höchstzahl der Zeilen gilt für Sichtbares: verborgene Artikel verdrängen keine sichtbaren
	defer func(n int) { bmOvRowLimit = n }(bmOvRowLimit)
	bmOvRowLimit = 1
	_, err = o.inv.Book(o.e.ctx, &inventory.BookMovementInput{PartID: o.partRet, Type: inventory.MovementIn, Qty: 2, StorageNodeID: o.store, Reference: "BM-Start"}, o.boss)
	o.e.must(err)
	if s = overview(o.approver); len(s.Rows) != 1 || s.Rows[0].Stock != "2" {
		t.Errorf("sichtbarer Artikel verdrängt: %+v", s.Rows)
	}
	// Bestell-Kachel: keine Menge aus dem gesperrten Fach
	o.e.exec(`INSERT INTO storage_part_levels (part_id, storage_node_id, min_qty, max_qty) VALUES ($1::uuid, $2::uuid, 5, 8)`, o.partCons, o.store)
	h := o.ctxHandler()
	h.infra = infrastructure.NewService(infrastructure.NewRepository(o.e.pool))
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..") // die Seiten lesen ihre Vorlagen vom Wurzelordner
	rec := httptest.NewRecorder()
	h.BMPage(rec, withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=start&mode=bestellung&step=2&stelle="+o.store, nil),
		&users.User{ID: o.orderer, Role: users.Role(o.role)}))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "im Terminal-Lager") || strings.Contains(body, "im Terminal-Lager: 7") {
		t.Errorf("Bestell-Kachel mit gesperrtem Fach: HTTP %d", rec.Code)
	}
}

// Das Zentrallager kann ein Teil auf viele Fächer verteilt haben: mehr Quellen als MaxTransferItems.
func TestBMOrderManySources(t *testing.T) {
	o := newBMOrderEnv(t, false)
	var nodes []string
	t.Cleanup(func() {
		_ = testdb.PurgeStock(context.Background(), o.e.pool, testdb.Scope{Nodes: nodes})
		for _, n := range nodes {
			o.e.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, n)
		}
	})
	for i := range inventory.MaxTransferItems + 1 {
		n := o.e.id(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ($1, 'regal', $2::uuid, $3::uuid) RETURNING id::text`,
			fmt.Sprintf("BM Q%d %s", i, o.e.sfx), o.boss, o.pointB)
		nodes = append(nodes, n)
		_, err := o.inv.Book(o.e.ctx, &inventory.BookMovementInput{PartID: o.partCons, Type: inventory.MovementIn, Qty: 1, StorageNodeID: n, Reference: "BM-Start"}, o.boss)
		o.e.must(err)
	}
	id := o.order(t, fmt.Sprint(10+len(nodes))) // 10 am Zentrallager selbst, je 1 in den Fächern
	if _, _, er := o.act(t, o.central, "book", id); er != "" {
		t.Fatalf("Buchen aus %d Orten: %q", len(nodes)+1, er)
	}
	if got := o.stock(o.partCons, o.store); got != float64(10+len(nodes)) {
		t.Errorf("Terminal-Lager %v", got)
	}
}
