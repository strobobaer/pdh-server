//go:build integration

// Umbuchen (0.82.103): Schnittstelle POST /api/v1/inventory/book mit Art „transfer“ (Ziel Pflicht,
// Recht in der Abteilung beider Orte) und Anzeige beider Seiten in den Bewegungslisten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run StockTransfer ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/listsort"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

func (e *srEnv) stockAt(part, node string) float64 {
	e.t.Helper()
	var q float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE((SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)`, part, node).Scan(&q))
	return q
}

func TestStockTransferAPI(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("UA-A ", "lagerort", "", e.dA)
	nB := e.node("UA-B ", "lagerort", "", e.dB)
	plant := e.plant("UA-Anlage ", e.dA)
	p := e.part("UA-Teil ", "")
	e.stock(p, nA, 5)
	onlyA := e.person("uaba", "inventory.book@"+e.dA)
	onlyB := e.person("uabb", "inventory.book@"+e.dB)
	both := e.person("uabo", "inventory.book")
	correct := e.person("uaco", "inventory.correct")
	e.warm()
	ih := inventory.NewHandler(e.h.inv)
	ih.BookAllowed = e.h.InventoryBookAllowed
	post := func(uid string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(body)
		e.must(err)
		req := httptest.NewRequest("POST", "/book", strings.NewReader(string(b)))
		return e.serve("/book", ih.Book, req.WithContext(e.req("POST", "/book", uid, nil).Context()))
	}
	body := func(extra ...string) map[string]any {
		m := map[string]any{"type": "transfer", "part_id": p, "storage_node_id": nA, "to_storage_node_id": nB, "qty": 2, "reference": "UA-Ref"}
		for i := 0; i+1 < len(extra); i += 2 {
			m[extra[i]] = extra[i+1]
		}
		return m
	}
	for _, c := range []struct {
		name, uid string
		body      map[string]any
		code      int
		text      string
	}{
		{"ohne Ziel", both, body("to_storage_node_id", ""), 400, "Umbuchen braucht einen Ziel-Lagerort"},
		{"Ziel keine Kennung", both, body("to_storage_node_id", "regal"), 400, "Umbuchen braucht einen Ziel-Lagerort"},
		{"mit Bezug", both, body("infrastructure_id", plant), 400, "ohne Bezug"},
		{"Ziel gleich Quelle", both, body("to_storage_node_id", nA), 400, "gleich"},
		{"Recht nur an der Quelle", onlyA, body(), 403, ""},
		{"Recht nur am Ziel", onlyB, body(), 403, ""},
		{"nur Korrektur-Recht", correct, body(), 403, ""},
	} {
		w := post(c.uid, c.body)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.text) {
			t.Errorf("%s: HTTP %d %s, erwartet %d %q", c.name, w.Code, w.Body.String(), c.code, c.text)
		}
	}
	if a, b := e.stockAt(p, nA), e.stockAt(p, nB); a != 5 || b != 0 {
		t.Fatalf("Bestand nach Ablehnung: %v und %v", a, b)
	}
	w := post(both, body())
	if w.Code != http.StatusCreated {
		t.Fatalf("Recht an beiden Orten: HTTP %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Data inventory.StockMovement `json:"data"`
	}
	e.must(json.Unmarshal(w.Body.Bytes(), &res))
	if m := res.Data; m.Type != inventory.MovementTransfer || m.StorageNodeID != nA || m.TransferID == "" || m.Reference != "UA-Ref" || m.CreatedBy != both {
		t.Errorf("Antwort: %+v", m)
	}
	if a, b := e.stockAt(p, nA), e.stockAt(p, nB); a != 3 || b != 2 {
		t.Errorf("Bestand nach der Umbuchung: %v und %v, erwartet 3 und 2", a, b)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM stock_movements WHERE transfer_id = $1::uuid AND part_id = $2::uuid`, res.Data.TransferID, p).Scan(&n))
	if n != 2 {
		t.Errorf("%d Bewegungen der Umbuchung, erwartet 2", n)
	}
	// mehr als vorhanden: 400, kein Minusbestand; als Formular genauso
	if w := post(both, map[string]any{"type": "transfer", "part_id": p, "storage_node_id": nA, "to_storage_node_id": nB, "qty": 4}); w.Code != 400 || !strings.Contains(w.Body.String(), "nicht genug Bestand") {
		t.Errorf("mehr als vorhanden: HTTP %d %s", w.Code, w.Body.String())
	}
	form := url.Values{"type": {"transfer"}, "part_id": {p}, "storage_node_id": {nA}, "to_storage_node_id": {nB}, "qty": {"0,5"}}
	if w := e.serve("/book", ih.Book, e.req("POST", "/book", both, form)); w.Code != http.StatusCreated {
		t.Errorf("Formular: HTTP %d %s", w.Code, w.Body.String())
	}
	if a, b := e.stockAt(p, nA), e.stockAt(p, nB); a != 2.5 || b != 2.5 {
		t.Errorf("Bestand am Ende: %v und %v, erwartet je 2,5", a, b)
	}
}

// Beide Seiten einer Umbuchung stehen unter „Umlagerung“, nicht unter „Zugang“ – in Liste,
// Zählung, Export und Detail; am Teil und am Lagerort heißt die Zielseite genauso.
func TestStockTransferMovementLists(t *testing.T) {
	e := newSREnv(t)
	n1 := e.node("UL-1 ", "lagerort", "", "")
	n2 := e.node("UL-2 ", "lagerort", "", "")
	p := e.part("UL-Teil ", "")
	uid := e.person("ulva", "inventory.view", "inventory.book")
	e.warm()
	_, err := e.h.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: p, Type: inventory.MovementIn, Qty: 5, StorageNodeID: n1, Reference: "UL-Start"}, uid)
	e.must(err)
	_, moves, err := e.h.inv.Transfer(e.ctx, []inventory.TransferItem{{PartID: p, FromNodeID: n1, ToNodeID: n2, Qty: 3}}, uid, inventory.TransferOpts{Reference: "UL-Umb"})
	e.must(err)
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1) // Filter „Person“
	e.inRepoRoot()

	get := func(query string) string {
		t.Helper()
		w := e.serve("/inventory/movements", e.h.InventoryMovementsPage, e.req("GET", "/inventory/movements?teil="+p+query, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", query, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	kinds := func(query string) string {
		var out []string
		for _, r := range csvRows(t, get(query+"&export=csv")) {
			out = append(out, r[1])
		}
		return stockIDSet(out...)
	}
	if got := kinds("&art=in"); got != "Zugang" {
		t.Errorf("Reiter Zugang: %s", got)
	}
	if got := kinds("&art=transfer"); got != "Umlagerung,Umlagerung (Zugang)" {
		t.Errorf("Reiter Umlagerung: %s", got)
	}
	if got := kinds(""); got != "Umlagerung,Umlagerung (Zugang),Zugang" {
		t.Errorf("Alle: %s", got)
	}
	// Zählung der Reiter
	req := e.req("GET", "/inventory/movements?teil="+p, uid, nil)
	f := movesFilterFrom(req.URL.Query(), nil)
	e.must(e.h.movesScope(req, &f))
	counts := map[string]int{}
	for _, tb := range e.h.movesTabs(e.ctx, f, req.URL.Query()) {
		counts[tb.Key] = tb.Count
	}
	if counts[""] != 3 || counts["in"] != 1 || counts["transfer"] != 2 {
		t.Errorf("Zählung: %v", counts)
	}
	// Detail der Zielseite
	if body := get("&sel=" + moves[1].ID); !strings.Contains(body, "Umlagerung (Zugang) · 3") {
		t.Error("Detail der Zielseite ohne „Umlagerung (Zugang)“")
	}
	// am Teil, auch nach Art sortiert: die beiden Seiten stehen zusammen
	_, paths := e.h.storagePaths(e.ctx)
	var labels []string
	for _, m := range e.h.partMovements(e.ctx, movesRefSight{}, p, paths, 10, listsort.Kind) {
		labels = append(labels, m.TypeLabel)
	}
	if got := strings.Join(labels, "|"); !strings.HasPrefix(got, "Zugang|Umlagerung") || !strings.Contains(got, "Umlagerung (Zugang)") || len(labels) != 3 {
		t.Errorf("Bewegungen am Teil nach Art: %s", got)
	}
	// am Ziel-Lagerort
	w := e.serve("/storage/{id}", e.h.StorageDetailPage, e.req("GET", "/storage/"+n2, uid, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Umlagerung (Zugang)") {
		t.Errorf("Lagerort: HTTP %d, „Umlagerung (Zugang)“ fehlt", w.Code)
	}
}
