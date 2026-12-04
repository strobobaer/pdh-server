//go:build integration

package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// W4: Copilot und KI-Zugang zeigen vom Lager nur, was die Person auf den Seiten sieht. Mit dem Recht nur in
// Abteilung A gibt es Teile von B nicht (auch nicht ihre Nummer), Orte von B stehen neutral da.
func TestCopilotStockSight(t *testing.T) {
	e := newMatEnv(t)
	h := e.h
	nodeA, nodeB := e.node("OFFEN-ORT ", "lagerort", "", e.dA), e.node("GEHEIM-ORT ", "lagerort", "", e.dB)
	partA, partB := e.part("OFFEN-TEIL ", ""), e.part("GEHEIM-TEIL ", "")
	e.stock(partA, nodeA, 5)
	e.stock(partA, nodeB, 3)
	e.stock(partB, nodeB, 7)
	plant := e.plant("KI-Anlage ", e.dA)
	old, fault := e.record(matKinds[0], plant, e.admin), e.record(matKinds[0], plant, e.admin)
	e.exec(`UPDATE faults SET title = 'Hydraulikpumpe undicht', description = 'Hydraulikpumpe verliert Öl' WHERE id = ANY($1::uuid[])`, []string{old, fault})
	for _, p := range []string{partA, partB} {
		e.rawReservation(matKinds[0], fault, p, nodeB)
		e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, fault_id, created_by) VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid, $4::uuid)`, p, nodeB, old, e.admin)
	}
	e.exec(`UPDATE faults SET status = 'resolved', resolution = 'Pumpe getauscht', resolved_at = now() WHERE id = $1::uuid`, old)
	inA, all := e.person("kia", "inventory.view@"+e.dA, "faults.view"), e.person("kib", "inventory.view", "faults.view")
	none := e.person("kin", "faults.view")
	e.warm()
	tool := func(uid, name string, args map[string]any) string {
		t.Helper()
		b, _ := json.Marshal(args)
		out, err := h.mcpRunCopilot(e.req("GET", "/", uid, nil), name, b)
		if err != nil {
			return "Fehler: " + err.Error()
		}
		return out
	}
	// Teil B hängt an einer Unteranlage, die zu B gehört
	sub := e.plant("KI-Unter ", e.dB)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, sub, plant)
	e.exec(`UPDATE spare_parts SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, partA, plant)
	e.exec(`UPDATE spare_parts SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, partB, sub)
	hidden := e.part("VERSTECKT-TEIL ", plant) // ausgeblendet: steht nirgends, auch nicht mit Recht überall
	e.exec(`UPDATE spare_parts SET hidden_at = now() WHERE id = $1::uuid`, hidden)
	const foreign = "Lagerort einer anderen Abteilung"
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		own        string // steht bei der Person in A
		allText    string // zusätzlich mit Recht überall
	}{
		{"Suche", "search", map[string]any{"query": e.sfx, "types": []string{"part"}}, "OFFEN-TEIL", "GEHEIM-TEIL"},
		{"Bestand über Text", "part_stock", map[string]any{"query": "TEIL " + e.sfx}, "OFFEN-TEIL", "GEHEIM-TEIL"},
		{"Bestand: Orte", "part_stock", map[string]any{"query": "OFFEN-TEIL " + e.sfx}, foreign + ": 3", "GEHEIM-ORT"},
		{"Teil aus A", "get_record", map[string]any{"type": "part", "id": partA}, "OFFEN-ORT", "GEHEIM-ORT"},
		{"Teil aus B", "get_record", map[string]any{"type": "part", "id": partB}, "", "GEHEIM-TEIL"},
		{"Reservierte Teile", "get_record", map[string]any{"type": "fault", "id": fault}, "OFFEN-TEIL", "GEHEIM-TEIL"},
		{"Teile der Anlage", "asset_overview", map[string]any{"asset": plant}, "OFFEN-TEIL", "GEHEIM-TEIL"},
	} {
		if got := tool(inA, c.tool, c.args); strings.Contains(got, "GEHEIM") || !strings.Contains(got, c.own) {
			t.Errorf("%s, Recht nur in A: %s", c.name, got)
		}
		if got := tool(all, c.tool, c.args); !strings.Contains(got, c.allText) || strings.Contains(got, foreign) || strings.Contains(got, "VERSTECKT") {
			t.Errorf("%s, Recht überall: %s", c.name, got)
		}
		if got := tool(none, c.tool, c.args); strings.Contains(got, "GEHEIM") || strings.Contains(got, "OFFEN") {
			t.Errorf("%s, ohne Lager-Recht: %s", c.name, got)
		}
	}
	// Ähnliche Fälle in der Seitenleiste nennen die verbauten Teile
	for uid, c := range map[string]struct{ a, b bool }{inA: {true, false}, all: {true, true}, none: {false, false}} {
		byCase, totals := h.copParts(e.req("GET", "/", uid, nil), []copScored{{c: &copCandidate{ref: copRef{Type: "fault", ID: old}}}})
		b, _ := json.Marshal([]any{byCase, totals})
		if strings.Contains(string(b), "OFFEN-TEIL") != c.a || strings.Contains(string(b), "GEHEIM-TEIL") != c.b {
			t.Errorf("ähnliche Fälle: %s – erwartet %+v", b, c)
		}
	}
	// ohne limitStock zeigt der Copilot kein Lager (sicherer Ausgangszustand)
	d := &copilotData{h: h, userID: all, can: func(string) bool { return true }}
	if out, err := d.partStock(e.ctx, "TEIL "+e.sfx, false); err == nil && strings.Contains(out, "TEIL "+e.sfx) {
		t.Errorf("ohne limitStock: %s", out)
	}
}
