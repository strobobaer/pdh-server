//go:build integration

// Schlussprüfung Baum und Detail – Paket 2 Material (0.82.100): Rechte und Zähler mit der
// Labor-Datenbank. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration
// -run 'StorageAPICreate|StocktakeBookPart|StockBookFixedNode|StorageChildCount|StorageCopyTop|PartClearInfra|MaterialBookLocsOnce' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// Schnittstelle: Unterort nur mit inventory.create in der Abteilung des Elternknotens,
// oberster Lagerort (immer ohne Abteilung) nur mit dem Recht überall. Die Web-Wege prüft der
// Handler (die Sperre lässt sie durch).
func TestStorageAPICreateDeptGate(t *testing.T) {
	e := newSREnv(t)
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.h.jwtSecret = "test-secret"
	rootA := e.node("SAC-A ", "lagerort", "", e.dA)
	rootB := e.node("SAC-B ", "lagerort", "", e.dB)
	rootFree := e.node("SAC-F ", "lagerort", "", "")
	createA := e.person("saca", "inventory.create@"+e.dA)
	createAll := e.person("sacx", "inventory.create")
	e.warm()
	gate := e.h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	post := func(uid, path string) int {
		s, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
		r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: s})
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		uid, path string
		want      int
	}{
		{createA, "/api/v1/storage/" + rootA + "/children", http.StatusTeapot},
		{createA, "/api/v1/storage/" + rootFree + "/children", http.StatusTeapot}, // ohne Abteilung: wie bisher
		{createA, "/api/v1/storage/" + rootB + "/children", http.StatusForbidden},
		{createA, "/api/v1/storage", http.StatusForbidden},
		{createA, "/api/v1/storage/", http.StatusForbidden},
		{createAll, "/api/v1/storage", http.StatusTeapot},
		{createAll, "/api/v1/storage/" + rootB + "/children", http.StatusTeapot},
		// Oberfläche: die Handler prüfen selbst (Meldung im Formular)
		{createA, "/storage/" + rootB + "/children-web", http.StatusTeapot},
		{createA, "/storage", http.StatusTeapot},
	} {
		if got := post(c.uid, c.path); got != c.want {
			t.Errorf("%s (%s): HTTP %d, erwartet %d", c.path, c.uid, got, c.want)
		}
	}
	// Oberfläche: Unterort unter B mit Recht nur in A abgelehnt (unverändert)
	w := e.serve("/storage/{id}/children-web", e.h.StorageAddChild,
		e.req("POST", "/storage/"+rootB+"/children-web", createA, url.Values{"name": {"SAC-X " + e.sfx}, "type": {"regal"}}))
	if w.Code != http.StatusForbidden {
		t.Errorf("Oberfläche Unterort unter B: HTTP %d", w.Code)
	}
}

// Inventur buchen: jede Zeile mit Buchung wie eine Einzelbuchung – am Ort ohne Abteilung zählt
// die Anlage des Teils.
func TestStocktakeBookPartRule(t *testing.T) {
	e := newSREnv(t)
	root := e.node("STB-L ", "lagerort", "", "")
	bin := e.node("STB-F ", "fach", root, "")
	plantB := e.plant("STB-AnlB ", e.dB)
	pB := e.part("STB-TeilB ", plantB)
	e.stock(pB, bin, 3)
	bookA := e.person("stbka", "inventory.book@"+e.dA, "inventory.correct@"+e.dA)
	bookB := e.person("stbkb", "inventory.book@"+e.dB, "inventory.correct@"+e.dB)
	e.warm()
	ih := inventory.NewHandler(inventory.NewService(inventory.NewRepository(e.pool)))
	ih.StocktakeAllowed = e.h.InventoryStocktakeAllowed
	as := bookA
	call := func(fn http.HandlerFunc, pattern, path string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, strings.NewReader(string(b)))
		req = req.WithContext(e.req("POST", path, as, nil).Context())
		return e.serve(pattern, fn, req)
	}
	w := call(ih.CreateStocktake, "/stocktake", "/stocktake", map[string]string{"from_node_id": bin, "to_node_id": bin})
	if w.Code != http.StatusCreated {
		t.Fatalf("Inventur am Ort ohne Abteilung: HTTP %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Data struct {
			Session struct{ ID string } `json:"session"`
			Items   []struct {
				ID     string  `json:"id"`
				PartID *string `json:"part_id"`
			} `json:"items"`
		} `json:"data"`
	}
	e.must(json.Unmarshal(w.Body.Bytes(), &res))
	sid := res.Data.Session.ID
	var counts []map[string]any
	for _, it := range res.Data.Items {
		if it.PartID != nil && *it.PartID == pB {
			counts = append(counts, map[string]any{"item_id": it.ID, "counted_qty": 1})
		}
	}
	if sid == "" || len(counts) != 1 {
		t.Fatalf("Inventur ohne Zeile des Teils: %s", w.Body.String())
	}
	t.Cleanup(func() {
		_ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Sessions: []string{sid}, SessionNodes: []string{sid}})
	})
	if w := call(ih.SubmitStocktakeCounts, "/stocktake/{sessionID}/count", "/stocktake/"+sid+"/count", map[string]any{"items": counts}); w.Code != http.StatusOK {
		t.Fatalf("zählen: HTTP %d %s", w.Code, w.Body.String())
	}
	book := func() *httptest.ResponseRecorder {
		return call(ih.BookStocktake, "/stocktake/{sessionID}/book", "/stocktake/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"})
	}
	if w := book(); w.Code != http.StatusServiceUnavailable {
		t.Errorf("ohne Prüfung je Teil: HTTP %d, erwartet 503", w.Code)
	}
	ih.StocktakeBookAllowed = e.h.InventoryStocktakeBookAllowed
	ih.StocktakeCancelAllowed = e.h.InventoryStocktakeCancelAllowed
	if w := book(); w.Code != http.StatusForbidden {
		t.Errorf("Teil mit Anlage in B, Recht nur in A: HTTP %d %s", w.Code, w.Body.String())
	}
	var qty float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, pB, bin).Scan(&qty))
	if qty != 3 {
		t.Errorf("trotz Ablehnung gebucht: Bestand %v", qty)
	}
	// Recht in B (Abteilung der Anlage): gebucht
	as = bookB
	if w := book(); w.Code != http.StatusOK {
		t.Errorf("mit Recht in B: HTTP %d %s", w.Code, w.Body.String())
	}
}

// Menüband: Material buchen mit festem Ort nach bookAllowedAt (Ort, sonst Anlage des Teils).
func TestStockBookFixedNode(t *testing.T) {
	e := newSREnv(t)
	free := e.node("SBF-F ", "lagerort", "", "")
	nodeA := e.node("SBF-A ", "lagerort", "", e.dA)
	plantB := e.plant("SBF-AnlB ", e.dB)
	pB := e.part("SBF-TeilB ", plantB)
	e.stock(pB, nodeA, 1) // Teil auch in A sichtbar
	bookA := e.person("sbfa", "inventory.view@"+e.dA, "inventory.book@"+e.dA)
	e.warm()
	acts := func(sel stockSel) stockActs {
		return e.h.stockActsFor(e.req("GET", "/inventory", bookA, nil), &BaseData{NewFrame: true, Lang: "de",
			Stock: &stockFrame{Page: "parts"}}, sel)
	}
	if a := acts(stockSel{}); !a.Book.OK {
		t.Errorf("ohne festen Ort: %+v", a.Book)
	}
	if a := acts(stockSel{NodeID: free, OpenID: pB}); a.Book.OK || a.PartBook.OK || !strings.Contains(a.Book.Why, "SRB") {
		t.Errorf("Ort ohne Abteilung, Anlage in B: %+v %+v", a.Book, a.PartBook)
	}
	if a := acts(stockSel{NodeID: nodeA, OpenID: pB}); !a.Book.OK || !a.PartBook.OK {
		t.Errorf("Ort in A: %+v %+v", a.Book, a.PartBook)
	}
	if a := acts(stockSel{NodeID: free}); !a.Book.OK {
		t.Errorf("Ort ohne Abteilung, kein Teil: %+v", a.Book)
	}
}

// Lagerort-Seite: Zähler der Unterorte aus denselben sichtbaren Zeilen wie die Tabelle.
func TestStorageChildCountVisible(t *testing.T) {
	e := newSREnv(t)
	root := e.node("SCC-L ", "lagerort", "", "")
	regal := e.node("SCC-R ", "regal", root, "")
	bin := e.node("SCC-F ", "fach", regal, "")
	pA := e.part("SCC-TeilA ", e.plant("SCC-AnlA ", e.dA))
	pB := e.part("SCC-TeilB ", e.plant("SCC-AnlB ", e.dB))
	e.stock(pA, bin, 2)
	e.stock(pB, bin, 2)
	uA := e.person("scca", "inventory.view@"+e.dA)
	all := e.person("sccx", "inventory.view")
	e.warm()
	e.inRepoRoot()
	count := func(uid string) string {
		w := e.serve("/storage/{id}", e.h.StorageDetailPage, e.req("GET", "/storage/"+root, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Lagerort: HTTP %d", w.Code)
		}
		b := w.Body.String()
		i := strings.Index(b, "SCC-R "+e.sfx+`<div class="rec-sub">`)
		if i < 0 {
			t.Fatal("Unterort fehlt")
		}
		j := strings.Index(b[i:], " Teile</span>")
		k := strings.LastIndex(b[i:i+j], ">")
		return b[i+k+1 : i+j]
	}
	if got := count(uA); got != "1" {
		t.Errorf("Recht nur in A: Unterort zählt %s Teile, erwartet 1 (fremdes Teil nicht)", got)
	}
	if got := count(all); got != "2" {
		t.Errorf("Recht überall: %s Teile, erwartet 2", got)
	}
}

// Kopie ganz oben (ohne Abteilung): nur mit inventory.create überall.
func TestStorageCopyTopNeedsCreateAll(t *testing.T) {
	e := newSREnv(t)
	src := e.node("SCT-Q ", "lagerort", "", "")
	editA := e.person("scta", "inventory.edit@"+e.dA, "inventory.create@"+e.dA)
	editAll := e.person("sctx", "inventory.edit", "inventory.create")
	e.warm()
	copyAs := func(uid, name string) (string, int) {
		w := e.serve("/storage/{id}/copy", e.h.StorageCopyWeb, e.req("POST", "/storage/"+src+"/copy", uid, url.Values{"c_prefix": {name}}))
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM storage_nodes WHERE name = $1`, name).Scan(&n))
		var id string
		_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM storage_nodes WHERE name = $1`, name).Scan(&id)
		if id != "" {
			e.nodes = append(e.nodes, id)
		}
		return w.Header().Get("Location"), n
	}
	loc, n := copyAs(editA, "SCT-K1 "+e.sfx)
	if n != 0 || !strings.Contains(loc, "err=") {
		t.Errorf("Recht nur in A: angelegt %d, Antwort %s", n, loc)
	}
	if _, n = copyAs(editAll, "SCT-K2 "+e.sfx); n != 1 {
		t.Errorf("Recht überall: angelegt %d", n)
	}
}

// Anlage am Teil entfernen: wäre das Teil danach für alle sichtbar, nur mit Recht überall.
func TestPartClearInfraNeedsAll(t *testing.T) {
	e := newSREnv(t)
	plantA := e.plant("PCI-AnlA ", e.dA)
	p := e.part("PCI-Teil ", plantA)
	editA := e.person("pcia", "inventory.view@"+e.dA, "inventory.edit@"+e.dA)
	e.warm()
	save := func(uid string) string {
		form := url.Values{"part_number": {"PCI-Teil " + e.sfx}, "name": {"PCI-Teil"}, "unit": {"Stk"}, "infrastructure_id": {""}}
		w := e.serve("/inventory/{id}/master", e.h.PartMasterSaveWeb, e.req("POST", "/inventory/"+p+"/master", uid, form))
		return w.Header().Get("Location")
	}
	infra := func() string {
		var s string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM spare_parts WHERE id = $1::uuid`, p).Scan(&s))
		return s
	}
	if loc := save(editA); !strings.Contains(loc, "err=") || infra() != plantA {
		t.Errorf("Recht nur in A, ohne Lagerort: %s, Anlage %q", loc, infra())
	}
	// mit Bestand an einem Ort in A behält das Teil eine Abteilung – erlaubt
	e.stock(p, e.node("PCI-A ", "lagerort", "", e.dA), 1)
	if loc := save(editA); strings.Contains(loc, "err=") || infra() != "" {
		t.Errorf("mit Ort in A: %s, Anlage %q", loc, infra())
	}
}

// Material buchen: je Teil und Ort eine Zeile (Anlage per EXISTS statt Join).
func TestMaterialBookLocsOnce(t *testing.T) {
	e := newSREnv(t)
	free := e.node("MBL-F ", "lagerort", "", "")
	p := e.part("MBL-Teil ", e.plant("MBL-AnlA ", e.dA))
	e.stock(p, free, 4)
	rows, err := e.pool.Query(e.ctx, bookLocsSQL, []string{p}, []string{e.dA})
	e.must(err)
	n := 0
	for rows.Next() {
		n++
	}
	rows.Close()
	if n != 1 {
		t.Errorf("Bestandszeilen: %d, erwartet 1", n)
	}
	rows, err = e.pool.Query(e.ctx, bookLocsSQL, []string{p}, []string{e.dB})
	e.must(err)
	n = 0
	for rows.Next() {
		n++
	}
	rows.Close()
	if n != 0 {
		t.Errorf("fremde Abteilung: %d Zeilen", n)
	}
}
