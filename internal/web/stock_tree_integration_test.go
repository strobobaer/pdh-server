//go:build integration

// Lager-Baum gegen die Labor-Datenbank (Baum und Detail – Paket 2 Material, B4): stockNodes und
// stockTreeRows laden je eine Abfrage, buildStockTree zeigt nur sichtbare Orte und Teile.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestStockTreeDB ./internal/web/
package web

import (
	"strings"
	"testing"
)

func TestStockTreeDB(t *testing.T) {
	e := newSREnv(t)
	nA := e.node("ST-A ", "lagerort", "", e.dA)
	fA := e.node("ST-FA ", "fach", nA, "")
	nB := e.node("ST-B ", "lagerort", "", e.dB)
	nFree := e.node("ST-F ", "lagerort", "", "")
	nOld := e.node("ST-ALT ", "lagerort", "", "")
	e.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, nOld)

	pAB := e.part("ST-PAB ", "")
	e.stock(pAB, fA, 2)
	e.stock(pAB, nB, 3)
	pB := e.part("ST-PB ", "")
	e.stock(pB, nB, 1)
	pFree := e.part("ST-PF ", "")
	e.stock(pFree, nFree, 1)
	pNone := e.part("ST-PN ", "")
	pOld := e.part("ST-PO ", "")
	e.stock(pOld, nOld, 4)
	pOff := e.part("ST-POFF ", "")
	e.exec(`UPDATE spare_parts SET active = false WHERE id = $1::uuid`, pOff)
	uA := e.person("stva", "inventory.view@"+e.dA)
	e.warm()

	nodes, err := e.h.stockNodes(e.ctx)
	e.must(err)
	sc := e.scope(uA)
	flat := visibleStockNodes(nodes, sc, deptListHas)
	vis := map[string]bool{}
	for _, n := range flat {
		vis[n.ID] = true
	}
	if !vis[nA] || !vis[fA] || !vis[nFree] || vis[nB] || vis[nOld] {
		t.Fatalf("sichtbare Orte falsch: A=%v FA=%v Frei=%v B=%v Alt=%v", vis[nA], vis[fA], vis[nFree], vis[nB], vis[nOld])
	}

	rows, err := e.h.stockTreeRows(e.ctx, sc, partFilter{Query: e.sfx, Status: "low", Lagerort: nA})
	e.must(err)
	at := map[string][]string{}
	for _, r := range rows {
		at[r.PartID] = append(at[r.PartID], r.NodeID)
	}
	if len(at[pB]) != 0 {
		t.Errorf("Teil nur an Ort B sichtbar: %v", at[pB])
	}
	if got := strings.Join(at[pOld], ","); got != "" {
		t.Errorf("Teil am inaktiven Ort: NodeID %q, erwartet leer", got)
	}
	if len(at[pAB]) != 2 || len(at[pFree]) != 1 || len(at[pNone]) != 1 || len(at[pOff]) != 1 {
		t.Errorf("Zeilen: %v", at)
	}

	v := buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Page: "parts", Lang: "de"})
	fa := findStockNode(v.Nodes, fA)
	if fa == nil || len(fa.Leaves) != 1 || fa.Leaves[0].ID != pAB {
		t.Fatalf("Fach unter Lager A: %+v", v.Nodes)
	}
	if !strings.Contains(fa.Path, "ST-A") {
		t.Errorf("Pfad: %q", fa.Path)
	}
	if v.NoInfra == nil {
		t.Fatal("„Ohne Lagerort“ fehlt")
	}
	none := map[string]bool{}
	for _, l := range v.NoInfra.Leaves {
		none[l.ID] = true
	}
	if !none[pNone] || !none[pOld] || none[pAB] || none[pOff] {
		t.Errorf("Ohne Lagerort: %v", none)
	}
	for _, c := range v.Chips {
		if c.Key == "inactive" && c.Count != 1 {
			t.Errorf("Deaktiviert: %d", c.Count)
		}
	}
}
