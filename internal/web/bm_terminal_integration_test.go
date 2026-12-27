//go:build integration

// Betriebsmittelausgabe (0.82.136) Teil 2: Terminal-Lager, Mindest- und Höchstbestand, Terminalfunktion.
package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"pdh/pkg/testdb"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

func TestBMTerminalStore(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	store := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ($1, 'lagerort', $2::uuid, $3::uuid) RETURNING id::text`, "BM Terminal-Lager "+e.sfx, b.boss, b.deptA)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`, store)
		o := bmOrderCleanup()
		_, _ = e.pool.Exec(e.ctx, o[0], store)
		_, _ = e.pool.Exec(e.ctx, o[1], store)
		_ = testdb.ExecFrozen(e.ctx, e.pool, `DELETE FROM bm_issues WHERE storage_node_id = $1::uuid`, store)
		_ = testdb.PurgeStock(e.ctx, e.pool, testdb.Scope{Nodes: []string{store}})
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM spare_part_stock WHERE storage_node_id = $1::uuid`, store)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM storage_part_levels WHERE storage_node_id = $1::uuid`, store)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, store)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM storage_nodes WHERE id = $1::uuid`, store)
	})
	term := e.user("bmterm", b.role, true)
	e.grant(term, "bm.issue", "", true)
	e.warm()

	// nur bm.admin legt ein Terminal-Lager fest
	form := url.Values{"node": {store}, "source": {b.pointA}, "approval": {"1"}}
	if rec := b.post(b.issuer, "/bm/store", b.h.BMStoreWeb, form); rec.Code != http.StatusForbidden {
		t.Fatalf("ohne bm.admin: HTTP %d", rec.Code)
	}
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/store", b.h.BMStoreWeb, form)); er != "" {
		t.Fatalf("Terminal-Lager festlegen: %q", er)
	}
	var issuePoint, approval bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT n.issue_point, s.approval_required FROM storage_nodes n JOIN bm_stores s ON s.storage_node_id = n.id WHERE n.id = $1::uuid`, store).Scan(&issuePoint, &approval))
	if !issuePoint || !approval {
		t.Errorf("issue_point %v approval %v", issuePoint, approval)
	}
	// Bezugslager muss eine Ausgabestelle sein
	bad := url.Values{"node": {store}, "source": {b.plain}}
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/store", b.h.BMStoreWeb, bad)); !strings.Contains(er, "Ausgabestelle") {
		t.Errorf("Bezugslager ohne Ausgabestelle: %q", er)
	}

	// Mindest- und Höchstbestand: Prüfungen und Löschen
	lv := func(mn, mx string) url.Values {
		return url.Values{"node": {store}, "part": {b.partCons}, "min": {mn}, "max": {mx}}
	}
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/levels", b.h.BMLevelsWeb, lv("5", "2"))); er == "" {
		t.Error("Maximum unter Minimum wurde angenommen")
	}
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/levels", b.h.BMLevelsWeb, lv("2", "8"))); er != "" {
		t.Fatalf("Min/Max speichern: %q", er)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM storage_part_levels WHERE storage_node_id = $1::uuid AND min_qty = 2 AND max_qty = 8`, store).Scan(&n))
	if n != 1 {
		t.Fatalf("Min/Max nicht gespeichert (%d)", n)
	}
	if b.post(b.issuer, "/bm/levels", b.h.BMLevelsWeb, lv("1", "3")).Code != http.StatusForbidden {
		t.Error("Min/Max ohne bm.admin")
	}
	if got := bmLevelState(1, 2, 8); got != "low" || bmLevelState(9, 2, 8) != "high" || bmLevelState(5, 2, 8) != "ok" {
		t.Errorf("Zustand: %s", got)
	}

	// Terminal zuordnen; ohne den Schalter fn_bm gibt es keinen Handelnden
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {term}, "node": {store}})); er != "" {
		t.Fatalf("Terminal zuordnen: %q", er)
	}
	issue := b.h.BMBookWeb(inventory.BMIssue)
	_, err := b.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: b.partCons, Type: inventory.MovementIn, Qty: 5, StorageNodeID: store, Reference: "BM-Start"}, b.boss)
	e.must(err)
	f := b.issueForm(store, b.partCons, "1")
	if rec := b.postSys(term, "/bm/issue", issue, f); rec.Code != http.StatusForbidden {
		t.Fatalf("Terminal ohne fn_bm: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
	e.exec(`INSERT INTO terminal_settings (user_id, fn_bm) VALUES ($1::uuid, true) ON CONFLICT (user_id) DO UPDATE SET fn_bm = true`, term)
	if msg, er := redirectMsg(t, b.postSys(term, "/bm/issue", issue, f)); er != "" || msg == "" {
		t.Fatalf("Terminal-Ausgabe: msg %q err %q", msg, er)
	}
	if q := b.stock(b.partCons, store); q != 4 {
		t.Errorf("Bestand am Terminal-Lager: %v", q)
	}
	// ein anderes Lager ist für das Terminal gesperrt, ebenso Zugang/Abgang und die Verwaltung
	if rec := b.postSys(term, "/bm/issue", issue, b.issueForm(b.pointA, b.partCons, "1")); rec.Code != http.StatusForbidden {
		t.Errorf("fremdes Lager am Terminal: HTTP %d", rec.Code)
	}
	if rec := b.postSys(term, "/bm/move", b.h.BMMoveWeb, url.Values{"stelle": {store}, "q_" + b.partCons: {"1"}}); rec.Code != http.StatusForbidden {
		t.Errorf("Zugang am Terminal: HTTP %d", rec.Code)
	}
	if rec := b.postSys(term, "/bm/levels", b.h.BMLevelsWeb, lv("1", "3")); rec.Code != http.StatusForbidden {
		t.Errorf("Min/Max am Terminal: HTTP %d", rec.Code)
	}

	// seit 0.82.455 legt die Automatik nach Min/Max eine Bestellung an: erst stornieren, dann aufheben
	var order string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM bm_orders WHERE target_node_id = $1::uuid AND origin = 'auto' AND status IN ('pending', 'released')`, store).Scan(&order))
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/store/delete", b.h.BMStoreDeleteWeb, url.Values{"node": {store}})); er == "" {
		t.Error("Terminal-Lager trotz offener Bestellung aufgehoben")
	}
	e.must(b.inv.BMCancelOrder(e.ctx, order, b.boss))

	// Aufheben: Zuordnung und Mindestbestände fallen weg
	if _, er := redirectMsg(t, b.post(b.admin, "/bm/store/delete", b.h.BMStoreDeleteWeb, url.Values{"node": {store}})); er != "" {
		t.Fatalf("aufheben: %q", er)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT (SELECT COUNT(*) FROM bm_stores WHERE storage_node_id = $1::uuid) + (SELECT COUNT(*) FROM storage_part_levels WHERE storage_node_id = $1::uuid) + (SELECT COUNT(*) FROM terminal_settings WHERE bm_node_id = $1::uuid)`, store).Scan(&n))
	if n != 0 {
		t.Errorf("nach dem Aufheben bleiben %d Zeilen", n)
	}
}

// postSys: wie post, aber als Systembenutzer (Terminal).
func (b *bmEnv) postSys(uid, path string, handler http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	bmOnceN++
	form.Set("once", fmt.Sprintf("bm-%s-%d", b.e.sfx, bmOnceN))
	req := withUser(httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role(b.role), IsSystemUser: true})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}
