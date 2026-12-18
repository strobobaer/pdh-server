//go:build integration

// Lesewege der Lager-Schnittstelle (0.82.106): /api/v1/inventory und /api/v1/storage nur mit
// Lager-Recht und in der eigenen Abteilung, wie auf den Seiten – über die echte Kette (Rechte-Sperre,
// Anmeldung, Handler). Dazu die Anlage eines Teils beim Anlegen und Ändern über die Schnittstelle.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run StockAPI ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/stockscope"
	"pdh/pkg/middleware"
)

const unknownUUID = "00000000-0000-7000-8000-000000000001"

// apiDo: Anfrage unter /api/v1 mit dem Token der Person. body: nil, url.Values (Formular) oder JSON-Text.
func (a *stAPI) apiDo(uid, method, path string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	a.must(err)
	txt, ct := "", "application/json"
	switch b := body.(type) {
	case url.Values:
		txt, ct = b.Encode(), "application/x-www-form-urlencoded"
	case string:
		txt = b
	}
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(txt))
	r.Header.Set("Content-Type", ct)
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	w := httptest.NewRecorder()
	a.chain.ServeHTTP(w, r)
	return w
}

// apiGet: Lesen mit erwartetem Code; liefert Antworttext und „data“.
func (a *stAPI) apiGet(uid, path string, code int) (string, any) {
	a.t.Helper()
	w := a.apiDo(uid, "GET", path, nil)
	if w.Code != code {
		a.t.Errorf("GET %s: HTTP %d %.300s, erwartet %d", path, w.Code, w.Body.String(), code)
	}
	var res struct {
		Data any `json:"data"`
	}
	a.must(json.Unmarshal(w.Body.Bytes(), &res))
	return w.Body.String(), res.Data
}

// readRoutes: alle GET-Wege eines Moduls aus seinem Router, ohne Inventur (eigene Prüfungen, 0.82.103).
func readRoutes(t *testing.T, prefix string, rt chi.Router) []string {
	t.Helper()
	var out []string
	if err := chi.Walk(rt, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && !strings.HasPrefix(route, "/stocktake") {
			out = append(out, prefix+route)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (a *stAPI) stockReadRoutes() (inv, sto, all []string) {
	a.t.Helper()
	inv, sto = readRoutes(a.t, "/inventory", a.ih.Routes("test-secret")), readRoutes(a.t, "/storage", a.sh.Routes("test-secret"))
	if len(inv) < 15 || len(sto) < 3 {
		a.t.Fatalf("Routen fehlen: %v %v", inv, sto)
	}
	return inv, sto, append(append([]string{}, inv...), sto...)
}

// reserveTmp: wie reserve, am Ende ohne Rückbuchung gelöst, bevor die Anlage verschwindet (sonst bucht
// deren Löschen zurück, und Teil und Ort bleiben liegen).
func (a *stAPI) reserveTmp(infra, part, node string) {
	a.t.Helper()
	a.reserve(infra, part, node)
	a.t.Cleanup(func() {
		_, _ = a.pool.Exec(context.Background(), `UPDATE infrastructure_pending_parts SET reserved = false WHERE infrastructure_id = $1::uuid`, infra)
	})
}

// objects: alle JSON-Objekte der Antwort, auch verschachtelte, nach „id“.
func objects(v any, out map[string]map[string]any) map[string]map[string]any {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			objects(e, out)
		}
	case map[string]any:
		if id, _ := x["id"].(string); id != "" {
			out[id] = x
		}
		for _, e := range x {
			objects(e, out)
		}
	}
	return out
}

// Jeder Leseweg: ohne Lager-Recht 403, nicht verdrahtet 503; fremdes Teil, fremder Ort, unbekannte und
// ungültige Kennung 404 mit demselben Text. Die Wege kommen aus den Routern selbst – ein neuer Weg ohne
// Prüfung macht diesen Test rot.
func TestStockAPIReadRoutes(t *testing.T) {
	a := newSTAPI(t)
	nA, nB := a.node("AR-A ", "lagerort", "", a.dA), a.node("AR-B ", "lagerort", "", a.dB)
	pA, pB := a.part("AR-PA ", ""), a.part("AR-PB ", "")
	a.stock(pA, nA, 2)
	a.stock(pB, nB, 2)
	viewer, tech := a.user("arvw", "viewer", false), a.user("artc", "technician", false)
	near := a.person("arnn", "tickets.edit", "infrastructure.edit", "procurement.view")
	gone := a.person("argo", "inventory.view")
	a.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, gone)
	onlyA, all := a.person("arva", "inventory.view@"+a.dA), a.person("aral", "inventory.view")
	a.warm()
	_, _, routes := a.stockReadRoutes()

	fill := func(route, id, node string) string {
		return strings.NewReplacer("{id}", id, "{nodeID}", node, "{fieldID}", unknownUUID, "{setID}", unknownUUID).Replace(route)
	}
	const notFound = `{"success":false,"error":"nicht gefunden"}`
	for _, route := range routes {
		own, foreign := pA, pB
		if strings.HasPrefix(route, "/storage") {
			own, foreign = nA, nB
		}
		for name, uid := range map[string]string{"Betrachter": viewer, "Techniker": tech, "ohne Lager-Recht": near, "gesperrte Person": gone} {
			if w := a.apiDo(uid, "GET", fill(route, own, nA), nil); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "AR-") {
				t.Errorf("%s, %s: HTTP %d %.200s, erwartet 403", route, name, w.Code, w.Body.String())
			}
		}
		a.apiGet(onlyA, fill(route, own, nA), http.StatusOK)
		if !strings.Contains(route, "{id}") {
			continue
		}
		for _, c := range []struct{ name, uid, id string }{{"fremd", onlyA, foreign}, {"unbekannt", onlyA, unknownUUID}, {"ungültig", onlyA, "xyz"},
			{"unbekannt, Recht überall", all, unknownUUID}, {"ungültig, Recht überall", all, "xyz"}} {
			if body, _ := a.apiGet(c.uid, fill(route, c.id, nA), http.StatusNotFound); strings.TrimSpace(body) != notFound {
				t.Errorf("%s, %s: %s", route, c.name, body)
			}
		}
		a.apiGet(all, fill(route, foreign, nB), http.StatusOK)
		if strings.Contains(route, "{nodeID}") { // sichtbares Teil, Ort fremd, unbekannt oder ungültig
			for _, node := range []string{nB, unknownUUID, "xyz"} {
				if body, _ := a.apiGet(onlyA, fill(route, pA, node), http.StatusNotFound); strings.TrimSpace(body) != notFound {
					t.Errorf("%s, Ort %s: %s", route, node, body)
				}
			}
		}
	}

	// nicht verdrahtet oder ohne Sicht: nichts; Rechte nicht lesbar: 500
	for name, c := range map[string]struct {
		sight stockscope.Func
		code  int
	}{"nicht verdrahtet": {nil, 503}, "leere Sicht": {func(*http.Request) (stockscope.Sight, int, string) { return stockscope.Sight{}, 0, "" }, 403}} {
		a.ih.Sight, a.sh.Sight = c.sight, c.sight
		for _, route := range routes {
			if w := a.apiDo(all, "GET", fill(route, pA, nA), nil); w.Code != c.code {
				t.Errorf("%s, %s: HTTP %d, erwartet %d", route, name, w.Code, c.code)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, uid := range []string{onlyA, all} {
		r := httptest.NewRequest("GET", "/", nil)
		if s, code, _ := a.h.StockSight(r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))); code != http.StatusInternalServerError || !s.None() {
			t.Errorf("Person nicht ladbar: %d %+v, erwartet 500 ohne Sicht", code, s)
		}
	}
	r := a.req("GET", "/", onlyA, nil)
	if s, code, _ := a.h.StockSight(r.WithContext(context.WithValue(ctx, "user", getUser(r)))); code != http.StatusInternalServerError || !s.None() {
		t.Errorf("Abteilungen nicht ladbar: %d %+v, erwartet 500 ohne Sicht", code, s)
	}
}

// Listen, Baum und Kennzahlen: nur Sichtbares.
func TestStockAPILists(t *testing.T) {
	a := newSTAPI(t)
	onlyA, bookA := a.person("alva", "inventory.view@"+a.dA), a.person("alba", "inventory.book@"+a.dA)
	all := a.person("alal", "inventory.view")
	term := a.terminal("alte") // Terminal mit inventory.book überall: wie auf der Seite Ersatzteile
	a.warm()
	rootB := a.node("AL-B ", "lagerort", "", a.dB)
	shelfA := a.node("AL-A ", "regal", rootB, a.dA)
	free := a.node("AL-F ", "lagerort", "", "")
	gone := a.node("AL-G ", "lagerort", "", "")
	a.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, gone)
	pA, pB, pFree, pPlantB := a.part("AL-PA ", ""), a.part("AL-PB ", ""), a.part("AL-PF ", ""), a.part("AL-PP ", a.plant("AL-Anl ", a.dB))
	a.stock(pA, shelfA, 2)
	a.stock(pB, rootB, 3)
	a.exec(`UPDATE spare_parts SET min_qty = 5, critical_qty = 1, price = 10, stock_qty = CASE WHEN id = $1::uuid THEN 2 WHEN id = $2::uuid THEN 3 ELSE 0 END
		WHERE id = ANY($3::uuid[])`, pA, pB, []string{pA, pB, pFree, pPlantB})
	// Kennzahlen = Summe über die Liste derselben Person. Andere Pakete legen gleichzeitig Teile und Orte an:
	// Es zählt ein Durchgang, in dem die Liste vorher und nachher gleich ist.
	figures := func(t *testing.T, uid string, storage bool) (got, want map[string]float64) {
		t.Helper()
		list, stats := "/inventory/", "/inventory/stats"
		if storage {
			list, stats = "/storage/", "/storage/stats"
		}
		sum := func(data any) map[string]float64 {
			f := map[string]float64{}
			for _, o := range objects(data, map[string]map[string]any{}) {
				if storage {
					f[o["type"].(string)]++
					continue
				}
				n := func(k string) float64 { v, _ := o[k].(float64); return v }
				f["total"]++
				for k, limit := range map[string]float64{"low_stock": n("min_qty"), "critical": n("critical_qty"), "empty": 0} {
					if n("stock_qty") <= limit {
						f[k]++
					}
				}
				f["total_value"] += n("stock_qty") * n("price")
			}
			return f
		}
		for try := 0; try < 40; try++ {
			before, data := a.apiGet(uid, list, 200)
			_, st := a.apiGet(uid, stats, 200)
			if after, _ := a.apiGet(uid, list, 200); after != before {
				continue
			}
			got = map[string]float64{}
			for k, v := range st.(map[string]any) {
				got[k], _ = v.(float64)
			}
			return got, sum(data)
		}
		t.Skip("die Labor-Datenbank ändert sich ständig – Kennzahlen nicht vergleichbar")
		return nil, nil
	}
	t.Run("Kennzahlen", func(t *testing.T) {
		for _, uid := range []string{onlyA, all} {
			for _, storage := range []bool{false, true} {
				got, want := figures(t, uid, storage)
				if len(got) < 4 || len(want) == 0 {
					t.Errorf("Kennzahlen fehlen: %v %v", got, want)
				}
				for k, v := range got {
					if math.Abs(v-want[k]) > 0.005 {
						t.Errorf("Kennzahl %s (überall %v): %v, die Liste ergibt %v", k, uid == all, v, want[k])
					}
				}
			}
		}
	})
	for _, path := range []string{"/inventory/", "/inventory/?q=" + url.QueryEscape("AL-P"), "/inventory/?status=low", "/inventory/low", "/storage/"} {
		for _, p := range []struct {
			uid     string
			foreign bool
		}{{onlyA, false}, {bookA, false}, {all, true}, {term, true}} {
			body, data := a.apiGet(p.uid, path, 200)
			got := objects(data, map[string]map[string]any{})
			low := path == "/inventory/?status=low" // „leer“ ist dort ein eigener Status
			want := map[string]bool{pA: true, pFree: !low, pB: p.foreign, pPlantB: p.foreign && !low}
			if path == "/storage/" {
				want = map[string]bool{shelfA: true, free: true, rootB: p.foreign, gone: false}
			}
			for id, ok := range want {
				if (got[id] != nil) != ok {
					t.Errorf("%s: %s da = %v, erwartet %v", path, id, got[id] != nil, ok)
				}
			}
			if !p.foreign {
				for _, hidden := range []string{pB, pPlantB, rootB, "AL-PB " + a.sfx, "AL-PP " + a.sfx, "AL-B " + a.sfx} {
					if strings.Contains(body, hidden) {
						t.Errorf("%s: Fremdes %q in der Antwort", path, hidden)
					}
				}
			}
		}
	}
	// leere Auswahl ist eine leere Liste (das klassische Inventur-Fenster läuft darüber)
	for _, path := range []string{"/inventory/?q=" + a.sfx + "-gibt-es-nicht", "/inventory/?category=" + a.sfx} {
		if _, data := a.apiGet(onlyA, path, 200); data == nil {
			t.Errorf("%s: keine Liste", path)
		}
	}
}

// Baum: ein sichtbarer Ort unter einem fremden oder nicht mehr aktiven hängt am nächsten sichtbaren
// darüber, sonst ganz oben; die Kennung des fremden erscheint nicht.
func TestStockAPITree(t *testing.T) {
	a := newSTAPI(t)
	top := a.node("AT-A ", "lagerort", "", a.dA)
	midB := a.node("AT-B ", "regal", top, a.dB)
	offB := a.node("AT-O ", "fach", midB, a.dB)
	leaf := a.node("AT-P ", "platz", offB, a.dA)
	rootB := a.node("AT-R ", "lagerort", "", a.dB)
	lone := a.node("AT-L ", "regal", rootB, a.dA)
	loneKid := a.node("AT-K ", "fach", lone, "") // erbt A
	a.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, offB)
	onlyA, all := a.person("atva", "inventory.view@"+a.dA), a.person("atal", "inventory.view")
	a.warm()
	body, data := a.apiGet(onlyA, "/storage/", 200)
	parents := func(got map[string]map[string]any, want map[string]any) {
		t.Helper()
		for id, p := range want {
			if got[id] == nil || got[id]["parent_id"] != p {
				t.Errorf("Ort %s: %v, erwartet parent_id %v", id, got[id], p)
			}
		}
	}
	parents(objects(data, map[string]map[string]any{}), map[string]any{top: nil, leaf: top, lone: nil, loneKid: lone})
	roots := map[string]bool{}
	for _, n := range data.([]any) {
		roots[n.(map[string]any)["id"].(string)] = true
	}
	if !roots[top] || !roots[lone] || roots[leaf] || roots[loneKid] {
		t.Errorf("oberste Orte: %v", roots)
	}
	sub, one := a.apiGet(onlyA, "/storage/"+top, 200)
	if kids, _ := one.(map[string]any)["children"].([]any); len(kids) != 1 || kids[0].(map[string]any)["id"] != leaf {
		t.Errorf("Unterbaum: %s", sub)
	}
	single, _ := a.apiGet(onlyA, "/storage/"+leaf, 200)
	single2, _ := a.apiGet(onlyA, "/storage/"+lone, 200)
	for _, hidden := range []string{midB, offB, rootB, "AT-B " + a.sfx, "AT-O " + a.sfx, "AT-R " + a.sfx} {
		if strings.Contains(body+sub+single+single2, hidden) {
			t.Errorf("fremder Ort %q in der Antwort", hidden)
		}
	}
	// Recht überall: wie bisher (Elternknoten wie gespeichert)
	_, data = a.apiGet(all, "/storage/", 200)
	parents(objects(data, map[string]map[string]any{}), map[string]any{top: nil, midB: top, leaf: offB, lone: rootB, loneKid: lone})
}

// Bestände und Bewegungen eines sichtbaren Teils: alle Zeilen, fremde Orte ohne Namen und Kennung.
func TestStockAPIForeignPlace(t *testing.T) {
	a := newSTAPI(t)
	plant := a.plant("AF-Anl ", a.dA)
	nA, nB, nR := a.node("AF-A ", "lagerort", "", a.dA), a.node("AF-B ", "lagerort", "", a.dB), a.node("AF-R ", "lagerort", "", a.dB)
	p := a.part("AF-P ", "")
	a.stock(p, nA, 2)
	a.stock(p, nB, 7)
	a.stock(p, nR, 0)
	a.reserveTmp(plant, p, nR) // nur reserviert
	onlyA, all := a.person("afva", "inventory.view@"+a.dA), a.person("afal", "inventory.view")
	a.warm()
	for i, node := range []string{nA, nB, ""} {
		a.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, reference, created_by)
			VALUES ($1::uuid, 'in', $2::int, 0, $2::int, NULLIF($3,'')::uuid, 'AF', $4::uuid)`, p, 11+i, node, a.by)
	}
	rows := func(uid, what string) (string, map[float64]map[string]any) {
		t.Helper()
		body, data := a.apiGet(uid, "/inventory/"+p+"/"+what, 200)
		out := map[float64]map[string]any{}
		for _, x := range data.([]any) {
			m := x.(map[string]any)
			out[m["qty"].(float64)] = m
		}
		return body, out
	}
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	check := func(name string, m map[string]any, node, place string) {
		t.Helper()
		if m == nil || str(m, "storage_node_id") != node || str(m, "storage_name") != place {
			t.Errorf("%s: %v, erwartet Ort %q %q", name, m, node, place)
		}
	}
	body, st := rows(onlyA, "stock")
	body2, mv := rows(onlyA, "movements")
	check("Bestand eigen", st[2], nA, "AF-A "+a.sfx)
	check("Bestand fremd", st[7], "", "Lagerort einer anderen Abteilung")
	check("Reservierung fremd", st[0], "", "Lagerort einer anderen Abteilung")
	if len(st) != 3 || str(st[7], "storage_type") != "" || st[0]["reserved_qty"] != 1.0 {
		t.Errorf("fremde Orte: %v", st)
	}
	check("Bewegung eigen", mv[11], nA, "AF-A "+a.sfx)
	check("Bewegung fremd", mv[12], "", "Lagerort einer anderen Abteilung")
	check("Bewegung ohne Ort", mv[13], "", "")
	for _, hidden := range []string{nB, nR, "AF-B", "AF-R"} {
		if strings.Contains(body+body2, hidden) {
			t.Errorf("fremder Ort %q: %s %s", hidden, body, body2)
		}
	}
	_, st = rows(all, "stock")
	_, mv = rows(all, "movements")
	check("Recht überall, Bestand", st[7], nB, "AF-B "+a.sfx)
	check("Recht überall, Bewegung", mv[12], nB, "AF-B "+a.sfx)
	if _, d := a.apiGet(onlyA, "/inventory/"+p+"/stock/"+nA, 200); d.(map[string]any)["qty"] != 2.0 {
		t.Errorf("Menge am Ort: %v", d)
	}
	// nicht mehr aktives Teil: die Unterwege lesen wie bisher, das Teil selbst gibt es nicht mehr
	a.exec(`UPDATE spare_parts SET active = false WHERE id = $1::uuid`, p)
	a.apiGet(onlyA, "/inventory/"+p, 404)
	a.apiGet(onlyA, "/inventory/"+p+"/movements", 200)
}

// Feldnamen der Antworten für eine Person mit Recht überall wie vor 0.82.106
// (PDH_GOLDEN_UPDATE=1 schreibt testdata/stock_api_keys.golden neu).
func TestStockAPIKeysUnchanged(t *testing.T) {
	a := newSTAPI(t)
	all := a.person("akal", "inventory.view")
	a.warm()
	plant := a.plant("AK-Anl ", a.dA)
	top := a.node("AK-L ", "lagerort", "", a.dA)
	bin := a.node("AK-F ", "fach", top, "")
	a.exec(`UPDATE storage_nodes SET description = 'd', location = 'l', capacity = 'c' WHERE id = ANY($1::uuid[])`, []string{top, bin})
	p := a.part("AK-P ", plant)
	a.stock(p, bin, 2)
	a.reserveTmp(plant, p, bin)
	maker := a.id(`INSERT INTO business_partners (name) VALUES ($1) RETURNING id::text`, "AK-H "+a.sfx)
	set := a.id(`INSERT INTO spare_part_field_sets (name, description) VALUES ($1, 'd') RETURNING id::text`, "AK-S "+a.sfx)
	field := a.id(`INSERT INTO spare_part_field_defs (name, field_type, field_set_id) VALUES ($1, 'select', $2::uuid) RETURNING id::text`, "AK-D "+a.sfx, set)
	opt := a.id(`INSERT INTO spare_part_field_options (field_id, value) VALUES ($1::uuid, 'x') RETURNING id::text`, field)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = a.pool.Exec(bg, `UPDATE spare_parts SET manufacturer_id = NULL, custom_field_set_id = NULL WHERE id = $1::uuid`, p)
		_, _ = a.pool.Exec(bg, `DELETE FROM spare_part_field_defs WHERE id = $1::uuid`, field)
		_, _ = a.pool.Exec(bg, `DELETE FROM spare_part_field_sets WHERE id = $1::uuid`, set)
		_, _ = a.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, maker)
	})
	a.exec(`UPDATE spare_parts SET description = 'd', category = 'k', manufacturer = 'm', manufacturer_part = 'mp', manufacturer_id = $2::uuid,
		custom_field_set_id = $3::uuid, min_qty = 9 WHERE id = $1::uuid`, p, maker, set)
	a.exec(`INSERT INTO spare_part_field_values (part_id, field_id, value) VALUES ($1::uuid, $2::uuid, 'x')`, p, field)
	a.exec(`INSERT INTO spare_part_field_set_assignments (part_id, field_set_id) VALUES ($1::uuid, $2::uuid)`, p, set)
	a.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes, transfer_id, created_by)
		VALUES ($1::uuid, 'in', 1, 0, 1, $2::uuid, 'r', 'n', pdh_uuid_v7(), $3::uuid)`, p, bin, a.by)

	mine := map[string]bool{p: true, bin: true, top: true, set: true, field: true, opt: true}
	var keys func(v any, path string, out map[string]bool)
	keys = func(v any, path string, out map[string]bool) {
		switch x := v.(type) {
		case []any:
			out[path+"[]"] = true
			for _, e := range x {
				m, _ := e.(map[string]any) // aus Listen nur die eigenen Testdaten
				id, _ := m["id"].(string)
				fid, _ := m["field_id"].(string)
				if m == nil || mine[id] || mine[fid] || m["part_id"] == p {
					keys(e, path+"[]", out)
				}
			}
		case map[string]any:
			for k, e := range x {
				out[path+"."+k] = true
				keys(e, path+"."+k, out)
			}
		}
	}
	repl := strings.NewReplacer("/storage/{id}", "/storage/"+top, "{id}", p, "{nodeID}", bin, "{fieldID}", field, "{setID}", set)
	_, _, routes := a.stockReadRoutes()
	var lines []string
	for _, route := range routes {
		body, _ := a.apiGet(all, repl.Replace(route), 200)
		var v any
		a.must(json.Unmarshal([]byte(body), &v))
		out := map[string]bool{}
		keys(v, "", out)
		ks := make([]string, 0, len(out))
		for k := range out {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		lines = append(lines, "GET "+route+"\n  "+strings.Join(ks, "\n  "))
	}
	sort.Strings(lines)
	got := strings.Join(lines, "\n") + "\n"
	file := filepath.Join("testdata", "stock_api_keys.golden")
	if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
		a.must(os.WriteFile(file, []byte(got), 0o644))
	}
	want, err := os.ReadFile(file)
	a.must(err)
	if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
		t.Errorf("Feldnamen der Schnittstelle geändert.\nvorher:\n%s\njetzt:\n%s", w, got)
	}
}

// Anlage eines Teils über die Schnittstelle: dieselben Prüfungen wie in den Stammdaten.
func TestStockAPIPartAsset(t *testing.T) {
	a := newSTAPI(t)
	plA, plB, plFree := a.plant("AP-A ", a.dA), a.plant("AP-B ", a.dB), a.plant("AP-F ", "")
	nA := a.node("AP-L ", "lagerort", "", a.dA)
	inA := a.person("apea", "inventory.edit@"+a.dA, "inventory.create@"+a.dA)
	all := a.person("apal", "inventory.edit", "inventory.create")
	a.warm()
	field := func(id, col string) string {
		return a.id(`SELECT COALESCE(`+col+`::text, '') FROM spare_parts WHERE id = $1::uuid`, id)
	}
	const noAsset = "Für die Abteilung dieser Anlage fehlt das Recht"
	// anlegen
	n := 0
	create := func(name, uid string, body func(number string) any, code int, text, want string) {
		t.Helper()
		n++
		number := "APN" + string(rune('a'+n)) + a.sfx
		w := a.apiDo(uid, "POST", "/inventory", body(number))
		if w.Code != code || !strings.Contains(w.Body.String(), text) {
			t.Errorf("anlegen, %s: HTTP %d %s, erwartet %d %q", name, w.Code, w.Body.String(), code, text)
		}
		id := a.id(`SELECT COALESCE((SELECT id::text FROM spare_parts WHERE part_number = $1), '')`, number)
		if id != "" {
			a.parts = append(a.parts, id)
		}
		if (id != "") != (code == http.StatusCreated) || (id != "" && field(id, "infrastructure_id") != want) {
			t.Errorf("anlegen, %s: Teil %q, erwartet Anlage %q", name, id, want)
		}
	}
	js := func(extra string) func(string) any {
		return func(number string) any { return `{"part_number":"` + number + `","name":"N"` + extra + `}` }
	}
	form := func(kv ...string) func(string) any {
		return func(number string) any {
			v := url.Values{"part_number": {number}, "name": {"N"}}
			for i := 0; i < len(kv); i += 2 {
				v.Set(kv[i], kv[i+1])
			}
			return v
		}
	}
	create("fremde Anlage", inA, js(`,"infrastructure_id":"`+plB+`"`), 403, noAsset, "")
	create("fremde Anlage, Formular", inA, form("infrastructure_id", plB), 403, noAsset, "")
	create("ungültige Anlage", inA, js(`,"infrastructure_id":"xyz"`), 400, "", "")
	create("eigene Anlage", inA, js(`,"infrastructure_id":"`+plA+`"`), 201, "", plA)
	create("eigene Anlage, Formular", inA, form("infrastructure_id", plA), 201, "", plA)
	create("ohne Anlage", inA, js(""), 201, "", "")
	create("null", inA, js(`,"infrastructure_id":null`), 201, "", "")
	create("leer", inA, js(`,"infrastructure_id":""`), 201, "", "")
	create("Formular wie in der klassischen Liste", inA, form("min_qty", "1", "unit", "Stück"), 201, "", "")
	create("Recht überall", all, js(`,"infrastructure_id":"`+plB+`"`), 201, "", plB)

	// ändern
	p := a.part("AP-P ", plA)
	change := func(name, uid string, body any, code int, text, want string) {
		t.Helper()
		w := a.apiDo(uid, "POST", "/inventory/"+p, body)
		if got := field(p, "infrastructure_id"); w.Code != code || !strings.Contains(w.Body.String(), text) || got != want {
			t.Errorf("ändern, %s: HTTP %d %s, Anlage %q – erwartet %d %q, Anlage %q", name, w.Code, w.Body.String(), got, code, text, want)
		}
	}
	num := "AP-P " + a.sfx
	upd := func(extra string) any { return `{"part_number":"` + num + `","name":"Neu"` + extra + `}` }
	change("fremde Anlage", inA, upd(`,"infrastructure_id":"`+plB+`"`), 403, noAsset, plA)
	if field(p, "name") == "Neu" {
		t.Error("abgelehnt, aber die übrigen Felder sind geändert")
	}
	change("Feld fehlt", inA, upd(""), 200, "gespeichert", plA)
	if got := field(p, "name"); got != "Neu" {
		t.Errorf("Name %q, erwartet Neu", got)
	}
	change("Feld fehlt, Formular", inA, form()(num), 200, "gespeichert", plA)
	const noClear = "Die Anlage entfernen darf nur, wer das Lager überall bearbeiten darf"
	change("null", inA, upd(`,"infrastructure_id":null`), 403, noClear, plA)
	change("leer", inA, upd(`,"infrastructure_id":" "`), 403, noClear, plA)
	change("leer, Formular", inA, form("infrastructure_id", "")(num), 403, noClear, plA)
	change("gleiche Anlage", inA, upd(`,"infrastructure_id":"`+strings.ToUpper(plA)+`"`), 200, "gespeichert", plA)
	change("ungültig", inA, upd(`,"infrastructure_id":"xyz"`), 400, "", plA)
	change("Anlage ohne Abteilung", inA, upd(`,"infrastructure_id":"`+plFree+`"`), 200, "", plFree)
	change("entfernen, Anlage hatte keine Abteilung", inA, upd(`,"infrastructure_id":null`), 200, "", "")
	change("setzen", inA, upd(`,"infrastructure_id":"`+plA+`"`), 200, "", plA)
	a.stock(p, nA, 1) // Bestand in A: die Abteilung bleibt auch ohne Anlage
	change("entfernen, Lagerort hält die Abteilung", inA, upd(`,"infrastructure_id":null`), 200, "", "")
	change("setzen, Formular", inA, form("infrastructure_id", plA)(num), 200, "", plA)
	a.exec(`UPDATE spare_part_stock SET qty = 0 WHERE part_id = $1::uuid`, p)
	change("entfernen mit Recht überall", all, upd(`,"infrastructure_id":null`), 200, "", "")
	change("setzen mit Recht überall", all, upd(`,"infrastructure_id":"`+plB+`"`), 200, "", plB)
	change("fremdes Teil", inA, upd(""), 403, "", plB)
	if w := a.apiDo(all, "POST", "/inventory/"+unknownUUID, upd(`,"infrastructure_id":"`+plB+`"`)); w.Code != http.StatusNotFound {
		t.Errorf("unbekanntes Teil: HTTP %d %s", w.Code, w.Body.String())
	}
	a.ih.AssetAllowed = nil // nicht verdrahtet: Anlage nicht änderbar, der Rest schon
	change("nicht verdrahtet", all, upd(`,"infrastructure_id":null`), 503, "", plB)
	change("nicht verdrahtet, ohne Feld", all, upd(""), 200, "", plB)
	create("nicht verdrahtet", all, js(`,"infrastructure_id":"`+plB+`"`), 503, "", "")

	// Abteilungen nicht lesbar: nie erlaubt
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := a.req("POST", "/", inA, nil)
	r = r.WithContext(context.WithValue(ctx, "user", getUser(r)))
	if code, _ := a.h.PartAssetAllowed(r, p, plA, plFree); code != http.StatusInternalServerError {
		t.Errorf("Ladefehler: %d, erwartet 500", code)
	}
}

// Antworten der Schreibwege und Löschen eines Orts nennen nichts Fremdes.
func TestStockAPIWriteAnswers(t *testing.T) {
	a := newSTAPI(t)
	rootB := a.node("AW-B ", "lagerort", "", a.dB)
	shelf := a.node("AW-A ", "regal", rootB, a.dA)
	hidden := a.node("AW-Geheim ", "fach", shelf, a.dB)
	inA := a.person("awea", "inventory.edit@"+a.dA, "inventory.create@"+a.dA)
	all := a.person("awal", "inventory.edit", "inventory.book")
	a.warm()
	w := a.apiDo(inA, "POST", "/storage/"+shelf+"/children", `{"name":"AW-Neu","type":"fach"}`)
	var res struct {
		Data map[string]any `json:"data"`
	}
	a.must(json.Unmarshal(w.Body.Bytes(), &res))
	id, _ := res.Data["id"].(string)
	if w.Code != http.StatusCreated || id == "" || res.Data["parent_id"] != shelf || strings.Contains(w.Body.String(), rootB) {
		t.Fatalf("Unterort anlegen: HTTP %d %s", w.Code, w.Body.String())
	}
	a.nodes = append(a.nodes, id)
	a.start(all, hidden, hidden)
	chain := a.chain
	// wie in main.go: Rechte-Sperre außen, dann die Löschvormerkung
	for name, ch := range map[string]http.Handler{"wie im Programm": a.h.PermissionGateMiddleware(a.h.ChangeTrackingMiddleware(a.routes)), "Handler": chain} {
		a.chain = ch
		for uid, named := range map[string]bool{inA: false, all: true} {
			w := a.apiDo(uid, "DELETE", "/storage/"+shelf, nil)
			body := w.Body.String()
			if w.Code != http.StatusConflict || !strings.Contains(body, "läuft die Inventur") ||
				strings.Contains(body, "Geheim") != named || strings.Contains(body, "Lagerort einer anderen Abteilung") == named {
				t.Errorf("%s: Ort mit Inventur darunter löschen (Name erwartet: %v): HTTP %d %s", name, named, w.Code, body)
			}
		}
	}
}

// Klassisches Inventur-Fenster mit inventory.book nur in einer Abteilung: dieselben Aufrufe wie
// inventory.gohtml – Baum, offene Inventuren, anlegen, Teileliste, Teil zuordnen, zählen, buchen, abbrechen.
func TestStockAPIClassicStocktakeWindow(t *testing.T) {
	a := newSTAPI(t)
	rootB := a.node("AC-B ", "lagerort", "", a.dB)
	shelf := a.node("AC-A ", "regal", rootB, a.dA)
	bin := a.node("AC-F ", "fach", shelf, "")
	p, found, foreign := a.part("AC-P ", ""), a.part("AC-Fund ", ""), a.part("AC-X ", "")
	a.stock(p, shelf, 5)
	a.stock(foreign, rootB, 1)
	uid := a.person("acba", "inventory.book@"+a.dA, "inventory.correct@"+a.dA)
	a.warm()
	a.want("offene Inventuren", uid, "GET", "/open", nil, 200, `"success":true`)
	_, tree := a.apiGet(uid, "/storage/", 200)
	nodes := objects(tree, map[string]map[string]any{})
	if nodes[shelf]["name"] != "AC-A "+a.sfx || nodes[shelf]["type"] != "regal" || nodes[bin] == nil || nodes[rootB] != nil {
		t.Fatalf("Baum: %v, fremder Ort: %v", nodes[shelf], nodes[rootB])
	}
	sid, items := a.start(uid, shelf, shelf)
	_, list := a.apiGet(uid, "/inventory/", 200)
	parts := objects(list, map[string]map[string]any{})
	if parts[found]["part_number"] == nil || parts[found]["name"] == nil || parts[foreign] != nil {
		t.Fatalf("Teileliste: %v, fremdes Teil: %v", parts[found], parts[foreign])
	}
	var c []stCount
	for _, it := range items {
		if it.PartID == nil {
			c = append(c, stCount{ItemID: it.ID, PartID: found, Qty: 4})
		} else {
			c = append(c, stCount{ItemID: it.ID, Qty: 3})
		}
	}
	if len(c) != 2 {
		t.Fatalf("Zeilen: %+v", items)
	}
	a.want("zählen und zuordnen", uid, "POST", "/"+sid+"/count", counts(c...), 200, "gespeichert")
	a.want("öffnen", uid, "GET", "/"+sid, nil, 200, "AC-Fund ")
	a.want("buchen", uid, "POST", "/"+sid+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 200, "gebucht")
	if a.stockAt(p, shelf) != 3 || a.stockAt(found, bin) != 4 {
		t.Errorf("Bestände: %v %v", a.stockAt(p, shelf), a.stockAt(found, bin))
	}
	sid, _ = a.start(uid, bin, bin)
	a.want("abbrechen", uid, "POST", "/"+sid+"/cancel", map[string]any{"reason": "Test ohne Bestätigung"}, 200, "abgebrochen")
}
