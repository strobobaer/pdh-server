//go:build integration

// Reste der Material-Sicht (nach 0.82.106): fremde Lagerorte in den Lagerbewegungen, am Etikett der Teileseite und
// in den Gründen des Menübands.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Reste ./internal/web/
package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Ein Lagerort einer anderen Abteilung steht in den Lagerbewegungen wie auf der Teileseite: ohne Namen, Pfad und
// Kennung. Weder die Suche noch der Filter Lagerort verraten, was dort liegt.
func TestResteMovementsForeignPlace(t *testing.T) {
	e := newSTAPI(t)
	plant := e.plant("RM-Anlage ", e.dA)
	own := e.node("RM-Eigen ", "lagerort", "", e.dA)
	secret := e.node("RM-Geheim ", "lagerort", "", e.dB)
	shelf := e.node("RM-GeheimRegal ", "regal", secret, "")
	inner := e.node("RM-Innen ", "regal", secret, e.dA) // eigener Ort unter einem fremden
	gone := e.node("RM-GeheimAlt ", "lagerort", "", e.dB)
	e.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, gone)
	part, by := e.part("RM-Teil ", ""), e.person("rmby")
	onlyA, all := e.person("rmva", "inventory.view@"+e.dA), e.person("rmal", "inventory.view")
	e.warm()
	e.inRepoRoot()
	ids := map[string]string{}
	for _, n := range []string{own, shelf, inner, gone} {
		ids[n] = e.id(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, reference, created_by)
			VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid, 'RM', $4::uuid) RETURNING id::text`, part, n, plant, by)
	}
	get := func(uid, query string) string {
		t.Helper()
		w := e.serve("/inventory/movements", e.h.InventoryMovementsPage, e.req("GET", "/inventory/movements?teil="+part+query, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %.300s", query, w.Code, w.Body.String())
		}
		return html.UnescapeString(w.Body.String())
	}
	rows := func(uid, query string) [][]string { return csvRows(t, get(uid, "&export=csv"+query)) }
	const foreign = "Lagerort einer anderen Abteilung"
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = ANY($1::uuid[])`, []string{onlyA, all}, frame)
		out := map[string]string{"Liste": get(onlyA, ""), "ohne Gruppen": get(onlyA, "&gruppe=keine"), "Export": get(onlyA, "&export=csv"),
			"Detail fremd": get(onlyA, "&sel="+ids[shelf]), "Detail fremd, deaktiviert": get(onlyA, "&sel="+ids[gone]), "Detail eigen": get(onlyA, "&sel="+ids[inner])}
		for place, body := range out {
			for _, s := range []string{"RM-Geheim", secret, shelf, gone} {
				if i := strings.Index(body, s); i >= 0 {
					t.Errorf("%s, %s: %q in der Ausgabe: …%s…", frame, place, s, body[max(0, i-120):min(len(body), i+60)])
				}
			}
			if !strings.Contains(body, foreign) || !strings.Contains(body, "RM-Eigen "+e.sfx) || !strings.Contains(body, "RM-Innen "+e.sfx) {
				t.Errorf("%s, %s: ohne %q oder ohne die eigenen Orte", frame, place, foreign)
			}
		}
		if !strings.Contains(out["Detail eigen"], `href="/storage/`+inner+`"`) {
			t.Errorf("%s: Verweis auf den eigenen Ort fehlt", frame)
		}
		if body := get(all, "&sel="+ids[shelf]); !strings.Contains(body, `<a href="/storage/`+shelf+`">RM-Geheim `+e.sfx+" › RM-GeheimRegal "+e.sfx) || strings.Contains(body, foreign) {
			t.Errorf("%s: mit Recht überall fehlt Pfad oder Verweis", frame)
		}
	}
	// Anzahl und Zeilen bleiben; Suche und Filter gehen nicht über fremde Orte
	if n := len(rows(onlyA, "")); n != 4 {
		t.Errorf("%d Zeilen, erwartet 4", n)
	}
	for q, want := range map[string]int{"&q=" + url.QueryEscape("RM-Geheim"): 0, "&q=" + shelf: 0, "&lagerort=" + secret: 0, "&lagerort=" + shelf: 0,
		"&lagerort=" + gone: 0, "&lagerort=" + own: 1, "&lagerort=" + inner: 1} {
		if n := len(rows(onlyA, q)); n != want {
			t.Errorf("Recht in A, %s: %d Zeilen, erwartet %d", q, n, want)
		}
	}
	for q, want := range map[string]int{"&lagerort=" + secret: 2, "&lagerort=" + gone: 1} {
		if n := len(rows(all, q)); n != want {
			t.Errorf("Recht überall, %s: %d Zeilen, erwartet %d", q, n, want)
		}
	}
}

// Sind die Abteilungen oder Lagerorte nicht lesbar, gibt es keine Lagerbewegungen statt aller Namen.
func TestResteMovementsLoadError(t *testing.T) {
	e := newSTAPI(t)
	uid := e.person("rmle", "inventory.view@"+e.dA)
	e.warm()
	req := e.req("GET", "/inventory/movements?export=csv", uid, nil)
	ctx, stop := context.WithCancel(req.Context())
	stop()
	if w := e.serve("/inventory/movements", e.h.InventoryMovementsPage, req.WithContext(ctx)); w.Code != http.StatusInternalServerError {
		t.Errorf("HTTP %d, erwartet 500", w.Code)
	}
}

// Teileseite und Ersatzteilliste: keine Kennung eines fremden Orts am Etikett, kein Name seiner Abteilung im Menüband.
func TestResteForeignPlaceElsewhere(t *testing.T) {
	e := newSTAPI(t)
	own, secret := e.node("RE-Eigen ", "lagerort", "", e.dA), e.node("RE-Geheim ", "lagerort", "", e.dB)
	part := e.part("RE-Teil ", "")
	e.stock(part, own, 1)
	e.stock(part, secret, 4)
	onlyA := e.newFrameUser("reva", "inventory.view@"+e.dA, "inventory.book@"+e.dA, "inventory.edit@"+e.dA)
	all := e.newFrameUser("real", "inventory.view")
	e.warm()
	e.inRepoRoot()
	var deptB string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name FROM departments WHERE id = $1::uuid`, e.dB).Scan(&deptB))
	get := func(uid, pattern string, fn http.HandlerFunc, path string) string {
		t.Helper()
		w := e.serve(pattern, fn, e.req("GET", path, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d", path, w.Code)
		}
		return html.UnescapeString(w.Body.String())
	}
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = ANY($1::uuid[])`, []string{onlyA, all}, frame)
		body := get(onlyA, "/inventory/{id}", e.h.PartDetailPage, "/inventory/"+part)
		if strings.Contains(body, secret) || !strings.Contains(body, "Lagerort einer anderen Abteilung") || strings.Contains(body, "part="+part+"&loc=\"") {
			t.Errorf("%s: Teileseite mit Kennung des fremden Orts", frame)
		}
		if !strings.Contains(body, "/inventory/labels?part="+part+"&loc="+own) {
			t.Errorf("%s: Etikett für den eigenen Ort fehlt", frame)
		}
		if body := get(all, "/inventory/{id}", e.h.PartDetailPage, "/inventory/"+part); !strings.Contains(body, "/inventory/labels?part="+part+"&loc="+secret) {
			t.Errorf("%s: Etikett mit Recht überall fehlt", frame)
		}
	}
	for path, fn := range map[string]http.HandlerFunc{"/inventory": e.h.Inventory, "/inventory/movements": e.h.InventoryMovementsPage, "/storage": e.h.StoragePage} {
		body := get(onlyA, path, fn, path+"?lagerort="+secret+"&open="+secret)
		if i := strings.Index(body, deptB); i >= 0 {
			t.Errorf("%s: Name der fremden Abteilung: …%s…", path, body[max(0, i-200):min(len(body), i+60)])
		}
		if strings.Contains(body, "loc="+secret) || strings.Contains(body, "node="+secret) || strings.Contains(body, `/storage/`+secret) {
			t.Errorf("%s: Taste mit der Kennung des fremden Orts", path)
		}
	}
	// eigener Ort: Buchen weiter mit festem Ort
	if body := get(onlyA, "/inventory", e.h.Inventory, "/inventory?lagerort="+own); !strings.Contains(body, "/inventory/book?loc="+own) {
		t.Error("eigener Ort: Material buchen ohne festen Ort")
	}
}
