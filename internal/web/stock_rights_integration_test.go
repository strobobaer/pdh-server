//go:build integration

// Rechte im Lager je Handler (0.82.100, Plan Baum und Detail – Paket 2 Material, Architektur 6):
// Liste, Lagerort, Zuordnen und Verschieben, Buchen in der Abteilung des Orts, Inventur,
// Lagerbewegungen, Strg+K, Etiketten und Startseiten-Widgets nach der Abteilung der Lagerorte.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Stock|Storage|MaterialBookLocation|Stocktake|MovementsStorage|PalettePartsStorage|LabelsDept|DashboardStock' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/middleware"
)

// srEnv: Lager-Testdaten (stockEnv) mit Abteilungen A und B, einer Rolle ohne Rechte und
// einem Handler mit Lager, Ersatzteilen und Vorlagen.
type srEnv struct {
	*stockEnv
	role   string
	dA, dB string
	h      *Handler
	plants []string
}

// plant: Anlage, die erst nach den Bewegungen gelöscht wird (stock_movements verweist darauf).
func (e *srEnv) plant(name, dept string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1 || $2::text, 'plant', NULLIF($3,'')::uuid) RETURNING id::text`, name, e.sfx, dept)
	e.plants = append(e.plants, id)
	return id
}

func newSREnv(t *testing.T) *srEnv {
	s := newStockEnv(t)
	e := &srEnv{stockEnv: s, role: "srtest" + s.sfx}
	e.dA, e.dB = s.dept("SRA"), s.dept("SRB")
	e.h = &Handler{db: s.pool, rbac: s.rb, tmpl: loadTestTemplates(t),
		storage: storage.NewService(storage.NewRepository(s.pool)),
		inv:     inventory.NewService(inventory.NewRepository(s.pool)),
		infra:   infrastructure.NewService(infrastructure.NewRepository(s.pool))}
	t.Cleanup(func() { // vor den Teilen (stockEnv): Bewegungen und Inventuren der Testteile und -orte
		bg := context.Background()
		_, _ = s.pool.Exec(bg, `DELETE FROM stock_movements WHERE part_id = ANY($1::uuid[]) OR storage_node_id = ANY($2::uuid[])`, s.parts, s.nodes)
		_, _ = s.pool.Exec(bg, `DELETE FROM inventory_session_items WHERE storage_node_id = ANY($1::uuid[])`, s.nodes)
		_, _ = s.pool.Exec(bg, `DELETE FROM inventory_sessions WHERE from_node_id = ANY($1::uuid[])`, s.nodes)
		_, _ = s.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'storage' AND ref_id = ANY($1::uuid[])`, s.nodes)
		_, _ = s.pool.Exec(bg, `UPDATE spare_parts SET infrastructure_id = NULL WHERE id = ANY($1::uuid[])`, s.parts)
		_, _ = s.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, e.plants)
	})
	return e
}

// person: Benutzer der Testrolle mit Einzelrechten ("perm@dept", dept leer = überall).
func (e *srEnv) person(name string, grants ...string) string {
	e.t.Helper()
	uid := e.user(name, e.role, false)
	for _, g := range grants {
		perm, dept, _ := strings.Cut(g, "@")
		e.grant(uid, perm, dept, true)
	}
	return uid
}

func (e *srEnv) req(method, path, uid string, form url.Values) *http.Request {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	ctx := context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(e.role)})
	return r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
}

// serve: Anfrage über einen Router (URL-Parameter wie im Programm).
func (e *srEnv) serve(pattern string, fn http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	rt := chi.NewRouter()
	rt.Method(r.Method, pattern, fn)
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	return w
}

func (e *srEnv) scope(uid string, perms ...string) stockScope {
	e.t.Helper()
	sc, err := e.h.stockScopeFor(e.req("GET", "/", uid, nil), perms...)
	e.must(err)
	return sc
}

func (e *srEnv) setCategory(part, cat string) {
	e.exec(`UPDATE spare_parts SET category = $2 WHERE id = $1::uuid`, part, cat)
}

func stockIDSet(ids ...string) string {
	c := append([]string(nil), ids...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func TestStockListDeptScope(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("SL-A ", "lagerort", "", e.dA)
	nB := e.node("SL-B ", "lagerort", "", e.dB)
	nFree := e.node("SL-F ", "lagerort", "", "")
	pB := e.part("SL-PB ", "")
	e.stock(pB, nB, 2)
	pFree := e.part("SL-PF ", "")
	e.stock(pFree, nFree, 1)
	pAB := e.part("SL-PAB ", "")
	e.stock(pAB, nA, 1)
	e.stock(pAB, nB, 1)
	catB, catFree, catAB := "SLK-B"+e.sfx, "SLK-F"+e.sfx, "SLK-AB"+e.sfx
	e.setCategory(pB, catB)
	e.setCategory(pFree, catFree)
	e.setCategory(pAB, catAB)
	uA := e.person("slva", "inventory.view@"+e.dA)
	uAll := e.person("slvo", "inventory.view")
	e.warm()
	sub := []string{nA, nB, nFree}
	load := func(uid string) (InventoryListData, string, map[string]bool) {
		t.Helper()
		var d InventoryListData
		e.h.loadInventoryList(e.ctx, &d, partFilter{Lagerort: nA, Query: e.sfx}, e.scope(uid), sub)
		if d.Error != "" {
			t.Fatal(d.Error)
		}
		var ids []string
		for _, r := range d.Rows {
			ids = append(ids, r.ID)
		}
		tabs := map[string]bool{}
		for _, tb := range d.Tabs {
			tabs[tb.Key] = true
		}
		return d, stockIDSet(ids...), tabs
	}
	d, rows, tabs := load(uA)
	if rows != stockIDSet(pFree, pAB) {
		t.Errorf("Abteilung A: Zeilen %s, erwartet Teil ohne Abteilung und Teil an A+B", rows)
	}
	if d.Total != 2 || tabs[catB] || !tabs[catFree] || !tabs[catAB] {
		t.Errorf("Abteilung A: Kennzahl %d (erwartet 2), Reiter %v", d.Total, tabs)
	}
	d, rows, tabs = load(uAll)
	if rows != stockIDSet(pB, pFree, pAB) || d.Total != 3 || !tabs[catB] {
		t.Errorf("überall: Zeilen %s, Kennzahl %d, Reiter %v", rows, d.Total, tabs)
	}
	// Ortsfilter: sichtbarer Teilbaum; ein fremder Ort ergibt nichts
	if got, err := e.h.stockSubtreeIDs(e.ctx, e.scope(uA), nB); err != nil || got != nil {
		t.Errorf("fremder Lagerort als Filter: %v, %v", got, err)
	}
	if got, err := e.h.stockSubtreeIDs(e.ctx, e.scope(uA), nA); err != nil || stockIDSet(got...) != nA {
		t.Errorf("eigener Lagerort als Filter: %v, %v", got, err)
	}
	// ohne Lagerort-Filter: Teil an B fehlt auch in der ganzen Liste
	var full InventoryListData
	e.h.loadInventoryList(e.ctx, &full, partFilter{Query: e.sfx}, e.scope(uA), nil)
	for _, r := range full.Rows {
		if r.ID == pB {
			t.Error("Teil an Ort B in der Liste der Abteilung A")
		}
	}
}

func TestStorageDetailDeptScope(t *testing.T) {
	e := newSREnv(t)
	root := e.node("SD-R ", "lagerort", "", "")
	cA := e.node("SD-CA ", "regal", root, e.dA)
	cB := e.node("SD-CB ", "regal", root, e.dB)
	uA := e.person("sdva", "inventory.view@"+e.dA)
	e.warm()
	wd, err := os.Getwd() // render liest die Seitenvorlage relativ zum Programmordner
	e.must(err)
	e.must(os.Chdir("../.."))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if w := e.serve("/storage/{id}", e.h.StorageDetailPage, e.req("GET", "/storage/"+cB, uA, nil)); w.Code != http.StatusNotFound {
		t.Errorf("fremder Lagerort: HTTP %d, erwartet 404", w.Code)
	}
	w := e.serve("/storage/{id}", e.h.StorageDetailPage, e.req("GET", "/storage/"+root, uA, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("Lagerort ohne Abteilung: HTTP %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "SD-CA "+e.sfx) || strings.Contains(body, "SD-CB "+e.sfx) {
		t.Errorf("Unterorte: eigener muss da sein, fremder fehlen")
	}
	if e.h.canSeeStorage(e.req("GET", "/", uA, nil), cB) || !historyModules["storage"].Can(e.h, e.req("GET", "/", uA, nil), cA) {
		t.Error("Historie: fremder Ort sichtbar oder eigener nicht")
	}

	// Ort ohne Abteilung: Bestand nur sichtbarer Teile, Bewegungen nach der Regel der
	// Lagerbewegungen (Anlage oder Ort in der eigenen Abteilung, eigene Buchungen)
	plantA, plantB := e.plant("SD-AnlA ", e.dA), e.plant("SD-AnlB ", e.dB)
	pB := e.part("SD-TeilB ", plantB) // Anlage in B, liegt am Ort ohne Abteilung → nur B
	pFree := e.part("SD-TeilF ", "")  // ohne Anlage → für jeden mit Lager-Recht
	pA := e.part("SD-TeilA ", plantA)
	for _, p := range []string{pB, pFree, pA} {
		e.stock(p, root, 3)
	}
	other := e.person("sdot")
	move := func(part, infra, by, ref string) {
		e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, reference, created_by)
			VALUES ($1::uuid, 'out', 1, 4, 3, $2::uuid, NULLIF($3,'')::uuid, $4 || $5::text, $6::uuid)`, part, root, infra, ref, e.sfx, by)
	}
	move(pB, plantB, other, "SDM-B") // Anlage B: fremd
	move(pFree, "", other, "SDM-F")  // ohne Anlage am Ort ohne Abteilung: nur mit Recht überall
	move(pA, plantA, other, "SDM-A") // Anlage A: sichtbar
	move(pFree, "", uA, "SDM-OWN")   // eigene Buchung: sichtbar
	e.grant(uA, "infrastructure.view", e.dA, true) // Referenz einer Buchung auf eine Anlage nur mit Sicht auf sie (0.82.104)
	e.warm()
	w = e.serve("/storage/{id}", e.h.StorageDetailPage, e.req("GET", "/storage/"+root, uA, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("Lagerort ohne Abteilung (2): HTTP %d", w.Code)
	}
	body = w.Body.String()
	for txt, want := range map[string]bool{"SD-TeilB " + e.sfx: false, "SD-TeilF " + e.sfx: true, "SD-TeilA " + e.sfx: true,
		"SDM-B" + e.sfx: false, "SDM-F" + e.sfx: false, "SDM-A" + e.sfx: true, "SDM-OWN" + e.sfx: true} {
		if strings.Contains(body, txt) != want {
			t.Errorf("Recht nur in A, Lagerort ohne Abteilung: %q sichtbar = %v, erwartet %v", txt, !want, want)
		}
	}
	all := e.person("sdvo", "inventory.view", "infrastructure.view")
	e.warm()
	body = e.serve("/storage/{id}", e.h.StorageDetailPage, e.req("GET", "/storage/"+root, all, nil)).Body.String()
	for _, txt := range []string{"SD-TeilB " + e.sfx, "SDM-B" + e.sfx, "SDM-F" + e.sfx} {
		if !strings.Contains(body, txt) {
			t.Errorf("Recht überall: %q fehlt", txt)
		}
	}
}

func TestStorageAssignDeptMayGrant(t *testing.T) {
	e := newSREnv(t)
	n := e.node("SA-L ", "lagerort", "", "")
	editA := e.person("saea", "inventory.edit@"+e.dA, "inventory.create@"+e.dA)
	editAll := e.person("saeo", "inventory.edit", "inventory.create")
	e.warm()
	edit := func(uid string, form url.Values) *httptest.ResponseRecorder {
		form.Set("name", "SA-L "+e.sfx)
		return e.serve("/storage/{id}/edit-web", e.h.StorageEditWeb, e.req("POST", "/storage/"+n+"/edit-web", uid, form))
	}
	own := func() string {
		var d string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(department_id::text, '') FROM storage_nodes WHERE id = $1::uuid`, n).Scan(&d))
		return d
	}
	if w := edit(editA, url.Values{"department_id": {e.dB}}); w.Code != http.StatusForbidden || own() != "" {
		t.Errorf("fremde Abteilung zuordnen: HTTP %d, Abteilung %q", w.Code, own())
	}
	if w := edit(editA, url.Values{"department_id": {e.dA}}); w.Code != http.StatusNoContent || own() != e.dA {
		t.Fatalf("eigene Abteilung zuordnen: HTTP %d %s, Abteilung %q", w.Code, w.Body.String(), own())
	}
	var msg string
	e.must(e.pool.QueryRow(e.ctx, `SELECT message FROM record_history WHERE ref_type = 'storage' AND ref_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, n).Scan(&msg))
	if !strings.Contains(msg, "Abteilung: – → SRA"+e.sfx) {
		t.Errorf("Historie: %q", msg)
	}
	if w := edit(editA, url.Values{}); w.Code != http.StatusNoContent || own() != e.dA { // ohne Feld: unverändert
		t.Errorf("Formular ohne Abteilung: HTTP %d, Abteilung %q", w.Code, own())
	}
	if w := edit(editA, url.Values{"department_id": {""}}); w.Code != http.StatusForbidden || own() != e.dA {
		t.Errorf("Abteilung entfernen (für alle sichtbar) mit Recht nur in A: HTTP %d, Abteilung %q", w.Code, own())
	}
	if w := edit(editAll, url.Values{"department_id": {""}}); w.Code != http.StatusNoContent || own() != "" {
		t.Errorf("Abteilung entfernen mit Recht überall: HTTP %d, Abteilung %q", w.Code, own())
	}
	// oberster Lagerort: ohne Abteilung nur mit Recht überall, sonst nur in eigener Abteilung
	create := func(uid, name, dept string) int {
		f := url.Values{"name": {name}, "department_id": {dept}}
		w := e.serve("/storage", e.h.StorageCreateRoot, e.req("POST", "/storage", uid, f))
		var id string
		if e.pool.QueryRow(e.ctx, `SELECT id::text FROM storage_nodes WHERE name = $1`, name).Scan(&id) == nil {
			e.nodes = append(e.nodes, id)
		}
		return w.Code
	}
	if c := create(editA, "SA-R0 "+e.sfx, ""); c != http.StatusForbidden {
		t.Errorf("oberster Ort ohne Abteilung mit Recht nur in A: HTTP %d", c)
	}
	if c := create(editA, "SA-RB "+e.sfx, e.dB); c != http.StatusForbidden {
		t.Errorf("oberster Ort in fremder Abteilung: HTTP %d", c)
	}
	if c := create(editA, "SA-RA "+e.sfx, e.dA); c != http.StatusNoContent {
		t.Errorf("oberster Ort in eigener Abteilung: HTTP %d", c)
	}
	var d string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(department_id::text, '') FROM storage_nodes WHERE name = $1`, "SA-RA "+e.sfx).Scan(&d))
	if d != e.dA {
		t.Errorf("neuer Lagerort: Abteilung %q, erwartet A", d)
	}
	if c := create(editAll, "SA-R1 "+e.sfx, ""); c != http.StatusNoContent {
		t.Errorf("oberster Ort ohne Abteilung mit Recht überall: HTTP %d", c)
	}
}

func TestStorageMoveDeptRule(t *testing.T) {
	e := newSREnv(t)
	rootA := e.node("SM-A ", "lagerort", "", e.dA)
	rootA2 := e.node("SM-A2 ", "lagerort", "", e.dA)
	rootB := e.node("SM-B ", "lagerort", "", e.dB)
	shelf := e.node("SM-R ", "regal", rootA, "") // erbt A
	editA := e.person("smea", "inventory.edit@"+e.dA)
	editAll := e.person("smeo", "inventory.edit")
	e.warm()
	move := func(uid, parent, from string) int {
		f := url.Values{"parent": {parent}, "from": {from}}
		return e.serve("/storage/{id}/move", e.h.StorageMoveWeb, e.req("POST", "/storage/"+shelf+"/move", uid, f)).Code
	}
	if c := move(editA, rootB, rootA); c != http.StatusForbidden {
		t.Errorf("in fremde Abteilung verschieben: HTTP %d, erwartet 403", c)
	}
	if c := move(editA, rootA2, rootA); c != http.StatusOK {
		t.Errorf("innerhalb der eigenen Abteilung verschieben: HTTP %d", c)
	}
	// nach ganz oben (Art Lagerort, über „Bearbeiten“): mit geerbter Abteilung würde der Ort ohne
	// Abteilung (für alle sichtbar) – nur mit Recht überall
	top := func(uid string) int {
		f := url.Values{"name": {"SM-R " + e.sfx}, "type": {"lagerort"}, "parent_id": {""}}
		return e.serve("/storage/{id}/edit-web", e.h.StorageEditWeb, e.req("POST", "/storage/"+shelf+"/edit-web", uid, f)).Code
	}
	if c := top(editA); c != http.StatusForbidden {
		t.Errorf("nach ganz oben mit Recht nur in A (geerbte Abteilung): HTTP %d, erwartet 403", c)
	}
	// mit eigener Abteilung A bleibt der Ort in A: dann genügt das Recht in A
	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = $1::uuid`, shelf, e.dA)
	if c := top(editA); c != http.StatusNoContent {
		t.Errorf("nach ganz oben mit eigener Abteilung A: HTTP %d", c)
	}
	e.exec(`UPDATE storage_nodes SET department_id = NULL, parent_id = $2::uuid, type = 'regal' WHERE id = $1::uuid`, shelf, rootA)
	if c := top(editAll); c != http.StatusNoContent {
		t.Errorf("nach ganz oben mit Recht überall: HTTP %d", c)
	}
	// Kopieren in eine fremde Abteilung, Sammelanlegen unter einem fremden Ort: nein
	copyTo := func(uid, target string) int {
		f := url.Values{"c_prefix": {"SM-K " + e.sfx}, "target_id": {target}}
		w := e.serve("/storage/{id}/copy", e.h.StorageCopyWeb, e.req("POST", "/storage/"+rootA2+"/copy", uid, f))
		if loc := w.Header().Get("Location"); strings.Contains(loc, "err=") {
			return http.StatusForbidden
		}
		return w.Code
	}
	e.exec(`UPDATE storage_nodes SET type = 'regal', parent_id = $2::uuid WHERE id = $1::uuid`, rootA2, rootA) // Quelle: Regal in A
	if c := copyTo(editA, rootB); c != http.StatusForbidden {
		t.Errorf("Kopie in fremde Abteilung: %d", c)
	}
	if w := e.serve("/storage/bulk", e.h.StorageBulkWeb, e.req("POST", "/storage/bulk", editA,
		url.Values{"parent_id": {rootB}, "l1_prefix": {"X"}, "l1_type": {"regal"}})); w.Code != http.StatusForbidden {
		t.Errorf("Sammelanlegen unter fremdem Ort: HTTP %d", w.Code)
	}
}

func TestMaterialBookLocationDept(t *testing.T) {
	e := newSREnv(t)
	plantA := e.plant("MLA-Anlage ", e.dA)
	plantB := e.plant("MLB-Anlage ", e.dB)
	nA := e.node("ML-A ", "lagerort", "", e.dA)
	nB := e.node("ML-B ", "lagerort", "", e.dB)
	nFree := e.node("ML-F ", "lagerort", "", "")
	p := e.part("ML-P ", plantA)
	p2 := e.part("ML-P2 ", plantB)
	for _, n := range []string{nA, nB, nFree} {
		e.stock(p, n, 5)
		e.stock(p2, n, 5)
	}
	bookA := e.person("mlba", "inventory.book@"+e.dA)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE path = '/inventory/book' AND user_id = $1::uuid`, bookA)
	})
	n := 0
	book := func(part, node string) int {
		n++
		f := url.Values{"art": {"in"}, "once": {fmt.Sprintf("ml-%s-%d", e.sfx, n)}, "pos_part": {part}, "pos_loc": {node}, "pos_qty": {"1"}}
		w := httptest.NewRecorder()
		e.h.MaterialBookWeb(w, e.req("POST", "/inventory/book", bookA, f))
		if w.Code == http.StatusSeeOther && strings.Contains(w.Header().Get("Location"), "err=") {
			t.Errorf("Buchung %s@%s: %s", part, node, w.Header().Get("Location"))
		}
		return w.Code
	}
	if c := book(p, nB); c != http.StatusForbidden {
		t.Errorf("Ort B mit Recht nur in A: HTTP %d, erwartet 403", c)
	}
	if c := book(p, nFree); c != http.StatusSeeOther {
		t.Errorf("Ort ohne Abteilung, Anlage des Teils in A: HTTP %d", c)
	}
	if c := book(p2, nFree); c != http.StatusForbidden {
		t.Errorf("Ort ohne Abteilung, Anlage des Teils in B: HTTP %d, erwartet 403 (Regel bis 0.82.99)", c)
	}
	if c := book(p2, nA); c != http.StatusSeeOther {
		t.Errorf("Ort A, Anlage des Teils in B: HTTP %d (es zählt der Ort)", c)
	}
	// Ortsliste und Bestände der Suche: nur Orte, an denen gebucht werden darf
	r := e.req("GET", "/inventory/book", bookA, nil)
	bsc, err := e.h.stockScopeFor(r, "inventory.book", "inventory.correct")
	e.must(err)
	_, paths, _ := e.h.stockVisiblePaths(e.ctx, bsc)
	if paths[nB] != "" || paths[nA] == "" || paths[nFree] == "" {
		t.Errorf("Ortsliste: A %q, B %q, ohne %q", paths[nA], paths[nB], paths[nFree])
	}
	bp, err := e.h.bookPartByID(r, p)
	e.must(err)
	var locs []string
	for _, l := range bp.Locs {
		locs = append(locs, l.ID)
		if l.ID == nB || strings.Contains(l.Path, "ML-B") {
			t.Errorf("Bestand am fremden Ort in der Suche: %+v", l)
		}
	}
	if stockIDSet(locs...) != stockIDSet(nA, nFree) {
		t.Errorf("Bestände der Suche: %v, erwartet A und ohne Abteilung", locs)
	}
	// Schnittstelle: dieselbe Regel
	if code, _ := e.h.InventoryBookAllowed(r, &inventory.BookMovementInput{PartID: p, Type: inventory.MovementIn, Qty: 1, StorageNodeID: nB}); code != http.StatusForbidden {
		t.Errorf("Schnittstelle Ort B: %d", code)
	}
	if code, msg := e.h.InventoryBookAllowed(r, &inventory.BookMovementInput{PartID: p2, Type: inventory.MovementIn, Qty: 1, StorageNodeID: nA}); code != 0 {
		t.Errorf("Schnittstelle Ort A: %d %s", code, msg)
	}
}

func TestStocktakeNodeDept(t *testing.T) {
	e := newSREnv(t)
	root := e.node("ST-L ", "lagerort", "", "")
	binA := e.node("ST-A ", "fach", root, e.dA)
	binB := e.node("ST-B ", "fach", root, e.dB)
	binFree := e.node("ST-F ", "fach", root, "")
	bookA := e.person("stba", "inventory.book@"+e.dA)
	bookB := e.person("stbb", "inventory.book@"+e.dB)
	e.warm()
	r := e.req("POST", "/", bookA, nil)
	if code, _ := e.h.InventoryStocktakeAllowed(r, []string{binA, binFree}); code != 0 {
		t.Errorf("eigene Abteilung und ohne Abteilung: %d", code)
	}
	if code, _ := e.h.InventoryStocktakeAllowed(r, []string{binA, binB}); code != http.StatusForbidden {
		t.Errorf("mit fremdem Ort: %d", code)
	}
	ih := inventory.NewHandler(inventory.NewService(inventory.NewRepository(e.pool)))
	call := func(fn http.HandlerFunc, pattern, path, uid string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, strings.NewReader(string(b)))
		req = req.WithContext(e.req("POST", path, uid, nil).Context())
		return e.serve(pattern, fn, req)
	}
	if w := call(ih.CreateStocktake, "/stocktake", "/stocktake", bookA, map[string]string{"from_node_id": binA, "to_node_id": binA}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("ohne Prüfung: HTTP %d, erwartet 503", w.Code)
	}
	ih.StocktakeAllowed = e.h.InventoryStocktakeAllowed
	if w := call(ih.CreateStocktake, "/stocktake", "/stocktake", bookA, map[string]string{"from_node_id": binA, "to_node_id": binB}); w.Code != http.StatusForbidden {
		t.Errorf("Bereich mit fremdem Ort: HTTP %d %s", w.Code, w.Body.String())
	}
	w := call(ih.CreateStocktake, "/stocktake", "/stocktake", bookA, map[string]string{"from_node_id": binA, "to_node_id": binA})
	if w.Code != http.StatusCreated {
		t.Fatalf("eigener Ort: HTTP %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Data struct {
			Session struct{ ID string } `json:"session"`
		} `json:"data"`
	}
	e.must(json.Unmarshal(w.Body.Bytes(), &res))
	sid := res.Data.Session.ID
	if sid == "" {
		t.Fatalf("Inventur ohne Kennung: %s", w.Body.String())
	}
	for _, c := range []struct {
		pattern string
		fn      http.HandlerFunc
		body    any
	}{
		{"/stocktake/{sessionID}/count", ih.SubmitStocktakeCounts, map[string]any{"items": []any{}}},
		{"/stocktake/{sessionID}/book", ih.BookStocktake, nil},
		{"/stocktake/{sessionID}/cancel", ih.CancelStocktake, nil},
	} {
		path := strings.Replace(c.pattern, "{sessionID}", sid, 1)
		if w := call(c.fn, c.pattern, path, bookB, c.body); w.Code != http.StatusForbidden {
			t.Errorf("%s mit Recht nur in B: HTTP %d", path, w.Code)
		}
	}
	if w := call(ih.CancelStocktake, "/stocktake/{sessionID}/cancel", "/stocktake/"+sid+"/cancel", bookA, nil); w.Code != http.StatusOK {
		t.Errorf("abbrechen mit Recht in A: HTTP %d %s", w.Code, w.Body.String())
	}
}

func TestMovementsStorageDept(t *testing.T) {
	e := newSREnv(t)
	plantA := e.plant("MV-Anlage ", e.dA)
	nB := e.node("MV-B ", "lagerort", "", e.dB)
	nFree := e.node("MV-F ", "lagerort", "", "")
	part := e.part("MV-P ", "")
	other := e.person("mvot")
	vA := e.person("mvva", "inventory.view@"+e.dA)
	vB := e.person("mvvb", "inventory.view@"+e.dB)
	e.warm()
	move := func(node, infra string) string {
		return e.id(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, reference, created_by)
			VALUES ($1::uuid, 'in', 1, 0, 1, $2::uuid, NULLIF($3,'')::uuid, 'MV-Test', $4::uuid) RETURNING id::text`, part, node, infra, other)
	}
	mB := move(nB, "")       // Ort B, ohne Anlage
	mFree := move(nFree, "") // ohne Anlage, Ort ohne Abteilung: nur mit Recht überall
	mPlant := move(nFree, plantA)
	mBoth := move(nB, plantA) // Anlage A, Ort B: für beide
	load := func(uid string) string {
		t.Helper()
		req := e.req("GET", "/inventory/movements", uid, nil)
		f := movesFilterFrom(req.URL.Query(), e.h.infraTreeViews(e.ctx))
		e.must(e.h.movesScope(req, &f))
		f.part = part
		rows, err := e.h.loadMovements(e.ctx, f, 100, nil, nil)
		e.must(err)
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return stockIDSet(ids...)
	}
	if got := load(vB); got != stockIDSet(mB, mBoth) {
		t.Errorf("Recht in B: %s, erwartet Ort B (auch mit Anlage A)", got)
	}
	if got := load(vA); got != stockIDSet(mPlant, mBoth) {
		t.Errorf("Recht in A: %s, erwartet Anlage A", got)
	}
	_ = mFree
}

func TestPalettePartsStorageDept(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("PS-A ", "lagerort", "", e.dA)
	nB := e.node("PS-B ", "lagerort", "", e.dB)
	pB := e.part("PSB-Dichtung ", "") // nur an B
	e.stock(pB, nB, 2)
	pAB := e.part("PSAB-Dichtung ", "") // an A und B
	e.stock(pAB, nA, 1)
	e.stock(pAB, nB, 3)
	vA := e.person("psva", "inventory.view@"+e.dA)
	bookB := e.person("psbb", "inventory.book@"+e.dB) // kein inventory.view: ein Lager-Recht genügt
	e.warm()
	find := func(uid string) map[string]string {
		got := map[string]string{}
		for _, it := range e.h.paletteParts(e.req("GET", "/api/palette", uid, nil), "Dichtung "+e.sfx, "de") {
			got[it.Href] = it.Hint
		}
		return got
	}
	a := find(vA)
	if _, ok := a["/inventory/"+pB]; ok {
		t.Error("Recht in A findet ein Teil nur an Ort B")
	}
	if h := a["/inventory/"+pAB]; !strings.Contains(h, "PS-A "+e.sfx) || strings.Contains(h, "PS-B") || strings.Contains(h, "(+") {
		t.Errorf("Hinweis nur mit sichtbarem Ort: %q", h)
	}
	b := find(bookB)
	if _, ok := b["/inventory/"+pB]; !ok {
		t.Errorf("Lager-Recht (buchen) in B findet das Teil an B nicht: %v", b)
	}
}

func TestLabelsDeptScope(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("LB-A ", "lagerort", "", e.dA)
	nB := e.node("LB-B ", "lagerort", "", e.dB)
	nFree := e.node("LB-F ", "lagerort", "", "")
	p := e.part("LB-P ", "")
	e.stock(p, nA, 1)
	e.stock(p, nB, 1)
	vA := e.person("lbva", "inventory.view@"+e.dA)
	e.warm()
	sc := e.scope(vA)
	items, err := e.h.loadLabelItems(e.ctx, url.Values{"part": {p}}, sc)
	e.must(err)
	if len(items) != 1 || items[0].NodeID != nA {
		t.Errorf("Etiketten eines Teils: %+v, erwartet nur Ort A", items)
	}
	if items, err := e.h.loadLabelItems(e.ctx, url.Values{"node": {nB}}, sc); err != nil || len(items) != 0 {
		t.Errorf("Etiketten des fremden Orts: %+v, %v", items, err)
	}
	seen := map[string]bool{}
	for _, o := range e.h.storageTree(e.ctx, nil, sc) {
		seen[o.ID] = true
	}
	if !seen[nA] || !seen[nFree] || seen[nB] {
		t.Errorf("Ortsbaum im Formular: A %v, ohne %v, B %v", seen[nA], seen[nFree], seen[nB])
	}
	// Rechte der Seite wie bisher: ohne Lager ansehen/bearbeiten 403
	none := e.person("lbno")
	e.warm()
	w := httptest.NewRecorder()
	e.h.PartLabelsPage(w, e.req("GET", "/inventory/labels?part="+p, none, nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", w.Code)
	}
}

func TestDashboardStockDeptScope(t *testing.T) {
	e := newSREnv(t)
	nB := e.node("DS-B ", "lagerort", "", e.dB)
	nFree := e.node("DS-F ", "lagerort", "", "")
	low := func(name, node string) string {
		id := e.id(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, critical_qty, created_by)
			VALUES ($1 || $2::text, $1, 'Stk', 2, 100000, 50000, $3::uuid) RETURNING id::text`, name, e.sfx, e.by)
		e.parts = append(e.parts, id)
		e.stock(id, node, 2)
		return id
	}
	pB := low("DS-PB ", nB)
	pFree := low("DS-PF ", nFree)
	vA := e.person("dsva", "inventory.view@"+e.dA)
	vAll := e.person("dsvo", "inventory.view")
	e.warm()
	list := func(uid string) map[string]bool {
		got, err := loadListStock(e.h, e.ctx, uid, WidgetInstance{}, func(string) bool { return true })
		e.must(err)
		out := map[string]bool{}
		for _, it := range got.([]listItem) {
			out[it.URL] = true
		}
		return out
	}
	if l := list(vA); l["/inventory/"+pB] || !l["/inventory/"+pFree] {
		t.Errorf("Bestellliste der Abteilung A: %v", l)
	}
	if l := list(vAll); !l["/inventory/"+pB] {
		t.Errorf("Bestellliste überall: %v", l)
	}
	stat := func(uid string) int {
		got, err := loadStatStock(e.h, e.ctx, uid, WidgetInstance{}, func(string) bool { return true })
		e.must(err)
		var n int
		fmt.Sscan(got.(statData).Value, &n)
		return n
	}
	if a, all := stat(vA), stat(vAll); all-a < 1 {
		t.Errorf("Nachbestellen: Abteilung A %d, überall %d – das Teil an Ort B darf in A nicht zählen", a, all)
	}
}
