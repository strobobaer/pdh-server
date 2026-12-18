//go:build integration

// Rechte der Inventur (0.82.103) über die echte Kette der Schnittstelle: Rechte-Sperre,
// Anmeldung (middleware.Auth), Handler. Dazu die Auskunft für die Seite (stocktakeRightsFor).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Stocktake ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/middleware"
)

// stAPI: die Lager-Schnittstellen wie in main.go verdrahtet.
type stAPI struct {
	*srEnv
	ih            *inventory.Handler
	sh            *storage.Handler
	routes, chain http.Handler // Wege ohne und mit Rechte-Sperre
}

func newSTAPI(t *testing.T) *stAPI {
	e := newSREnv(t)
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.h.jwtSecret = "test-secret"
	a := &stAPI{srEnv: e, ih: inventory.NewHandler(e.h.inv), sh: storage.NewHandler(e.h.storage)}
	a.ih.Sight, a.sh.Sight = e.h.StockSight, e.h.StockSight
	a.ih.AssetAllowed = e.h.PartAssetAllowed
	a.ih.BookAllowed = e.h.InventoryBookAllowed
	a.ih.StocktakeAllowed = e.h.InventoryStocktakeAllowed
	a.ih.StocktakeBookAllowed = e.h.InventoryStocktakeBookAllowed
	a.ih.StocktakeCancelAllowed = e.h.InventoryStocktakeCancelAllowed
	a.ih.StocktakePartsAllowed = e.h.InventoryStocktakePartsAllowed
	a.ih.StocktakeNames = e.h.InventoryStocktakeNames
	a.ih.StocktakeItems = e.h.InventoryStocktakeItems
	a.ih.MovementTexts = e.h.InventoryMovementTexts
	rt := chi.NewRouter()
	rt.Mount("/api/v1/inventory", a.ih.Routes("test-secret"))
	rt.Mount("/api/v1/storage", a.sh.Routes("test-secret"))
	a.routes, a.chain = rt, e.h.PermissionGateMiddleware(rt)
	return a
}

// call: Anfrage an die Inventur mit dem Token der Person (wie das Fenster im Browser).
func (a *stAPI) call(uid, method, path string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	return a.callInv(uid, method, "/stocktake"+path, body)
}

// callInv: wie call für einen Weg unter /api/v1/inventory.
func (a *stAPI) callInv(uid, method, path string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	b, err := json.Marshal(body)
	a.must(err)
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	a.must(err)
	r := httptest.NewRequest(method, "/api/v1/inventory"+path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	w := httptest.NewRecorder()
	a.chain.ServeHTTP(w, r)
	return w
}

// terminal: Systembenutzer mit inventory.book überall.
func (a *stAPI) terminal(name string) string {
	a.t.Helper()
	id := a.person(name, "inventory.book")
	a.exec(`UPDATE users SET is_system_user = true WHERE id = $1::uuid`, id)
	return id
}

// start: Inventur über die Schnittstelle anlegen.
func (a *stAPI) start(uid, from, to string) (string, []*inventory.StocktakeItem) {
	a.t.Helper()
	w := a.call(uid, "POST", "", map[string]string{"from_node_id": from, "to_node_id": to})
	if w.Code != http.StatusCreated {
		a.t.Fatalf("Inventur anlegen: HTTP %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Data struct {
			Session inventory.StocktakeSession `json:"session"`
			Items   []*inventory.StocktakeItem `json:"items"`
		} `json:"data"`
	}
	a.must(json.Unmarshal(w.Body.Bytes(), &res))
	a.t.Cleanup(func() { // vor den Benutzern (person): Inventur und Buchungen verweisen auf sie
		_ = testdb.PurgeStock(context.Background(), a.pool, testdb.Scope{Sessions: []string{res.Data.Session.ID}, SessionNodes: []string{res.Data.Session.ID}})
	})
	return res.Data.Session.ID, res.Data.Items
}

// want: Anfrage mit erwartetem Code und Text.
func (a *stAPI) want(name, uid, method, path string, body any, code int, text string) string {
	a.t.Helper()
	w := a.call(uid, method, path, body)
	if w.Code != code || !strings.Contains(w.Body.String(), text) {
		a.t.Errorf("%s: HTTP %d %s, erwartet %d %q", name, w.Code, w.Body.String(), code, text)
	}
	return w.Body.String()
}

type stCount struct {
	ItemID string  `json:"item_id"`
	PartID string  `json:"part_id,omitempty"`
	Qty    float64 `json:"counted_qty"`
}

func counts(c ...stCount) map[string]any { return map[string]any{"items": c} }

// Wie das Fenster „Inventur“: anlegen, Liste, öffnen, zählen, buchen – mit den Rechten der
// angemeldeten Person (bis 0.82.102 prüfte die Schnittstelle einen Gast).
func TestStocktakeAPIChain(t *testing.T) {
	a := newSTAPI(t)
	root := a.node("SC-L ", "lagerort", "", "")
	binA := a.node("SC-A ", "fach", root, a.dA)
	binB := a.node("SC-B ", "fach", root, a.dB)
	p := a.part("SC-P ", "")
	a.stock(p, binA, 5)
	counter := a.person("scba", "inventory.book@"+a.dA)
	booker := a.person("scbc", "inventory.book@"+a.dA, "inventory.correct@"+a.dA)
	other := a.person("scbb", "inventory.book@"+a.dB, "inventory.correct")
	viewer := a.person("scvw", "inventory.view")
	term := a.terminal("scterm")
	a.warm()

	sid, items := a.start(counter, binA, binA)
	sidB, _ := a.start(other, binB, binB)
	if len(items) != 1 {
		t.Fatalf("Zeilen: %+v", items)
	}
	// das Fenster zeigt die Antwort auf das Anlegen gleich als Zählliste: Namen müssen dabei sein
	if items[0].PartName == "" || !strings.HasPrefix(items[0].PartNumber, "SC-P ") || !strings.HasPrefix(items[0].StorageName, "SC-A ") {
		t.Errorf("Zeile nach dem Anlegen ohne Namen: %+v", items[0])
	}
	row := items[0].ID
	for _, c := range []struct {
		name, uid string
		own, sees bool
	}{{"zählt in A", counter, true, true}, {"Recht in B", other, false, true}, {"nur Ansicht", viewer, false, false}, {"Terminal", term, false, false}} {
		body := a.want(c.name+", Liste", c.uid, "GET", "/open", nil, 200, `"data":[`)
		if strings.Contains(body, sid) != c.own || strings.Contains(body, sidB) != (c.sees && !c.own) {
			t.Errorf("%s: offene Inventuren %s", c.name, body)
		}
		code, text := 404, "Inventur nicht gefunden"
		if c.own {
			code, text = 200, row
		}
		a.want(c.name+", öffnen", c.uid, "GET", "/"+sid, nil, code, text)
	}
	a.want("unbekannte Inventur", counter, "GET", "/"+binA, nil, 404, "Inventur nicht gefunden")
	a.want("keine Kennung", counter, "GET", "/xyz", nil, 404, "Inventur nicht gefunden")
	a.want("Terminal zählt", term, "POST", "/"+sid+"/count", counts(stCount{ItemID: row, Qty: 1}), 403, "Terminal")
	a.want("fremd zählt", other, "POST", "/"+sid+"/count", counts(stCount{ItemID: row, Qty: 1}), 403, "")

	a.want("negative Menge", counter, "POST", "/"+sid+"/count", counts(stCount{ItemID: row, Qty: -1}), 400, "negativ")
	a.want("fremde Zeile", counter, "POST", "/"+sid+"/count", counts(stCount{ItemID: binA, Qty: 1}), 400, "gehört nicht")
	a.want("zählen", counter, "POST", "/"+sid+"/count", counts(stCount{ItemID: row, Qty: 3}), 200, "gespeichert")
	// Review Focus 5: zählen ja, buchen nein
	a.want("buchen ohne Korrektur", counter, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 403, "für das Buchen der Inventur fehlt das Recht Bestandskorrektur")
	if q := a.stockAt(p, binA); q != 5 {
		t.Errorf("trotz Ablehnung gebucht: Bestand %v", q)
	}
	var after []inventory.PartAtNode // Folgen nach dem Buchen (main.go: StocktakeBooked)
	a.ih.StocktakeBooked = func(_ context.Context, pairs []inventory.PartAtNode) { after = append(after, pairs...) }
	a.want("buchen", booker, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 200, "gebucht")
	if len(after) != 1 || after[0] != (inventory.PartAtNode{PartID: p, NodeID: binA}) {
		t.Errorf("Folgen der Buchung: %v", after)
	}
	if q := a.stockAt(p, binA); q != 3 {
		t.Errorf("Bestand %v, erwartet 3", q)
	}
	for _, x := range []struct {
		path string
		body any
	}{{"/book", map[string]any{"reason": "Test ohne Bestätigung"}}, {"/cancel", map[string]any{"reason": "Test ohne Bestätigung"}}, {"/count", counts(stCount{ItemID: row, Qty: 9})},
		{"/items", map[string]string{"storage_node_id": binA, "part_id": p}}} {
		a.want("nach dem Buchen "+x.path, booker, "POST", "/"+sid+x.path, x.body, 409, "Inventur ist nicht mehr offen")
	}
	a.want("abbrechen", other, "POST", "/"+sidB+"/cancel", map[string]any{"reason": "Test ohne Bestätigung"}, 200, "abgebrochen")
	a.want("zweimal abbrechen", other, "POST", "/"+sidB+"/cancel", map[string]any{"reason": "Test ohne Bestätigung"}, 409, "Inventur ist nicht mehr offen")
}

// Anlegen: das Recht gilt an allen Orten des Bereichs, auch an einem Oberort ohne Bestand.
func TestStocktakeAPIInnerNode(t *testing.T) {
	a := newSTAPI(t)
	root := a.node("SO-L ", "lagerort", "", a.dB)
	mid := a.node("SO-M ", "regal", root, a.dA)
	a.node("SO-F ", "fach", mid, "")
	p := a.part("SO-P ", "")
	a.stock(p, mid, 5)
	onlyA := a.person("soba", "inventory.book@"+a.dA)
	a.warm()
	a.want("Oberort fremd", onlyA, "POST", "", map[string]string{"from_node_id": root, "to_node_id": root}, 403, stocktakeNoBook)
	if _, items := a.start(onlyA, mid, mid); len(items) != 2 {
		t.Errorf("Zeilen: %d, erwartet Bestand am Regal und leeres Fach", len(items))
	}
	a.want("buchen am Oberort der Inventur", onlyA, "GET", "/open", nil, 200, "SO-M ")
	if w := a.callInv(onlyA, "POST", "/book", map[string]any{"part_id": p, "type": "in", "qty": 1, "storage_node_id": mid}); w.Code == 201 || !strings.Contains(w.Body.String(), "nventur") {
		t.Errorf("buchen während der Inventur: HTTP %d %s", w.Code, w.Body.String())
	}
}

// Liste und Inventur nennen Orte, die die Person nicht sehen darf, nicht beim Namen.
func TestStocktakeAPIPlaceNames(t *testing.T) {
	a := newSTAPI(t)
	root := a.node("SG-Geheim ", "lagerort", "", a.dB) // leerer Oberort einer anderen Abteilung
	off := a.node("SG-Ehemals ", "lagerort", "", a.dB)
	a.node("SG-F ", "fach", root, a.dA)
	a.node("SG-G ", "fach", off, a.dA)
	own := a.node("SG-Eigen ", "lagerort", "", a.dA)
	all, onlyA := a.person("sgal", "inventory.book"), a.person("sgba", "inventory.book@"+a.dA)
	a.warm()
	sid, _ := a.start(all, root, root)
	sidOff, _ := a.start(all, off, off)
	sidOwn, _ := a.start(onlyA, own, own)
	a.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, off)
	body := a.want("Liste", onlyA, "GET", "/open", nil, 200, sid)
	for _, want := range []string{sidOff, sidOwn, `"from_name":"Lagerort einer anderen Abteilung"`, `"to_name":"Lagerort nicht mehr aktiv"`, `"from_name":"SG-Eigen `} {
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %q: %s", want, body)
		}
	}
	body += a.want("öffnen", onlyA, "GET", "/"+sid, nil, 200, `"from_name":"Lagerort einer anderen Abteilung"`)
	body += a.want("öffnen, nicht mehr aktiv", onlyA, "GET", "/"+sidOff, nil, 200, "nicht mehr aktiv")
	if strings.Contains(body, "Geheim") || strings.Contains(body, "Ehemals") {
		t.Errorf("Name eines fremden Orts: %s", body)
	}
	a.want("Recht überall", all, "GET", "/"+sid, nil, 200, `"from_name":"SG-Geheim `)
	a.want("Recht überall, nicht mehr aktiv", all, "GET", "/open", nil, 200, `"to_name":"SG-Ehemals `)
	a.ih.StocktakeNames = nil // nicht verdrahtet: keine Namen
	if body = a.want("nicht verdrahtet", all, "GET", "/"+sid, nil, 200, sid); strings.Contains(body, "Geheim") {
		t.Errorf("ohne Prüfung mit Namen: %s", body)
	}
}

// Buchen: inventory.book an allen Orten, inventory.correct an mindestens einem – und je Zeile
// mit Differenz beide Rechte am Ort bzw. an der Anlage des Teils.
func TestStocktakeBookCorrect(t *testing.T) {
	a := newSTAPI(t)
	root := a.node("SK-L ", "lagerort", "", "")
	binA := a.node("SK-A ", "fach", root, a.dA)
	binB := a.node("SK-B ", "fach", root, a.dB)
	free := a.node("SK-F ", "fach", root, "")
	pA, pB := a.part("SK-PA ", ""), a.part("SK-PB ", "")
	pPlantB := a.part("SK-PF ", a.plant("SK-AnlB ", a.dB))
	none := a.person("sknone", "inventory.book")
	corrA := a.person("skcora", "inventory.book", "inventory.correct@"+a.dA)
	corrOnly := a.person("skcoro", "inventory.correct")
	all := a.person("skall", "inventory.book", "inventory.correct")
	bookA := a.person("skba", "inventory.book@"+a.dA, "inventory.correct")
	a.warm()
	pair := func(p, n string) []inventory.PartAtNode { return []inventory.PartAtNode{{PartID: p, NodeID: n}} }
	ab := []string{binA, binB}
	for _, c := range []struct {
		name, uid string
		nodes     []string
		pairs     []inventory.PartAtNode
		code      int
		msg       string
	}{
		{"ohne Differenz, keine Korrektur", none, ab, nil, 403, stocktakeNoCorrect},
		{"ohne Differenz, Korrektur an einem Ort", corrA, ab, nil, 0, ""},
		{"ohne Differenz, Korrektur nur an fremdem Ort", corrA, []string{binB}, nil, 403, stocktakeNoCorrect},
		{"Differenz am Ort mit Korrektur", corrA, ab, pair(pA, binA), 0, ""},
		{"Differenz am Ort ohne Korrektur", corrA, ab, append(pair(pA, binA), pair(pB, binB)...), 403, stocktakeNoCorrect},
		{"Ort ohne Abteilung, Anlage in B", corrA, []string{free}, pair(pPlantB, free), 403, stocktakeNoCorrect},
		{"Ort und Teil ohne Abteilung", corrA, []string{free}, pair(pA, free), 0, ""},
		{"Korrektur ohne Buchen", corrOnly, ab, nil, 403, "Lager buchen"},
		{"Buchen nicht an allen Orten", bookA, ab, nil, 403, stocktakeNoBook},
		{"Buchen fehlt an der Anlage des Teils", bookA, []string{free}, pair(pPlantB, free), 403, "für ein Teil dieser Inventur fehlt das Recht zum Buchen"},
		{"beides überall", all, append(ab, free), append(pair(pB, binB), pair(pPlantB, free)...), 0, ""},
	} {
		code, msg := a.h.InventoryStocktakeBookAllowed(a.req("POST", "/", c.uid, nil), c.nodes, c.pairs)
		if code != c.code || !strings.Contains(msg, c.msg) {
			t.Errorf("%s: %d %q, erwartet %d %q", c.name, code, msg, c.code, c.msg)
		}
	}
	// Abteilungen nicht lesbar: 500, kein fehlendes Recht
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := a.req("POST", "/", all, nil)
	r = r.WithContext(context.WithValue(ctx, "user", getUser(r)))
	if code, _ := a.h.InventoryStocktakeBookAllowed(r, ab, pair(pA, binA)); code != http.StatusInternalServerError {
		t.Errorf("Ladefehler: %d, erwartet 500", code)
	}
	if code, _ := a.h.InventoryStocktakeAllowed(a.req("POST", "/", bookA, nil), []string{strings.ToUpper(binB)}); code != http.StatusForbidden {
		t.Errorf("fremder Ort in Großbuchstaben: %d", code)
	}
	// Schnittstelle: Person nicht ladbar ist 500, eine unbekannte Person 403
	for id, want := range map[string]int{all: http.StatusInternalServerError, binA: http.StatusForbidden} {
		c := ctx
		if want == http.StatusForbidden {
			c = a.ctx
		}
		api := httptest.NewRequest("POST", "/", nil)
		api = api.WithContext(context.WithValue(c, middleware.UserIDKey, id))
		if code, _ := a.h.InventoryStocktakeAllowed(api, ab); code != want {
			t.Errorf("Person %s: %d, erwartet %d", id, code, want)
		}
	}
	if rt, err := a.h.stocktakeRightsFor(r, []*inventory.StocktakeItem{{StorageNodeID: binA}}); err == nil || rt != (stocktakeRights{}) {
		t.Errorf("Rechte bei Ladefehler: %+v %v", rt, err)
	}

	// über die Schnittstelle: die Differenz am Ort ohne Korrektur-Recht verhindert die ganze Buchung
	a.stock(pA, binA, 5)
	a.stock(pB, binB, 4)
	sid, items := a.start(corrA, binA, binB)
	var body []stCount
	for _, it := range items {
		body = append(body, stCount{ItemID: it.ID, Qty: it.ExpectedQty - 1})
	}
	a.want("zählen", corrA, "POST", "/"+sid+"/count", counts(body...), 200, "")
	rights := func(uid string) stocktakeRights {
		t.Helper()
		got, err := a.h.inv.GetStocktakeItems(a.ctx, sid)
		a.must(err)
		rt, err := a.h.stocktakeRightsFor(a.req("GET", "/", uid, nil), got)
		a.must(err)
		return rt
	}
	for uid, want := range map[string]stocktakeRights{
		corrA: {See: true, Count: true, BookWhy: stocktakeNoCorrect},
		none:  {See: true, Count: true, BookWhy: stocktakeNoCorrect},
		all:   {See: true, Count: true, Book: true},
		bookA: {BookWhy: stocktakeNoBook},
	} {
		if got := rights(uid); got != want {
			t.Errorf("Rechte: %+v, erwartet %+v", got, want)
		}
	}
	a.want("Differenz in B ohne Korrektur", corrA, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 403, stocktakeNoCorrect)
	if x, y := a.stockAt(pA, binA), a.stockAt(pB, binB); x != 5 || y != 4 {
		t.Errorf("trotz Ablehnung gebucht: %v %v", x, y)
	}
	for i, it := range items { // in B keine Differenz mehr
		if it.StorageNodeID == binB {
			body[i].Qty = it.ExpectedQty
		}
	}
	a.want("neu zählen", corrA, "POST", "/"+sid+"/count", counts(body...), 200, "")
	if got := rights(corrA); !got.Book {
		t.Errorf("Rechte ohne Differenz in B: %+v", got)
	}
	a.want("Differenz nur in A", corrA, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 200, "gebucht")
	if x, y := a.stockAt(pA, binA), a.stockAt(pB, binB); x != 4 || y != 4 {
		t.Errorf("Bestand %v %v, erwartet 4 und 4", x, y)
	}
}

// Teile ergänzen und zuordnen: nur Teile, die die Person sieht; ohne Verdrahtung abgelehnt.
func TestStocktakeItemsPartVisible(t *testing.T) {
	a := newSTAPI(t)
	binA := a.node("SI-A ", "lagerort", "", a.dA)
	nB := a.node("SI-B ", "lagerort", "", a.dB)
	foreign := a.part("SI-PB ", "")
	a.stock(foreign, nB, 1)
	mine, second, gone := a.part("SI-P1 ", ""), a.part("SI-P2 ", ""), a.part("SI-P3 ", "")
	a.exec(`UPDATE spare_parts SET active = false WHERE id = $1::uuid`, gone)
	p := a.person("siba", "inventory.book@"+a.dA)
	a.warm()
	sid, items := a.start(p, binA, binA)
	add := func(part string) map[string]string {
		return map[string]string{"storage_node_id": binA, "part_id": part}
	}
	const missing = "das Ersatzteil gibt es nicht"
	for name, part := range map[string]string{"fremd": foreign, "inaktiv": gone, "unbekannt": nB, "keine Kennung": "x", "leer": ""} {
		a.want("ergänzen, "+name, p, "POST", "/"+sid+"/items", add(part), 400, missing)
	}
	a.want("zuordnen, fremd", p, "POST", "/"+sid+"/count", map[string]any{"items": []any{
		map[string]any{"item_id": items[0].ID, "part_id": mine}, // ohne Menge, zählt als Zeile mit
		stCount{ItemID: items[0].ID, PartID: mine, Qty: 1}, stCount{ItemID: items[0].ID, PartID: foreign, Qty: 1}}}, 400, `"error":"zeile 3: `+missing)
	a.want("zuordnen", p, "POST", "/"+sid+"/count", counts(stCount{ItemID: items[0].ID, PartID: mine, Qty: 1}), 200, "")
	a.want("veraltetes Fenster", p, "POST", "/"+sid+"/count", map[string]any{"items": []any{
		map[string]any{"item_id": items[0].ID, "seen_part_id": "", "counted_qty": 0}}}, 409, `"error":"Zeile 1: die Zeile wurde inzwischen geändert`)
	a.want("ergänzen", p, "POST", "/"+sid+"/items", add(second), 201, `"part_number"`)
	a.want("doppelt", p, "POST", "/"+sid+"/items", add(second), 400, "schon in der Zählliste")
	a.want("fremder Ort", p, "POST", "/"+sid+"/items", map[string]string{"storage_node_id": nB, "part_id": mine}, 400, "gehört nicht zu dieser Inventur")
	a.ih.StocktakePartsAllowed = nil
	a.want("nicht verdrahtet", p, "POST", "/"+sid+"/items", add(mine), 503, "")
	a.ih.StocktakeAllowed = nil
	a.want("Liste nicht verdrahtet", p, "GET", "/open", nil, 503, "")
	a.want("Inventur nicht verdrahtet", p, "GET", "/"+sid, nil, 503, "")
}

// Buchen über die Schnittstelle mit der angemeldeten Person (bis 0.82.102 prüfte auch
// InventoryBookAllowed einen Gast): Zugang, Bezug auf eine Anlage, Umbuchen mit beiden Seiten.
func TestInventoryBookAPIChain(t *testing.T) {
	a := newSTAPI(t)
	nA := a.node("IB-A ", "lagerort", "", a.dA)
	nA2 := a.node("IB-A2 ", "lagerort", "", a.dA)
	nB := a.node("IB-B ", "lagerort", "", a.dB)
	plantA, plantB := a.plant("IB-AnlA ", a.dA), a.plant("IB-AnlB ", a.dB)
	p := a.part("IB-P ", "")
	booker := a.person("ibba", "inventory.book@"+a.dA)
	viewer := a.person("ibvw", "inventory.view")
	term := a.terminal("ibterm")
	t.Cleanup(func() { // vor den Benutzern: die Buchungen verweisen auf sie
		_ = testdb.PurgeStock(context.Background(), a.pool, testdb.Scope{Parts: []string{p}})
	})
	a.warm()
	body := func(typ string, qty float64, extra ...string) map[string]any {
		m := map[string]any{"type": typ, "part_id": p, "storage_node_id": nA, "qty": qty}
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
		{"ohne Recht", viewer, body("in", 5), 403, "inventory.book"},
		{"Terminal", term, body("in", 5), 403, "Terminals buchen über die Seite"},
		{"Zugang", booker, body("in", 5), 201, `"qty_after":5`},
		{"Korrektur nur mit Buchen", booker, body("correction", 1), 403, "keine Berechtigung für diesen Lagerort"},
		{"Abgang für eigene Anlage", booker, body("out", 1, "infrastructure_id", plantA), 201, `"qty_after":4`},
		{"Abgang für fremde Anlage", booker, body("out", 1, "infrastructure_id", plantB), 403, "Recht zum Buchen"},
		{"umbuchen an fremden Ort", booker, body("transfer", 3, "to_storage_node_id", nB), 403, "Ziel-Lagerort"},
		{"Terminal bucht um", term, body("transfer", 3, "to_storage_node_id", nA2), 403, "Terminals buchen über die Seite"},
		{"umbuchen", booker, body("transfer", 3, "to_storage_node_id", nA2), 201, `"transfer_id"`},
	} {
		w := a.callInv(c.uid, "POST", "/book", c.body)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.text) {
			t.Errorf("%s: HTTP %d %s, erwartet %d %q", c.name, w.Code, w.Body.String(), c.code, c.text)
		}
	}
	if x, y, z := a.stockAt(p, nA), a.stockAt(p, nA2), a.stockAt(p, nB); x != 1 || y != 3 || z != 0 {
		t.Errorf("Bestand Quelle %v, Ziel %v, fremd %v, erwartet 1, 3, 0", x, y, z)
	}
	if by := a.id(`SELECT created_by::text FROM stock_movements WHERE part_id = $1::uuid AND type = 'transfer'`, p); by != booker {
		t.Errorf("umgebucht von %s, erwartet %s", by, booker)
	}
}

// main.go hängt alle Prüfungen der Inventur und der Lager-Schnittstelle ein (ohne sie lehnt die Schnittstelle alles ab).
func TestStocktakeHooksWired(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"StocktakeAllowed", "StocktakeBookAllowed", "StocktakePartsAllowed", "StocktakeNames", "StocktakeItems", "MovementTexts"} {
		if !strings.Contains(string(b), "invHandler."+n+" = webHandler.Inventory"+n) {
			t.Errorf("main.go: %s nicht eingehängt", n)
		}
	}
	for _, line := range []string{"invHandler.Sight, storageHandler.Sight = webHandler.StockSight, webHandler.StockSight", "invHandler.AssetAllowed = webHandler.PartAssetAllowed"} {
		if !strings.Contains(string(b), line) {
			t.Errorf("main.go: %q fehlt", line)
		}
	}
}

// Lehnt ein Datenbank-Auslöser ab (Teil oder Lagerplatz gesperrt, Migration 073), nennt die
// Schnittstelle den Grund – das Fenster „Inventur“ zeigt sonst nur „gerade nicht erreichbar“.
func TestStocktakeAPIRefusal(t *testing.T) {
	a := newSTAPI(t)
	node, part := a.node("SF-Fach ", "fach", "", ""), a.part("SF-P ", "")
	a.stock(part, node, 5)
	boss := a.person("sfbo", "inventory.book", "inventory.correct")
	a.warm()
	sid, items := a.start(boss, node, node)
	a.want("zählen", boss, "POST", "/"+sid+"/count", counts(stCount{ItemID: items[0].ID, Qty: 4}), 200, "gespeichert")
	a.exec(`UPDATE spare_parts SET locked_at = NOW() WHERE id = $1::uuid`, part)
	body := a.want("buchen mit gesperrtem Teil", boss, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, http.StatusConflict, "ist gesperrt – keine Buchung möglich")
	if strings.Contains(body, "SQLSTATE") || strings.Contains(body, "ERROR") {
		t.Errorf("Datenbanktext in der Antwort: %s", body)
	}
	a.exec(`UPDATE spare_parts SET locked_at = NULL WHERE id = $1::uuid`, part)
	a.want("danach", boss, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 200, "gebucht")
}

// Ein Ort ohne Abteilung darf von allen gezählt werden, dort kann aber ein Teil liegen, das nach den
// Regeln des Lagers (stock_scope.go) zu einer anderen Abteilung gehört: zählbar, aber ohne Nummer,
// Name und EAN – auf der Seite, an der Schnittstelle und in Fehlertexten. An einem Ort der eigenen
// Abteilung steht jedes Teil beim Namen, auch wenn sein Bestand inzwischen 0 ist.
func TestStocktakeForeignParts(t *testing.T) {
	a := newSTAPI(t)
	x := &stWeb{srEnv: a.srEnv, rt: chi.NewRouter()}
	x.inRepoRoot()
	x.rt.Get("/inventory/stocktake/{id}", a.h.StocktakePage)
	x.rt.Post("/inventory/stocktake/{id}/counts", a.h.StocktakeCountsWeb)
	root := a.node("FP-Halle ", "lagerort", "", "")
	free, own := a.node("FP-Frei ", "fach", root, ""), a.node("FP-Eigen ", "fach", root, a.dA)
	plantB := a.plant("FP-Anlage ", a.dB)
	foreign, ownPlace, mine := a.part("FPFREMD ", plantB), a.part("FPHIER ", plantB), a.part("FPMEINS ", "")
	for i, p := range []string{foreign, ownPlace, mine} {
		a.exec(`UPDATE spare_parts SET ean = $2 WHERE id = $1::uuid`, p, "40063813330"+string(rune('1'+i))+"1")
	}
	a.stock(foreign, free, 3)
	a.stock(ownPlace, own, 2)
	a.stock(mine, free, 1)
	anna, chef := a.person("fpan", "inventory.book@"+a.dA, "inventory.view@"+a.dA), a.person("fpch", "inventory.book", "inventory.view")
	a.warm()
	const neutral = "Ersatzteil einer anderen Abteilung"
	check := func(name, body string, hidden bool) {
		t.Helper()
		if strings.Contains(body, "FPFREMD") == hidden || (hidden && strings.Contains(body, "4006381333011")) {
			t.Errorf("%s: Nummer, Name oder EAN des fremden Teils, erwartet %v", name, !hidden)
		}
		if strings.Contains(body, neutral) != hidden || !strings.Contains(body, "FPHIER") || !strings.Contains(body, "FPMEINS") {
			t.Errorf("%s: neutrale Bezeichnung %v, erwartet %v; übrige Teile beim Namen", name, !hidden, hidden)
		}
	}
	w := a.call(anna, "POST", "", map[string]string{"from_node_id": root, "to_node_id": root})
	var res struct {
		Data struct {
			Session inventory.StocktakeSession `json:"session"`
			Items   []*inventory.StocktakeItem `json:"items"`
		} `json:"data"`
	}
	a.must(json.Unmarshal(w.Body.Bytes(), &res))
	sid := res.Data.Session.ID
	t.Cleanup(func() { _ = testdb.PurgeStock(context.Background(), a.pool, testdb.Scope{Sessions: []string{sid}}) })
	check("Schnittstelle, anlegen", w.Body.String(), true)
	check("Schnittstelle, öffnen", a.call(anna, "GET", "/"+sid, nil).Body.String(), true)
	check("Schnittstelle, Recht überall", a.call(chef, "GET", "/"+sid, nil).Body.String(), false)
	page := "/inventory/stocktake/" + sid
	html := x.page(anna, page, 200)
	check("Seite", html, true)
	check("Seite, Recht überall", x.page(chef, page, 200), false)
	// zählen geht wie bei jeder Zeile; ein Konflikt nennt das Teil auch nur neutral
	row := x.rowOf(html, foreign)
	one := stocktakeCount{ID: row, Seen: foreign, Qty: "4"}
	check("Antwort auf das Zählen", x.json("zählen", anna, page+"/counts", stItems(one), 200).HTML, true)
	one.Qty = "9"
	if r := x.json("Konflikt", anna, page+"/counts", stItems(one), http.StatusConflict); strings.Contains(r.Error, "FPFREMD") || !strings.Contains(r.Error, neutral) {
		t.Errorf("Fehlertext: %s", r.Error)
	}
	// geschlossen, der Bestand am eigenen Ort ist inzwischen 0
	a.must(a.h.inv.CancelStocktake(context.Background(), sid, anna, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	a.exec(`UPDATE spare_part_stock SET qty = 0 WHERE part_id = $1::uuid`, ownPlace)
	check("abgebrochene Inventur", x.page(anna, page, 200), true)
	a.ih.StocktakeItems = nil // nicht verdrahtet: keine Teile beim Namen
	if b := a.call(chef, "GET", "/"+sid, nil).Body.String(); strings.Contains(b, "FPFREMD") || strings.Contains(b, "FPMEINS") {
		t.Errorf("ohne Prüfung: %s", b)
	}
}

// Angelegt, aber danach nicht lesbar: 201 mit der Kennung und ohne Zeilen (keine namenlosen Rohdaten).
func TestStocktakeAPICreateUnreadable(t *testing.T) {
	a := newSTAPI(t)
	node, part := a.node("SU-Fach ", "fach", "", ""), a.part("SU-P ", "")
	a.stock(part, node, 5)
	anna := a.person("suan", "inventory.book")
	a.warm()
	a.ih.StocktakeItems = func(*http.Request, []*inventory.StocktakeItem) error { return context.DeadlineExceeded }
	sid, items := a.start(anna, node, node)
	if sid == "" || items != nil {
		t.Errorf("Kennung %q, Zeilen %v – erwartet Kennung ohne Zeilen", sid, items)
	}
	a.want("danach öffnen", anna, "GET", "/"+sid, nil, http.StatusInternalServerError, "nicht erreichbar")
	a.ih.StocktakeItems = a.h.InventoryStocktakeItems
	a.want("wieder lesbar", anna, "GET", "/"+sid, nil, 200, "SU-P")
}

// Ein gesperrtes Teil, das die Person nur neutral sieht, steht auch im Sperrtext der Datenbank nicht
// beim Namen. Buchen darf sie es: Ort ohne Abteilung, Teil ohne Anlage, aber mit Bestand in B.
func TestStocktakeRefusalNeutral(t *testing.T) {
	a := newSTAPI(t)
	x := &stWeb{srEnv: a.srEnv, rt: chi.NewRouter()}
	x.rt.Post("/inventory/stocktake/{id}/book", a.h.StocktakeBookWeb)
	free, atB := a.node("RN-Frei ", "fach", "", ""), a.node("RN-B ", "fach", "", a.dB)
	part := a.part("RNFREMD ", "")
	a.stock(part, free, 5)
	a.stock(part, atB, 1)
	anna, chef := a.person("rnan", "inventory.book@"+a.dA, "inventory.correct@"+a.dA), a.person("rnch", "inventory.book", "inventory.correct", "inventory.view")
	a.warm()
	sid, items := a.start(anna, free, free)
	a.want("zählen", anna, "POST", "/"+sid+"/count", counts(stCount{ItemID: items[0].ID, Qty: 4}), 200, "gespeichert")
	a.exec(`UPDATE spare_parts SET locked_at = NOW() WHERE id = $1::uuid`, part)
	if b := a.want("Schnittstelle", anna, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, http.StatusConflict, "gesperrt"); strings.Contains(b, "RNFREMD") {
		t.Errorf("Schnittstelle nennt das Teil: %s", b)
	}
	if r := x.json("Seite", anna, "/inventory/stocktake/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, http.StatusConflict); strings.Contains(r.Error, "RNFREMD") || !strings.Contains(r.Error, "gesperrt") {
		t.Errorf("Seite: %s", r.Error)
	}
	a.want("mit Recht überall", chef, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, http.StatusConflict, "RNFREMD")
	if r := x.json("Seite, Recht überall", chef, "/inventory/stocktake/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, http.StatusConflict); !strings.Contains(r.Error, "RNFREMD") {
		t.Errorf("Seite, Recht überall: %s", r.Error)
	}
}

// Übersicht und CSV rechnen Teile, die die Person nicht sehen darf, nicht in den Wert ein.
func TestStocktakeListValueWithoutForeignParts(t *testing.T) {
	a := newSTAPI(t)
	free := a.node("FW-Frei ", "fach", "", "")
	plantB := a.plant("FW-Anlage ", a.dB)
	foreign, mine := a.part("FWFREMD ", plantB), a.part("FWMEINS ", "")
	a.exec(`UPDATE spare_parts SET price = CASE WHEN id = $1::uuid THEN 1000 ELSE 2 END WHERE id = ANY($2::uuid[])`, foreign, []string{foreign, mine})
	a.stock(foreign, free, 3)
	a.stock(mine, free, 1)
	anna := a.person("fwan", "inventory.book@"+a.dA, "inventory.view@"+a.dA)
	chef := a.person("fwch", "inventory.book", "inventory.view")
	a.warm()
	sid, items := a.start(anna, free, free)
	var cs []stCount
	for _, it := range items { // jedes Teil eins mehr als erwartet
		cs = append(cs, stCount{ItemID: it.ID, Qty: it.ExpectedQty + 1})
	}
	a.want("zählen", anna, "POST", "/"+sid+"/count", counts(cs...), 200, "gespeichert")
	value := func(uid string) string {
		t.Helper()
		r := withUser(httptest.NewRequest("GET", "/inventory/stocktake?status=offen", nil), &users.User{ID: uid, Role: users.Role(a.role)})
		list, _, err := a.h.stocktakeListFor(r)
		a.must(err)
		for _, x := range list {
			if x.ID == sid {
				return x.Value
			}
		}
		t.Fatalf("Inventur nicht in der Übersicht von %s", uid)
		return ""
	}
	if got := value(anna); got != formatEuro(2) {
		t.Errorf("Wert mit verborgenem Teil: %q, erwartet %q", got, formatEuro(2))
	}
	if got := value(chef); got != formatEuro(1002) {
		t.Errorf("Wert mit Recht überall: %q, erwartet %q", got, formatEuro(1002))
	}
}
