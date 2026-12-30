//go:build integration

// Werkzeugarchiv: Kleinteile als Menge über die Oberfläche – Wechsel, Schritte, Zurücknehmen, Einstellungen, Übernahme aus dem Lager.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ToolingPart ./internal/web/
package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// tlParts: eine Art „beides“ mit einem Teil je Abteilung und Lagerorten für alle Zustände (Abteilung A).
type tlParts struct {
	*tlEnv
	infra, place, partA, partB         string
	sharp, inUse, blunt, away, foreign string
	full, noStock, foreignUser         string
}

func newTLParts(t *testing.T) *tlParts {
	e := &tlParts{tlEnv: newTLEnv(t)}
	bg := context.Background()
	e.exec(`UPDATE tooling_kinds SET tracking = 'both' WHERE id = $1::uuid`, e.kind)
	e.infra = e.site("KT-A", e.dA)
	e.place = e.tlEnv.place(e.infra, "Messerkopf ")
	e.sharp, e.inUse, e.blunt, e.away = e.shelf("KT scharf ", e.dA), e.shelf("KT Einsatz ", e.dA), e.shelf("KT stumpf ", e.dA), e.shelf("KT ausser ", e.dA)
	e.foreign = e.shelf("KT fremd ", e.dB)
	by := e.srEnv.person("ktbestand")
	part := func(name string) string { // die Abteilung folgt aus dem Lagerort des Bestands
		return e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('KT-' || $1 || $2::text, $1 || ' ' || $2::text, 'Stk', $3::uuid) RETURNING id::text`, name, e.sfx, by)
	}
	e.partA, e.partB = part("Messer-A"), part("Messer-B")
	for role, n := range map[string]string{tooling.RoleInUse: e.inUse, tooling.RoleBlunt: e.blunt, tooling.RoleAway: e.away} {
		e.exec(`INSERT INTO tooling_stock_roles (department_id, role, storage_node_id) VALUES ($1::uuid, $2, $3::uuid)`, e.dA, role, n)
	}
	parts := []string{e.partA, e.partB}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM tooling_stock_moves WHERE movement_id IN (SELECT id FROM stock_movements WHERE part_id = ANY($1::uuid[]))`,
			`DELETE FROM tooling_part_events WHERE part_id = ANY($1::uuid[])`, `DELETE FROM tooling_uses WHERE part_id = ANY($1::uuid[])`,
			`DELETE FROM tooling_parts WHERE part_id = ANY($1::uuid[])`, `UPDATE tooling_items SET part_id = NULL WHERE part_id = ANY($1::uuid[])`,
		} {
			if _, err := e.pool.Exec(bg, q, parts); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
		if err := testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: parts, Nodes: []string{e.sharp, e.inUse, e.blunt, e.away, e.foreign}}); err != nil {
			t.Errorf("aufräumen: %v", err)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = ANY($1::uuid[])`, parts)
		if _, err := e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = ANY($1::uuid[])`, parts); err != nil {
			t.Errorf("aufräumen: %v", err)
		}
	})
	for _, p := range parts {
		e.exec(`INSERT INTO tooling_parts (part_id, kind_id) VALUES ($1::uuid, $2::uuid)`, p, e.kind)
	}
	svc := inventory.NewService(inventory.NewRepository(e.pool))
	for p, n := range map[string]string{e.partA: e.sharp, e.partB: e.foreign} {
		if _, err := svc.Book(bg, &inventory.BookMovementInput{PartID: p, Type: inventory.MovementIn, Qty: 50, StorageNodeID: n, Reference: "Test"}, by); err != nil {
			t.Fatal(err)
		}
	}
	at := func(dept string, perms ...string) (out []string) {
		for _, p := range perms {
			out = append(out, p+"@"+dept)
		}
		return out
	}
	tl := []string{"tooling.view", "tooling.change", "tooling.sharpen", "tooling.retire", "tooling.edit", "infrastructure.view", "inventory.view"}
	e.full = e.newFrameUser("ktfull", append(at(e.dA, tl...), "inventory.book@"+e.dA)...)
	e.noStock = e.newFrameUser("ktnobook", at(e.dA, tl...)...)
	e.foreignUser = e.newFrameUser("ktfremd", append(at(e.dB, tl...), "inventory.book@"+e.dB)...)
	return e
}

func (e *tlParts) pick(part, node string) string { return toolingPartPick + part + ":" + node }

// stock prüft scharf, im Einsatz, stumpf, außer Haus.
func (e *tlParts) stock(what string, want ...string) {
	e.t.Helper()
	for i, n := range []string{e.sharp, e.inUse, e.blunt, e.away} {
		if got := e.str(`SELECT COALESCE((SELECT trim_scale(qty)::text FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), '0')`, e.partA, n); got != want[i] {
			e.t.Fatalf("%s: Bestand %s ist %s, erwartet %s", what, []string{"scharf", "im Einsatz", "stumpf", "außer Haus"}[i], got, want[i])
		}
	}
}

func (e *tlParts) mount(uid, once, qty string) *httptest.ResponseRecorder {
	return e.change(uid, e.place, "", e.pick(e.partA, e.sharp), once, url.Values{"in_qty": {qty}})
}

func TestToolingPartChangeWeb(t *testing.T) {
	e := newTLParts(t)
	page := e.get(e.full, "/werkzeuge/wechsel?stelle="+e.place)
	wantBody(t, "Auswahl", page, []string{e.pick(e.partA, e.sharp), `name="in_qty"`}, []string{e.partB, "KT fremd "})
	wantBody(t, "ohne Lagerrecht", e.get(e.noStock, "/werkzeuge/wechsel?stelle="+e.place), nil, []string{e.pick(e.partA, e.sharp)})

	wantCode(t, "ohne Stückzahl", e.mount(e.full, newBookOnce(), ""), 422)
	wantCode(t, "mehr als da ist", e.mount(e.full, newBookOnce(), "51"), 422)
	wantCode(t, "ohne Lager buchen", e.mount(e.noStock, newBookOnce(), "25"), 422)
	wantCode(t, "fremde Abteilung", e.mount(e.foreignUser, newBookOnce(), "25"), 422)
	wantCode(t, "fremdes Teil", e.change(e.full, e.place, "", e.pick(e.partB, e.foreign), newBookOnce(), url.Values{"in_qty": {"5"}}), 422)
	e.stock("nichts gebucht", "50", "0", "0", "0")

	once := newBookOnce()
	w := e.mount(e.full, once, "25")
	wantCode(t, "Einbau", w, 303)
	wantCode(t, "doppelt", e.mount(e.full, once, "25"), 303)
	e.stock("Einbau", "25", "25", "0", "0")
	wantBody(t, "Ergebnis", e.get(e.full, w.Header().Get("Location")), []string{"Wechsel gespeichert.", "Messer-A", "25"}, nil)
	wantBody(t, "Stelle", e.get(e.full, "/werkzeuge/stellen/"+e.place), []string{"Messer-A", toolingPartsURL + "/" + e.partA}, nil)

	use := e.openUse(e.place)
	page = e.get(e.full, "/werkzeuge/wechsel?stelle="+e.place)
	wantBody(t, "Ausbau", page, []string{`name="qty_blunt"`, `name="qty_back"`, `name="qty_gone"`}, nil)
	split := func(blunt, back, gone string) url.Values {
		return url.Values{"nichts": {"1"}, "qty_blunt": {blunt}, "qty_back": {back}, "qty_gone": {gone}, "storage_node_id": {e.sharp}}
	}
	wantCode(t, "nicht aufgeteilt", e.change(e.full, e.place, use, "", newBookOnce(), split("20", "", "")), 422)
	wantCode(t, "ohne Grund", e.change(e.full, e.place, use, "", newBookOnce(), split("20", "4", "1")), 422)
	e.stock("nicht ausgebaut", "25", "25", "0", "0")
	reason := e.str(`SELECT id::text FROM tooling_reasons WHERE use = 'retire' AND active ORDER BY name LIMIT 1`)
	f := split("20", "4", "1")
	f.Set("retire_reason_id", reason)
	w = e.change(e.full, e.place, use, "", newBookOnce(), f)
	wantCode(t, "Ausbau", w, 303)
	e.stock("Ausbau", "29", "0", "20", "0")
	wantBody(t, "Aufteilung", e.get(e.full, w.Header().Get("Location")), []string{"20 stumpf", "4 unbenutzt zurück", "1 ausgemustert"}, nil)
	if n := e.str(`SELECT COUNT(*)::text FROM stock_movements m JOIN tooling_stock_moves t ON t.movement_id = m.id WHERE m.part_id = $1::uuid AND m.infrastructure_id = $2::uuid`, e.partA, e.infra); n != "1" {
		t.Errorf("Ausgemustertes ohne Bezug zur Anlage: %s", n)
	}
	wantCode(t, "veraltet", e.change(e.full, e.place, use, "", newBookOnce(), split("25", "", "")), 409)
}

func TestToolingPartForeignSight(t *testing.T) {
	e := newTLParts(t)
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "10"), 303)
	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = ANY($1::uuid[])`, []string{e.sharp, e.inUse}, e.dB)
	e.warm()
	page := e.get(e.full, "/werkzeuge/stellen/"+e.place)
	wantBody(t, "fremdes Teil", page, []string{toolingPartForeign}, []string{"Messer-A", e.partA})
	w := e.change(e.full, e.place, e.openUse(e.place), "", newBookOnce(), url.Values{"nichts": {"1"}, "qty_blunt": {"10"}})
	wantCode(t, "fremdes ausbauen", w, 422)
	if !strings.Contains(w.Body.String(), "anderen Abteilung") {
		t.Error("Meldung nennt die Abteilung nicht")
	}
}
