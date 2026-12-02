//go:build integration

// Lagerseiten im neuen Rahmen gegen die Labor-Datenbank (Baum und Detail – Paket 2 Material,
// B7): Baum, Liste, Export und Kurzansicht nach der Abteilung der Lagerorte; große Liste;
// Ziehen im Lager-Baum nur mit inventory.edit; oberster Lagerort ohne Abteilung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestStockTreeDeptScope|TestPartBriefDeptScope|TestInventoryTreeLarge|TestStorageTreeDragMarkup|TestStorageRootNeedsDept|TestLabelsListLagerort' ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// newFrameUser: Benutzer der Testrolle im neuen Rahmen.
func (e *srEnv) newFrameUser(name string, grants ...string) string {
	e.t.Helper()
	uid := e.person(name, grants...)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	return uid
}

// inRepoRoot: render liest die Seitenvorlagen relativ zum Programmordner.
func (e *srEnv) inRepoRoot() {
	e.t.Helper()
	wd, err := os.Getwd()
	e.must(err)
	e.must(os.Chdir("../.."))
	e.t.Cleanup(func() { _ = os.Chdir(wd) })
}

func TestStockTreeDeptScope(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("SF-A ", "lagerort", "", e.dA)
	rA := e.node("SF-RA ", "regal", nA, "")
	nB := e.node("SF-Geheim ", "lagerort", "", e.dB)
	rB := e.node("SF-GeheimRegal ", "regal", nB, "")
	pA := e.part("SF-TeilA ", "")
	e.stock(pA, rA, 2)
	pB := e.part("SF-TeilB ", "")
	e.stock(pB, rB, 3)
	pAB := e.part("SF-TeilAB ", "")
	e.stock(pAB, nA, 1)
	e.stock(pAB, rB, 4)
	uA := e.newFrameUser("sfva", "inventory.view@"+e.dA)
	e.warm()
	e.inRepoRoot()
	secret := "SF-Geheim"

	get := func(path string) string {
		t.Helper()
		w := e.serve("/inventory", e.h.Inventory, e.req("GET", path, uA, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := get("/inventory?q=" + url.QueryEscape(e.sfx))
	if !strings.Contains(body, `class="wt-tree"`) || !strings.Contains(body, "SF-A "+e.sfx) {
		t.Fatalf("neuer Rahmen ohne Baum oder ohne eigenen Ort")
	}
	if strings.Contains(body, secret) || strings.Contains(body, nB) || strings.Contains(body, rB) {
		t.Error("fremder Lagerort im Baum oder in der Liste")
	}
	if !strings.Contains(body, "SF-TeilAB "+e.sfx) || strings.Contains(body, "SF-TeilB "+e.sfx+"<") {
		t.Error("Teile: AB muss da sein, B (nur fremd) fehlen")
	}

	// fremder Ort als Filter: kein Name, kein Teil, Hinweis statt Auswahl
	body = get("/inventory?lagerort=" + nB)
	if strings.Contains(body, secret) || strings.Contains(body, "SF-TeilB "+e.sfx) || strings.Contains(body, `data-wa-row="`+pAB+`"`) {
		t.Error("?lagerort=<fremd> zeigt fremde Daten oder Zeilen in der Liste")
	}
	if !strings.Contains(body, "Nicht im Baum") {
		t.Error("?lagerort=<fremd>: Hinweis im Baum fehlt")
	}

	// eigener Ort: Teilbaum samt Regal
	body = get("/inventory?lagerort=" + nA)
	if !strings.Contains(body, "SF-TeilA "+e.sfx) || !strings.Contains(body, "SF-TeilAB "+e.sfx) || strings.Contains(body, secret) {
		t.Error("?lagerort=<eigen>: Teile des Teilbaums fehlen oder fremder Ort sichtbar")
	}

	// Export: nur sichtbare Pfade
	w := e.serve("/inventory", e.h.Inventory, e.req("GET", "/inventory?export=csv&q="+url.QueryEscape(e.sfx), uA, nil))
	csvBody := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(csvBody, "SF-TeilAB "+e.sfx) || !strings.Contains(csvBody, "SF-A "+e.sfx) {
		t.Fatalf("Export: HTTP %d\n%s", w.Code, csvBody)
	}
	if strings.Contains(csvBody, secret) || strings.Contains(csvBody, "SF-TeilB "+e.sfx+";") {
		t.Errorf("Export zeigt Fremdes:\n%s", csvBody)
	}

	// Lager: fremder Ort fehlt auch dort
	w = e.serve("/storage", e.h.StoragePage, e.req("GET", "/storage", uA, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SF-A "+e.sfx) || strings.Contains(w.Body.String(), secret) {
		t.Errorf("Lager: HTTP %d, fremder Ort sichtbar = %v", w.Code, strings.Contains(w.Body.String(), secret))
	}
}

func TestPartBriefDeptScope(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("SB-A ", "lagerort", "", e.dA)
	nB := e.node("SB-Geheim ", "lagerort", "", e.dB)
	pB := e.part("SB-TeilB ", "")
	e.stock(pB, nB, 3)
	pAB := e.part("SB-TeilAB ", "")
	e.stock(pAB, nA, 1)
	e.stock(pAB, nB, 4)
	e.exec(`UPDATE spare_parts SET min_qty = 7, critical_qty = 2, stock_qty = 5 WHERE id = $1::uuid`, pAB)
	other := e.person("sbot")
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, reference, created_by)
		VALUES ($1::uuid, 'in', 4, 0, 4, $2::uuid, 'SBM-B', $3::uuid)`, pAB, nB, other)
	uA := e.newFrameUser("sbva", "inventory.view@"+e.dA)
	e.warm()
	e.inRepoRoot()
	brief := func(id string) *httpRec {
		w := e.serve("/inventory/{id}/brief", e.h.PartBrief, e.req("GET", "/inventory/"+id+"/brief", uA, nil))
		return &httpRec{w.Code, w.Body.String(), w.Header().Get("Cache-Control")}
	}
	if r := brief(pB); r.code != http.StatusNotFound {
		t.Errorf("Teil nur an fremdem Ort: HTTP %d, erwartet 404", r.code)
	}
	r := brief(pAB)
	if r.code != http.StatusOK {
		t.Fatalf("eigenes Teil: HTTP %d %s", r.code, r.body)
	}
	for _, want := range []string{`data-wa-brief-for="` + pAB + `"`, "SB-A " + e.sfx, "Lagerort einer anderen Abteilung",
		`<template class="wa-brief-ribbon">`, `aria-label="Ersatzteil"`, `aria-label="Reiter"`, ">7 "} {
		if !strings.Contains(r.body, want) {
			t.Errorf("Kurzansicht ohne %q:\n%s", want, r.body)
		}
	}
	if strings.Contains(r.body, "SB-Geheim") || strings.Contains(r.body, nB) {
		t.Errorf("Kurzansicht nennt den fremden Ort:\n%s", r.body)
	}
	if r.cache != "no-store" {
		t.Errorf("Cache-Control %q", r.cache)
	}
	// mit Recht überall: Pfad sichtbar
	all := e.newFrameUser("sbvall", "inventory.view")
	e.warm()
	w := e.serve("/inventory/{id}/brief", e.h.PartBrief, e.req("GET", "/inventory/"+pAB+"/brief", all, nil))
	if !strings.Contains(w.Body.String(), "SB-Geheim "+e.sfx) {
		t.Error("Recht überall: Ort B fehlt")
	}
}

type httpRec struct {
	code        int
	body, cache string
}

// 2000 Teile an 300 Orten (je Teil 2 Orte): die Liste im neuen Rahmen bleibt unter 5 s, ein
// Knoten mit mehr als 50 Teilen zeigt „weitere N in der Liste“.
func TestInventoryTreeLarge(t *testing.T) {
	e := newSREnv(t)
	const nNodes, nParts = 300, 2000
	var nodes []string
	roots := make([]string, 10)
	for i := range roots {
		roots[i] = e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ($1, 'lagerort', $2::uuid) RETURNING id::text`,
			fmt.Sprintf("TL-L%02d %s", i, e.sfx), e.by)
		nodes = append(nodes, roots[i])
	}
	var kids []string
	e.must(e.pool.QueryRow(e.ctx, `WITH ins AS (INSERT INTO storage_nodes (name, type, parent_id, created_by)
			SELECT 'TL-R' || lpad(g::text, 3, '0') || ' ' || $1, 'regal', ($2::uuid[])[1 + g % 10], $3::uuid
			FROM generate_series(1, $4::int) g RETURNING id)
		SELECT array_agg(id::text) FROM ins`, e.sfx, roots, e.by, nNodes-len(roots)).Scan(&kids))
	nodes = append(nodes, kids...)
	var parts []string
	e.must(e.pool.QueryRow(e.ctx, `WITH ins AS (INSERT INTO spare_parts (part_number, name, unit, created_by)
			SELECT 'TL-P' || lpad(g::text, 4, '0') || $1, 'TL-Teil ' || lpad(g::text, 4, '0') || ' ' || $1, 'Stk', $2::uuid
			FROM generate_series(1, $3::int) g RETURNING id)
		SELECT array_agg(id::text ORDER BY id) FROM ins`, e.sfx, e.by, nParts).Scan(&parts))
	t.Cleanup(func() { // vor stockEnv: Bestand, Teile, Orte dieses Tests
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = ANY($1::uuid[])`, parts)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = ANY($1::uuid[])`, parts)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, kids)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, roots)
	})
	var sp, sn []string
	for i, p := range parts {
		first, second := i%nNodes, (i+150)%nNodes
		if i > 0 && i < 60 {
			second = 0 // der erste Ort bekommt über 50 Teile
		}
		sp, sn = append(sp, p, p), append(sn, nodes[first], nodes[second])
	}
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty)
		SELECT unnest($1::uuid[]), unnest($2::uuid[]), 2`, sp, sn)
	u := e.newFrameUser("tlview", "inventory.view")
	e.warm()
	e.inRepoRoot()

	start := time.Now()
	w := e.serve("/inventory", e.h.Inventory, e.req("GET", "/inventory?q="+url.QueryEscape(e.sfx), u, nil))
	took := time.Since(start)
	t.Logf("Ersatzteilliste mit %d Teilen an %d Orten: %v, %d KB", nParts, nNodes, took, w.Body.Len()/1024)
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
	}
	if took > 5*time.Second {
		t.Errorf("Seite braucht %v (Grenze 5 s)", took)
	}
	body := w.Body.String()
	if !regexp.MustCompile(`class="wt-more"[^>]*><a class="wt-row" href="[^"]*lagerort=`+nodes[0]+`[^"]*"[^>]*>weitere \d+ in der Liste<`).MatchString(body) {
		t.Error("Knoten mit über 50 Teilen ohne „weitere N in der Liste“")
	}
	if !strings.Contains(body, "TL-Teil 2000 "+e.sfx) {
		t.Error("Liste unvollständig (Teil 2000 fehlt)")
	}
}

// Ziehen im Lager-Baum nur mit inventory.edit.
func TestStorageTreeDragMarkup(t *testing.T) {
	e := newSREnv(t)
	e.node("SD-Drag ", "lagerort", "", "")
	edit := e.newFrameUser("sdedit", "inventory.view", "inventory.edit")
	view := e.newFrameUser("sdview", "inventory.view")
	e.warm()
	e.inRepoRoot()
	for uid, want := range map[string]bool{edit: true, view: false} {
		w := e.serve("/storage", e.h.StoragePage, e.req("GET", "/storage", uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d", w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, `class="wt-tree"`) {
			t.Fatal("kein Baum im neuen Rahmen")
		}
		if got := strings.Contains(body, "data-tree-move"); got != want {
			t.Errorf("inventory.edit=%v: data-tree-move = %v", want, got)
		}
	}
}

// Oberster Lagerort: wer nicht überall anlegen darf, muss eine Abteilung wählen – der Server
// lehnt ohne Abteilung ab und legt nichts an; die eigene Abteilung ist vorgewählt. Ruling B7:
// inventory.create in der Abteilung genügt (ohne inventory.edit dort).
func TestStorageRootNeedsDept(t *testing.T) {
	e := newSREnv(t)
	uA := e.newFrameUser("srnd", "inventory.view@"+e.dA, "inventory.create@"+e.dA)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, uA, e.dA)
	e.warm()
	e.inRepoRoot()
	name := "SR-Ohne " + e.sfx
	w := e.serve("/storage", e.h.StorageCreateRoot, e.req("POST", "/storage", uA, url.Values{"name": {name}}))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Abteilung") {
		t.Errorf("ohne Abteilung: HTTP %d %s", w.Code, w.Body.String())
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM storage_nodes WHERE name = $1`, name).Scan(&n))
	if n != 0 {
		t.Fatalf("trotz Ablehnung angelegt: %d", n)
	}
	nameB := "SR-Fremd " + e.sfx
	w = e.serve("/storage", e.h.StorageCreateRoot, e.req("POST", "/storage", uA, url.Values{"name": {nameB}, "department_id": {e.dB}}))
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM storage_nodes WHERE name = $1`, nameB).Scan(&n))
	if w.Code != http.StatusForbidden || n != 0 {
		t.Errorf("fremde Abteilung B: HTTP %d, angelegt %d", w.Code, n)
	}
	w = e.serve("/storage", e.h.StorageCreateRoot, e.req("POST", "/storage", uA, url.Values{"name": {"SR-Mit " + e.sfx}, "department_id": {e.dA}}))
	var id string
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM storage_nodes WHERE name = $1`, "SR-Mit "+e.sfx).Scan(&id)
	if id != "" {
		e.nodes = append(e.nodes, id)
	}
	if w.Code != http.StatusNoContent || id == "" {
		t.Fatalf("mit Abteilung: HTTP %d %s", w.Code, w.Body.String())
	}

	// Seite: Formular ohne „keine Abteilung“, eigene vorgewählt; ?neu=1 öffnet die Karte
	body := e.serve("/storage", e.h.StoragePage, e.req("GET", "/storage?neu=1", uA, nil)).Body.String()
	if strings.Contains(body, "für alle mit Lager-Recht sichtbar") {
		t.Error("„keine Abteilung“ wählbar ohne Recht überall")
	}
	if !strings.Contains(body, `<option value="`+e.dA+`" selected>`) {
		t.Error("eigene Abteilung nicht vorgewählt")
	}
	if !strings.Contains(body, `id="new-root" style="display:block"`) {
		t.Error("?neu=1 öffnet die Karte nicht")
	}
	if strings.Contains(body, "Keine Abteilung wählbar") {
		t.Error("Hinweis „keine Abteilung wählbar“ trotz Abteilung A")
	}
	acts := func(uid string) stockActs {
		r := e.req("GET", "/storage", uid, nil)
		return e.h.stockActsFor(r, &BaseData{NewFrame: true, Lang: "de"}, stockSel{})
	}
	if a := acts(uA); !a.NewNode.OK {
		t.Errorf("Taste Lagerort mit inventory.create in A: %+v", a.NewNode)
	}
	// ohne inventory.create: Taste grau mit Grund
	viewer := e.newFrameUser("srnv", "inventory.view@"+e.dA)
	// inventory.create nur in einer stillgelegten Abteilung: nichts wählbar – grau, Hinweis im Formular
	dOff := e.dept("SROFF")
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, dOff)
	offOnly := e.newFrameUser("srno", "inventory.view@"+e.dA, "inventory.create@"+dOff)
	e.warm()
	if a := acts(viewer); a.NewNode.OK || !strings.Contains(a.NewNode.Why, "fehlt das Recht") {
		t.Errorf("ohne inventory.create: %+v", a.NewNode)
	}
	if a := acts(offOnly); a.NewNode.OK || !strings.Contains(a.NewNode.Why, "in einer Abteilung") {
		t.Errorf("inventory.create ohne wählbare Abteilung: %+v", a.NewNode)
	}
	if body := e.serve("/storage", e.h.StoragePage, e.req("GET", "/storage?neu=1", offOnly, nil)).Body.String(); !strings.Contains(body, "Keine Abteilung wählbar") {
		t.Error("Hinweis „keine Abteilung wählbar“ fehlt")
	}
	// ?kopieren=<id> öffnet die Kopier-Karte für einen sichtbaren Ort (Kopieren braucht inventory.edit)
	editor := e.newFrameUser("srne", "inventory.view@"+e.dA, "inventory.edit@"+e.dA)
	e.warm()
	if body := e.serve("/storage", e.h.StoragePage, e.req("GET", "/storage?kopieren="+id, editor, nil)).Body.String(); !strings.Contains(body, "/storage/"+id+"/copy") {
		t.Error("?kopieren öffnet die Kopier-Karte nicht")
	}
}

// Etiketten aus der Liste mit Lagerort: nur Teile und Plätze im sichtbaren Teilbaum.
func TestLabelsListLagerort(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("SLL-A ", "lagerort", "", e.dA)
	old := e.node("SLL-Alt ", "regal", nA, "")
	fA := e.node("SLL-F ", "fach", old, "")
	e.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, old) // inaktiver Zwischenknoten
	nB := e.node("SLL-B ", "lagerort", "", e.dB)
	pA := e.part("SLL-TeilA ", "")
	e.stock(pA, fA, 1)
	pB := e.part("SLL-TeilB ", "")
	e.stock(pB, nB, 1)
	uA := e.person("sllva", "inventory.view@"+e.dA)
	e.warm()
	sc := e.scope(uA)
	items, err := e.h.loadLabelItems(e.ctx, url.Values{"list": {"1"}, "q": {e.sfx}, "lagerort": {nA}}, sc)
	e.must(err)
	if len(items) != 1 || items[0].PartID != pA || items[0].NodeID != fA {
		t.Errorf("Etiketten am eigenen Ort (durch inaktiven Zwischenknoten): %+v", items)
	}
	if items, err = e.h.loadLabelItems(e.ctx, url.Values{"list": {"1"}, "q": {e.sfx}, "lagerort": {nB}}, sc); err != nil || len(items) != 0 {
		t.Errorf("Etiketten am fremden Ort: %+v %v", items, err)
	}
}
