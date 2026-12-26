//go:build integration

package web

import (
	"context"
	"net/http"
	"pdh/pkg/testdb"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
)

// consumeAs: wie e.as, aber mit dem Weg zum Verbrauchen.
func (e *matEnv) consumeAs(uid, kind, ref, id string) (int, string) {
	e.t.Helper()
	rt := chi.NewRouter()
	rt.With(e.h.authMiddleware).Post("/reservations/{kind}/{ref}/{id}/consume", e.h.ReservationConsumeWeb)
	w := matSend(e.h.PermissionGateMiddleware(rt), "", "POST", "/reservations/"+kind+"/"+ref+"/"+id+"/consume", nil, e.cookie(uid))
	return w.Code, w.Body.String()
}

// W2: Verbrauchen an einem Vorgang folgt der Regel „Material am Vorgang“ wie Reservieren und Zurückbuchen:
// Abteilung oder Beteiligung, nie Betrachter, nur offene Vorgänge, nur aus Orten der Auswahl.
func TestReservationConsumeRights(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	plantB := e.plant("RC-B ", e.dB)
	node, nodeB := e.node("RC-Ort ", "lagerort", "", ""), e.node("RC-Fremd ", "lagerort", "", e.dB)
	p := e.part("RC-Teil ", "")
	e.stock(p, node, 100)
	e.stock(p, nodeB, 100)
	tech := e.person("rctech")
	viewer := e.user("rcview", "viewer", false)
	var edit []string
	for _, k := range matKinds {
		edit = append(edit, completionKinds[k.typ].EditPerm)
		e.grant(viewer, completionKinds[k.typ].EditPerm, "", true)
	}
	var onlyA []string
	for _, p := range edit {
		onlyA = append(onlyA, p+"@"+e.dA)
	}
	who := e.person("rcper", onlyA...)
	e.warm()
	for _, k := range matKinds {
		foreign, mine := e.record(k, plantB, e.admin), e.record(k, "", tech)
		for name, c := range map[string]struct {
			uid, ref, node string
			code           int
			text           string
		}{
			"Recht nur in A, Vorgang in B": {who, foreign, node, http.StatusForbidden, materialNoPerm},
			"Betrachter":                   {viewer, foreign, node, http.StatusForbidden, materialNoPerm},
			"beteiligt, fremder Lagerort":  {tech, mine, nodeB, http.StatusForbidden, materialNoPlace},
		} {
			id := e.rawReservation(k, c.ref, p, c.node)
			before := e.pendingCount(k, c.ref)
			code, body := e.consumeAs(c.uid, k.inv, c.ref, id)
			if code != c.code || !strings.Contains(body, c.text) || e.pendingCount(k, c.ref) != before {
				t.Errorf("%s, %s: HTTP %d %s, erwartet %d %q", k.typ, name, code, body, c.code, c.text)
			}
		}
		id := e.rawReservation(k, mine, p, node)
		before := e.pendingCount(k, mine)
		if code, body := e.consumeAs(tech, k.inv, mine, id); code != http.StatusOK || e.pendingCount(k, mine) != before-1 {
			t.Errorf("%s, beteiligt: HTTP %d %s", k.typ, code, body)
		}
		if code, body := e.consumeAs(tech, k.inv, mine, id); code != http.StatusBadRequest || !strings.Contains(strings.ToLower(body), "reservierung nicht gefunden") {
			t.Errorf("%s, schon verbraucht: HTTP %d %s", k.typ, code, body)
		}
		// erledigt: eine Entnahme geht dort nicht mehr (Zurückbuchen schon)
		e.exec(`UPDATE `+k.table+` SET status = $2 WHERE id = $1::uuid`, mine, k.closed)
		if code, body := e.consumeAs(tech, k.inv, mine, e.rawReservation(k, mine, p, node)); code != http.StatusConflict || !strings.Contains(body, matTextClosed) {
			t.Errorf("%s, erledigt: HTTP %d %s", k.typ, code, body)
		}
	}
}

// K7: Auf der Teileseite steht „Zurückbuchen“ je Reservierung nur, wo die Person auch an den Lagerort darf –
// am Vorgang nach der Regel der Auswahl, an der Anlage mit dem Recht zum Buchen am Ort.
func TestPartReservationButtonsPerPlace(t *testing.T) {
	e := newMatEnv(t)
	plantA := e.plant("RP-A ", e.dA)
	free, nodeA, nodeB := e.node("RP-Frei ", "lagerort", "", ""), e.node("RP-A ", "lagerort", "", e.dA), e.node("RP-B ", "lagerort", "", e.dB)
	p := e.part("RP-Teil ", "")
	for _, n := range []string{free, nodeA, nodeB} {
		e.stock(p, n, 100)
	}
	who := e.person("rpper", "inventory.view", "inventory.book@"+e.dA)
	e.warm()
	want := map[string]bool{}
	for _, k := range matKinds {
		ref := e.record(k, "", who)
		for n, ok := range map[string]bool{free: true, nodeA: true, nodeB: false} {
			want[e.rawReservation(k, ref, p, n)] = ok
		}
	}
	for n, ok := range map[string]bool{free: true, nodeA: true, nodeB: false} {
		e.reserve(plantA, p, n)
		want[e.reserved[len(e.reserved)-1]] = ok
	}
	r := e.req("GET", "/inventory/"+p, who, nil)
	sight, err := e.h.movesRefSightFor(r)
	e.must(err)
	rows := e.h.partReservations(r, sight, p, nil)
	if len(rows) != len(want) {
		t.Fatalf("%d Reservierungen, erwartet %d", len(rows), len(want))
	}
	for _, row := range rows {
		if row.CanReturn != want[row.ID] {
			t.Errorf("%s an %s: Taste %v, erwartet %v", row.Kind, row.RefLabel, row.CanReturn, want[row.ID])
		}
	}
}

// W1: Am Terminal gelten Schalter und Karte auch für Reservierungen an einer Anlage; ohne sie gibt es die
// Tasten auf der Teileseite nicht.
func TestPlantReservationTerminal(t *testing.T) {
	x := newPDHEnv(t)
	e := x.e
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('PRT-'||$1::text, 'Riemen', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('PRT Regal '||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 100)`, part, node)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{part}})
		for _, q := range []string{`UPDATE infrastructure_pending_parts SET reserved = false WHERE part_id = $1::uuid`, `DELETE FROM infrastructure_pending_parts WHERE part_id = $1::uuid`,
			`DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, `DELETE FROM spare_parts WHERE id = $1::uuid`} {
			_, _ = e.pool.Exec(bg, q, part)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_settings WHERE user_id = $1::uuid`, x.term)
	})
	x.h.inv = inventory.NewService(inventory.NewRepository(e.pool))
	var buttons bool
	rt := chi.NewRouter()
	rt.Use(x.h.authMiddleware)
	rt.Post("/reservations/{kind}/{ref}/{id}/return", x.h.ReservationReturnWeb)
	rt.Post("/reservations/{kind}/{ref}/{id}/consume", x.h.ReservationConsumeWeb)
	rt.Get("/part", func(w http.ResponseWriter, r *http.Request) {
		sight, err := x.h.movesRefSightFor(r)
		e.must(err)
		rows := x.h.partReservations(r, sight, part, nil)
		buttons = len(rows) == 1 && rows[0].CanReturn
	})
	e.exec(`INSERT INTO terminal_settings (user_id) VALUES ($1::uuid) ON CONFLICT (user_id) DO NOTHING`, x.term)
	step := func(name string, on, ok bool, text string) {
		t.Helper()
		e.exec(`UPDATE terminal_settings SET fn_material = $2, fn_material_at = now() WHERE user_id = $1::uuid`, x.term, on)
		for _, what := range []string{"return", "consume"} {
			id := e.id(`INSERT INTO infrastructure_pending_parts (infrastructure_id, part_id, storage_node_id, qty, created_by, reserved)
				VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid, true) RETURNING id::text`, x.plant, part, node, x.person)
			matSend(rt, "", "GET", "/part", nil, x.devCookie)
			w := matSend(rt, "", "POST", "/reservations/infrastructure/"+x.plant+"/"+id+"/"+what, nil, x.devCookie)
			if buttons != ok || ok != (w.Code == http.StatusOK) || (!ok && w.Code != http.StatusForbidden) || !strings.Contains(w.Body.String(), text) {
				t.Errorf("%s, %s: HTTP %d %s, Tasten %v – erwartet %v %q", name, what, w.Code, w.Body.String(), buttons, ok, text)
			}
			e.exec(`UPDATE infrastructure_pending_parts SET reserved = false WHERE id = $1::uuid`, id)
			e.exec(`DELETE FROM infrastructure_pending_parts WHERE id = $1::uuid`, id)
		}
	}
	step("Schalter aus", false, false, "nicht freigeschaltet")
	e.must(x.h.saveTerminalVorgaengeModus(e.ctx, x.term, vorgModusNurKarte, x.person))
	step("nur mit Karte, ohne Karte", true, false, "Karte")
	e.must(x.h.cardSessionStart(e.ctx, x.term, x.person))
	step("mit Karte", true, true, `"success":true`)
}
