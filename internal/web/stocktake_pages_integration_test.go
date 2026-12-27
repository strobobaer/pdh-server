//go:build integration

// Seiten des Inventur-Nachweises (0.82.106+): Stornieren in den Lagerbewegungen, Einsicht mit
// inventory.audit, Inventar zum Stichtag, Lagerbuch prüfen, „zuletzt gezählt“, Geschäftsjahr.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run StocktakePages ./internal/web/
package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

func TestStocktakePagesStorno(t *testing.T) {
	e := newSREnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	node := e.node("SP-Fach ", "fach", "", "")
	part := e.part("SP-Teil ", "")
	e.stock(part, node, 10)
	booker := e.person("spbu", "inventory.book", "inventory.view")
	storner := e.person("spst", "inventory.storno", "inventory.view")
	e.warm()
	_, err := e.h.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementOut, Qty: 2, StorageNodeID: node}, booker)
	e.must(err)
	var move string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM stock_movements WHERE part_id = $1::uuid AND type = 'out'`, part).Scan(&move))

	list := func(uid string) string {
		w := e.serve("/inventory/movements", e.h.InventoryMovementsPage, e.req("GET", "/inventory/movements?teil="+part+"&sel="+move, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Lagerbewegungen: HTTP %d %.300s", w.Code, w.Body.String())
		}
		return html.UnescapeString(w.Body.String())
	}
	storno := func(uid, reason string) (int, string) {
		w := e.serve("/inventory/movements/{id}/storno", e.h.StockStornoWeb,
			e.req("POST", "/inventory/movements/"+move+"/storno", uid, url.Values{"reason": {reason}, "sel": {move}}))
		return w.Code, w.Header().Get("Location")
	}
	form := `action="/inventory/movements/` + move + `/storno"`
	if out := list(booker); strings.Contains(out, form) {
		t.Error("ohne inventory.storno: Storno-Formular sichtbar")
	}
	if code, loc := storno(booker, "Versehen"); code == http.StatusSeeOther && !strings.Contains(loc, "err=") {
		t.Errorf("ohne Recht storniert: %d %s", code, loc)
	}
	out := list(storner)
	for _, want := range []string{form, `name="reason"`, "data-pdh-confirm=", "Grund (Pflicht)"} {
		if !strings.Contains(out, want) {
			t.Errorf("mit Recht: %q fehlt", want)
		}
	}
	if code, loc := storno(storner, "Falsch gebucht"); code != http.StatusSeeOther || strings.Contains(loc, "err=") {
		t.Fatalf("stornieren: %d %s", code, loc)
	}
	out = list(storner)
	for _, want := range []string{"storniert am ", "storniert: Buchung vom ", "Falsch gebucht"} {
		if !strings.Contains(out, want) {
			t.Errorf("nach dem Storno: %q fehlt", want)
		}
	}
	if strings.Contains(out, form) {
		t.Error("stornierte Buchung bietet erneut Stornieren an")
	}
}

func TestStocktakePagesAudit(t *testing.T) {
	x := newSTWeb(t)
	e := x.srEnv
	node := e.node("SA-Fach ", "fach", "", "")
	part := e.part("SA-Teil ", "")
	e.stock(part, node, 4)
	counter := e.person("saco", "inventory.book", "inventory.view")
	audit := e.person("saau", "inventory.audit")
	auditA := e.person("saad", "inventory.audit@"+e.dA)
	boss := e.person("sabo", "inventory.book", "inventory.correct", "inventory.view")
	e.warm()
	path := x.create(counter, node)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")

	out := x.page(audit, "/inventory/stocktake", 200)
	if !strings.Contains(out, path) || strings.Contains(out, `name="loc"`) {
		t.Error("Nur-Einsicht: Liste ohne Inventur oder mit „Neue Inventur“")
	}
	x.page(audit, path, 200)
	if w := x.do(audit, "POST", "/inventory/stocktake", url.Values{"loc": {node}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("Nur-Einsicht legt an: HTTP %d", w.Code)
	}

	// zählen und buchen: „zuletzt gezählt“ an Teil und Lagerort
	sc := stockScope{All: true}
	if got := e.h.partsLastCounted(e.ctx, "de", sc, []string{part})[part]; got != "noch nie gezählt" {
		t.Errorf("Teil vor der Inventur: %q", got)
	}
	if got := e.h.nodeLastCounted(e.ctx, "de", node); got != "noch nie gezählt" {
		t.Errorf("Lagerort vor der Inventur: %q", got)
	}
	row := x.rowOf(x.page(counter, path, 200), part)
	x.json("zählen", counter, path+"/counts", stItems(stocktakeCount{ID: row, Seen: part, Qty: "4"}), 200)
	x.json("bestätigen", counter, path+"/confirm", map[string]any{}, 200)
	x.json("buchen", boss, path+"/book", map[string]any{}, 200)
	var number string
	e.must(e.pool.QueryRow(e.ctx, `SELECT number FROM inventory_sessions WHERE id = $1::uuid AND status = 'booked'`, sid).Scan(&number))
	today := time.Now().Format("02.01.2006")
	for name, got := range map[string]string{"Teil": e.h.partsLastCounted(e.ctx, "de", sc, []string{part})[part],
		"Lagerort": e.h.nodeLastCounted(e.ctx, "de", node)} {
		if got != today+" ("+number+")" {
			t.Errorf("%s zuletzt gezählt: %q", name, got)
		}
	}

	// Inventar zum Stichtag: Recht je Abteilung des Orts
	page := func(uid, target string, fn http.HandlerFunc) (int, string) {
		w := e.serve(target, fn, e.req("GET", target, uid, nil))
		return w.Code, html.UnescapeString(w.Body.String())
	}
	if code, out := page(audit, "/inventory/stock-at", e.h.StockAtPage); code != 200 || !strings.Contains(out, "Stichtag") {
		t.Errorf("Stichtag mit Recht: %d", code)
	}
	if code, _ := page(counter, "/inventory/stock-at", e.h.StockAtPage); code != http.StatusForbidden {
		t.Errorf("Stichtag ohne inventory.audit: %d", code)
	}
	if code, out := page(audit, "/inventory/ledger-audit", e.h.LedgerAuditPage); code != 200 || !strings.Contains(out, "pruefen") {
		t.Errorf("Lagerbuch prüfen mit Recht überall: %d", code)
	}
	if code, _ := page(auditA, "/inventory/ledger-audit", e.h.LedgerAuditPage); code != http.StatusForbidden {
		t.Errorf("Lagerbuch prüfen mit Recht nur in einer Abteilung: %d", code)
	}
}

func TestStocktakePagesFiscalYear(t *testing.T) {
	e := newSREnv(t)
	ctx := context.Background()
	uid := e.person("sfgj", "company.edit")
	reset := func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM company_fiscal_calendar WHERE valid_from > pdh_local_day(now())`)
		_, _ = e.pool.Exec(ctx, `DELETE FROM record_history WHERE ref_type = 'company' AND ref_id = $1::uuid`, companyRefID)
	}
	t.Cleanup(reset)
	reset()
	year := time.Now().Year() + 1
	var d, m int // geltender Beginn
	e.must(e.pool.QueryRow(ctx, `SELECT start_day, start_month FROM company_fiscal_calendar
		WHERE valid_from <= pdh_local_day(now()) ORDER BY valid_from DESC LIMIT 1`).Scan(&d, &m))
	before := e.h.companyFiscalView(ctx)
	if !before.Loaded || before.Pending != "" || len(before.Years) == 0 {
		t.Fatalf("Ausgangslage: %+v", before)
	}
	other := m%12 + 1
	if _, err := e.h.saveFiscalStart(ctx, "de", 1, other, year-2, uid); err == nil || !strings.Contains(err.Error(), "Zukunft") {
		t.Errorf("rückwirkend: %v", err)
	}
	if _, err := e.h.saveFiscalStart(ctx, "de", 31, other, year, uid); err == nil {
		t.Error("31. angenommen")
	}
	if _, err := e.h.saveFiscalStart(ctx, "de", 1, other, year, uid); err != nil {
		t.Fatal(err)
	}
	f := e.h.companyFiscalView(ctx)
	if f.Start != before.Start || !strings.Contains(f.Pending, fiscalDayMonth(other, 1)) || len(f.History) != 1 {
		t.Errorf("nach dem Vormerken: %+v", f)
	}
	if _, err := e.h.saveFiscalStart(ctx, "de", d, m, year, uid); err != nil {
		t.Fatal(err)
	}
	if f = e.h.companyFiscalView(ctx); f.Pending != "" || len(f.History) != 2 {
		t.Errorf("nach dem Zurücknehmen: %+v", f)
	}
}

// Ein heute ausgeblendeter Lagerort gehört weiter in das Inventar früherer Stichtage.
func TestStockAtShowsInactivePlaces(t *testing.T) {
	x := newSTWeb(t)
	e := x.srEnv
	node := e.node("SX-Fach ", "fach", "", "")
	part := e.part("SX-Teil ", "")
	e.stock(part, node, 4)
	audit := e.person("sxau", "inventory.audit")
	e.warm()
	_, err := e.pool.Exec(e.ctx, `UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, node)
	e.must(err)
	for _, target := range []string{"/inventory/stock-at", "/inventory/stock-at?lagerort=" + node} {
		w := e.serve("/inventory/stock-at", e.h.StockAtPage, e.req("GET", target, audit, nil))
		if out := html.UnescapeString(w.Body.String()); w.Code != http.StatusOK || !strings.Contains(out, "SX-Teil ") {
			t.Errorf("%s: HTTP %d, Bestand des ausgeblendeten Lagerorts fehlt", target, w.Code)
		}
	}
}
