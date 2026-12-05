//go:build integration

// Reste der Material-Sicht (nach 0.82.106): Lagerorte anderer Abteilungen in den Lagerbewegungen, am Etikett der
// Teileseite und in den Gründen des Menübands.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Reste ./internal/web/
package web

import (
	"html"
	"net/http"
	"strings"
	"testing"
)

// Entscheidung des Anwenders vom 02.12.2026 (Plan „Baum und Detail Paket 2 Material“, Entscheidung 4): Eine Bewegung
// ist sichtbar, wenn Anlage oder Ort in der eigenen Abteilung liegt, und zeigt dann auch den Pfad eines fremden Orts –
// anders als die Teileseite (Entscheidung 2). Ein Link ist der Ort nur, wenn die Person ihn öffnen darf.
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
	shelfPath, innerPath := "RM-Geheim "+e.sfx+" › RM-GeheimRegal "+e.sfx, "RM-Geheim "+e.sfx+" › RM-Innen "+e.sfx
	link := func(node string) string { return `href="/storage/` + node + `"` }
	detail := func(body string) string { // nur die Angaben der gewählten Bewegung
		_, rest, ok := strings.Cut(body, `id="lb-detail"`)
		if !ok {
			t.Fatal("Detail der Bewegung fehlt")
		}
		out, _, _ := strings.Cut(rest, "</dl>")
		return out
	}
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = ANY($1::uuid[])`, []string{onlyA, all}, frame)
		for place, query := range map[string]string{"Liste": "", "ohne Gruppen": "&gruppe=keine", "Export": "&export=csv"} {
			body := get(onlyA, query)
			if !strings.Contains(body, shelfPath) || !strings.Contains(body, innerPath) || !strings.Contains(body, "RM-Eigen "+e.sfx) || strings.Contains(body, foreign) {
				t.Errorf("%s, %s: Pfad eines Lagerorts fehlt", frame, place)
			}
		}
		if d := detail(get(onlyA, "&sel="+ids[shelf])); !strings.Contains(d, shelfPath) || strings.Contains(d, "/storage/") {
			t.Errorf("%s: fremder Ort im Detail: Pfad ohne Link erwartet: %s", frame, d)
		}
		if d := detail(get(onlyA, "&sel="+ids[inner])); !strings.Contains(d, innerPath) || !strings.Contains(d, link(inner)) {
			t.Errorf("%s: eigener Ort im Detail: Pfad mit Link erwartet: %s", frame, d)
		}
		if d := detail(get(all, "&sel="+ids[shelf])); !strings.Contains(d, shelfPath) || !strings.Contains(d, link(shelf)) {
			t.Errorf("%s: mit Recht überall: Pfad mit Link erwartet: %s", frame, d)
		}
	}
	// der Filter Lagerort geht über alle sichtbaren Bewegungen, auch an fremden Orten
	for _, uid := range []string{onlyA, all} {
		for q, want := range map[string]int{"": 4, "&lagerort=" + secret: 2, "&lagerort=" + shelf: 1, "&lagerort=" + gone: 1, "&lagerort=" + own: 1, "&lagerort=" + inner: 1} {
			if n := len(rows(uid, q)); n != want {
				t.Errorf("%s: %d Zeilen, erwartet %d", q, n, want)
			}
		}
	}
}

// Teileseite und Ersatzteilliste: keine Kennung eines fremden Orts am Etikett, kein Name seiner Abteilung im Menüband.
func TestResteForeignPlaceElsewhere(t *testing.T) {
	e := newSTAPI(t)
	own, secret := e.node("RE-Eigen ", "lagerort", "", e.dA), e.node("RE-Geheim ", "lagerort", "", e.dB)
	part := e.part("RE-Teil ", "")
	e.stock(part, own, 1)
	e.stock(part, secret, 4)
	oldOwn, oldSecret := e.node("RE-EigenAlt ", "lagerort", "", e.dA), e.node("RE-GeheimAlt ", "lagerort", "", e.dB)
	e.stock(part, oldOwn, 2)
	e.stock(part, oldSecret, 3)
	e.exec(`UPDATE storage_nodes SET active = false WHERE id = ANY($1::uuid[])`, []string{oldOwn, oldSecret})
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
		if strings.Contains(body, secret) || strings.Contains(body, oldSecret) || !strings.Contains(body, "Lagerort einer anderen Abteilung") || strings.Contains(body, "part="+part+"&loc=\"") {
			t.Errorf("%s: Teileseite mit Kennung des fremden Orts", frame)
		}
		if !strings.Contains(body, "/inventory/labels?part="+part+"&loc="+own) {
			t.Errorf("%s: Etikett für den eigenen Ort fehlt", frame)
		}
		if !strings.Contains(body, "/inventory/labels?part="+part+"&loc="+oldOwn) {
			t.Errorf("%s: Etikett für den eigenen, nicht mehr aktiven Ort fehlt", frame)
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
