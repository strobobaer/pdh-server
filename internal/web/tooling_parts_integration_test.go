//go:build integration

// Werkzeugarchiv: Kleinteile als Menge über die Oberfläche – Wechsel, Schritte, Zurücknehmen, Einstellungen, Übernahme aus dem Lager.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ToolingPart ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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

func (e *tlParts) partStep(uid, part, step string, f url.Values) *httptest.ResponseRecorder {
	if f.Get("once") == "" {
		f.Set("once", newBookOnce())
	}
	return e.do("POST", toolingPartsURL+"/"+part+"/"+step, uid, f)
}

// answer: Rückmeldung nach dem Absenden (Weiterleitung mit msg oder fehler).
func answer(t *testing.T, what string, w *httptest.ResponseRecorder, ok bool) url.Values {
	t.Helper()
	wantCode(t, what, w, 303)
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); (q.Get("fehler") == "") != ok {
		t.Fatalf("%s: %s", what, w.Header().Get("Location"))
	}
	return u.Query()
}

func (e *tlParts) lastPartEvent() string {
	return e.str(`SELECT id::text FROM tooling_part_events WHERE part_id = $1::uuid AND undone_at IS NULL ORDER BY seq DESC LIMIT 1`, e.partA)
}

func TestToolingPartPagesAndSteps(t *testing.T) {
	e := newTLParts(t)
	url1 := toolingPartsURL + "/" + e.partA
	list := e.get(e.full, toolingPartsURL)
	wantBody(t, "Liste", list, []string{"Messer-A", url1}, []string{"Messer-B"})
	wantBody(t, "Filter", e.get(e.full, toolingPartsURL+"?zustand=stumpf"), nil, []string{url1 + `"`})
	w := e.do("GET", toolingPartsURL+"?export=csv", e.full, nil)
	wantCode(t, "CSV", w, 200)
	wantBody(t, "CSV", w.Body.String(), []string{"Messer-A", "50"}, []string{"Messer-B"})
	wantCode(t, "fremdes Teil", e.do("GET", toolingPartsURL+"/"+e.partB, e.full, nil), 403)

	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "20"), 303)
	use := e.openUse(e.place)
	wantBody(t, "Einsätze", e.get(e.full, url1+"?tab=uses"), []string{"Messerkopf"}, nil)
	wantCode(t, "Ausbau", e.change(e.full, e.place, use, "", newBookOnce(), url.Values{"nichts": {"1"}, "qty_blunt": {"20"}}), 303)
	e.stock("Ausbau", "30", "0", "20", "0")

	wantBody(t, "Formular", e.get(e.full, url1+"?aktion=versenden"), []string{`action="` + url1 + `/versenden"`, `value="` + e.blunt + `"`}, []string{`value="` + e.sharp + `"`})
	wantBody(t, "ohne Lagerrecht", e.get(e.noStock, url1+"?aktion=versenden"), nil, []string{`value="` + e.blunt + `"`})
	send := url.Values{"von": {e.blunt}, "qty": {"15"}, "once": {newBookOnce()}}
	answer(t, "ohne Lager buchen", e.partStep(e.noStock, e.partA, "versenden", url.Values{"von": {e.blunt}, "qty": {"15"}}), false)
	wantCode(t, "fremde Person", e.partStep(e.foreignUser, e.partA, "versenden", url.Values{"von": {e.blunt}, "qty": {"15"}}), 403)
	if q := answer(t, "zu viel", e.partStep(e.full, e.partA, "versenden", url.Values{"von": {e.blunt}, "qty": {"21"}}), false); q.Get("feld") != "qty" || q.Get("aktion") != "versenden" {
		t.Errorf("zu viel: %v", q)
	}
	answer(t, "versenden", e.partStep(e.full, e.partA, "versenden", send), true)
	answer(t, "versenden doppelt", e.partStep(e.full, e.partA, "versenden", send), true)
	e.stock("versendet", "30", "0", "5", "15")
	if q := answer(t, "scharf an stumpfen Ort", e.partStep(e.full, e.partA, "geschaerft", url.Values{"von": {e.away}, "qty": {"10"}, "storage_node_id": {e.blunt}}), false); q.Get("feld") != "storage_node_id" {
		t.Errorf("Zielort: %v", q)
	}
	answer(t, "geschärft", e.partStep(e.full, e.partA, "geschaerft", url.Values{"von": {e.away}, "qty": {"10"}, "storage_node_id": {e.sharp}, "cost": {"12,50"}}), true)
	e.stock("geschärft", "40", "0", "5", "5")
	back := e.lastPartEvent()
	answer(t, "ungeschärft", e.partStep(e.full, e.partA, "stumpf", url.Values{"von": {e.away}, "qty": {"5"}}), true)
	e.stock("ungeschärft", "40", "0", "10", "0")
	wantBody(t, "Kosten", e.get(e.full, url1), []string{"12,50"}, nil)

	reason := e.str(`SELECT id::text FROM tooling_reasons WHERE use = 'retire' AND active ORDER BY name LIMIT 1`)
	answer(t, "ohne Grund", e.partStep(e.full, e.partA, "ausmustern", url.Values{"von": {e.blunt}, "qty": {"2"}}), false)
	answer(t, "ausmustern", e.partStep(e.full, e.partA, "ausmustern", url.Values{"von": {e.blunt}, "qty": {"2"}, "reason_id": {reason}, "infrastructure_id": {e.infra}}), true)
	e.stock("ausgemustert", "40", "0", "8", "0")
	gone := e.lastPartEvent()

	// Zurücknehmen: Ausmusterung nur mit tooling.admin, sonst mit Grund
	answer(t, "Ausmusterung zurück", e.partStep(e.full, e.partA, "zurueck", url.Values{"event": {gone}, "note": {"vertippt"}}), false)
	admin := e.newFrameUser("ktadmin", "tooling.view@"+e.dA, "tooling.admin@"+e.dA, "tooling.sharpen@"+e.dA, "inventory.view@"+e.dA, "inventory.book@"+e.dA, "infrastructure.view@"+e.dA)
	wantBody(t, "Verlauf", e.get(admin, url1+"?aktion=zurueck&schritt="+gone), []string{`name="event" value="` + gone + `"`}, nil)
	answer(t, "Ausmusterung zurück", e.partStep(admin, e.partA, "zurueck", url.Values{"event": {gone}, "note": {"vertippt"}}), true)
	e.stock("zurückgenommen", "40", "0", "10", "0")
	answer(t, "Lagerrecht beim Zurücknehmen", e.partStep(e.noStock, e.partA, "zurueck", url.Values{"event": {back}, "note": {"x"}}), false)
	answer(t, "fremder Schritt", e.partStep(e.full, e.partA, "zurueck", url.Values{"event": {newBookOnce()}, "note": {"x"}}), false)
	wantBody(t, "durchgestrichen", e.get(e.full, url1+"?tab=history"), []string{"tl-undone", "vertippt"}, nil)
	e.stock("unverändert", "40", "0", "10", "0")
	wantBody(t, "Schärfen", e.get(e.full, toolingSharpenURL), []string{url1}, []string{"Messer-B"})
}

func TestToolingPartStammAndWidget(t *testing.T) {
	e := newTLParts(t)
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "20"), 303)
	page := func(uid, pattern, path string, fn http.HandlerFunc) string {
		w := e.serve(pattern, fn, e.req("GET", path, uid, nil))
		wantCode(t, path, w, 200)
		return w.Body.String()
	}
	url1 := toolingPartsURL + "/" + e.partA
	wantBody(t, "Ersatzteil", page(e.full, "/inventory/{id}", "/inventory/"+e.partA, e.h.PartDetailPage), []string{"Werkzeugarchiv", url1}, nil)
	wantBody(t, "Lagerort", page(e.full, "/storage/{id}", "/storage/"+e.inUse, e.h.StorageDetailPage), []string{url1, "20 Stk"}, nil)
	wantBody(t, "Anlage", e.get(e.full, "/infrastructure/"+e.infra+"/werkzeuge"), []string{url1, "20 Stk"}, nil)
	stat := func(uid string) statData {
		v, err := loadStatToolingParts(e.h, e.req("GET", "/", uid, nil).Context(), uid, WidgetInstance{}, nil)
		e.must(err)
		return v.(statData)
	}
	if s := stat(e.full); !strings.Contains(s.Sub, "1 Teil im Einsatz") {
		t.Errorf("Widget: %+v", s)
	}
	if s := stat(e.foreignUser); !strings.Contains(s.Sub, "0 Teile im Einsatz") {
		t.Errorf("Widget fremd: %+v", s)
	}
	find := func(uid string) (out string) {
		for _, i := range e.h.paletteTooling(e.req("GET", "/", uid, nil), "Messer-A", "de") {
			out += i.Href + " "
		}
		return out
	}
	if !strings.Contains(find(e.full), url1) || strings.Contains(find(e.foreignUser), url1) {
		t.Errorf("Strg+K: %q, fremd %q", find(e.full), find(e.foreignUser))
	}
}

func TestToolingPartSettings(t *testing.T) {
	e := newTLParts(t)
	all := e.newFrameUser("ktall", "tooling.view", "tooling.edit", "inventory.view")
	free := e.shelf("KT frei ", e.dB)
	t.Cleanup(func() { // vor dem Löschen der Lagerorte
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_stock_roles WHERE storage_node_id = $1::uuid`, free)
	})
	add := url.Values{"department_id": {e.dB}, "role": {"blunt"}, "storage_node_id": {free}}
	wantCode(t, "nur mit Recht überall", e.do("POST", "/werkzeuge/lagerorte", e.full, add), 403)
	answer(t, "festlegen", e.do("POST", "/werkzeuge/lagerorte", all, add), true)
	answer(t, "Ort doppelt", e.do("POST", "/werkzeuge/lagerorte", all, url.Values{"department_id": {e.dB}, "role": {"away"}, "storage_node_id": {free}}), false)
	wantBody(t, "Einstellungen", e.get(all, "/werkzeuge/einstellungen"), []string{"KT frei ", `name="tracking"`}, nil)
	role := e.str(`SELECT id::text FROM tooling_stock_roles WHERE storage_node_id = $1::uuid`, free)
	answer(t, "Ort mit Bestand als Einsatz", e.do("POST", "/werkzeuge/lagerorte", all, url.Values{"department_id": {e.dB}, "role": {"in_use"}, "storage_node_id": {e.foreign}}), false)
	answer(t, "entfernen", e.do("POST", "/werkzeuge/lagerorte/"+role+"/delete", all, url.Values{}), true)
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "5"), 303)
	busy := e.str(`SELECT id::text FROM tooling_stock_roles WHERE storage_node_id = $1::uuid`, e.inUse)
	answer(t, "belegt ändern", e.do("POST", "/werkzeuge/lagerorte/"+busy, all, url.Values{"storage_node_id": {free}}), false)
	answer(t, "belegt entfernen", e.do("POST", "/werkzeuge/lagerorte/"+busy+"/delete", all, url.Values{}), false)
	name := e.str(`SELECT name FROM tooling_kinds WHERE id = $1::uuid`, e.kind)
	answer(t, "Führung mit eingebauten Teilen", e.do("POST", "/werkzeuge/arten/"+e.kind, all, url.Values{"name": {name}, "sharpenable": {"1"}, "active": {"1"}, "tracking": {"single"}}), false)

	// Aufnehmen und herausnehmen
	e.exec(`DELETE FROM tooling_parts WHERE part_id = $1::uuid`, e.partB)
	put := url.Values{"part_id": {e.partB}, "kind_id": {e.kind}}
	wantCode(t, "fremdes aufnehmen", e.do("POST", toolingPartsURL, e.full, put), 422)
	wantCode(t, "ohne Art", e.do("POST", toolingPartsURL, all, url.Values{"part_id": {e.partB}}), 422)
	answer(t, "aufnehmen", e.do("POST", toolingPartsURL, all, put), true)
	answer(t, "herausnehmen", e.do("POST", toolingPartsURL+"/"+e.partB+"/art", all, url.Values{}), true)
	answer(t, "eingebautes herausnehmen", e.do("POST", toolingPartsURL+"/"+e.partA+"/art", all, url.Values{}), false)
	wantCode(t, "Suche", e.do("GET", toolingPartsURL+"/suche?q=Messer-A", all, nil), 200)
	wantBody(t, "Suche fremd", e.do("GET", toolingPartsURL+"/suche?q=Messer-", e.full, nil).Body.String(), []string{"Messer-A"}, []string{"Messer-B"})
}

func TestToolingPartTakeWeb(t *testing.T) {
	e := newTLParts(t)
	page := e.get(e.full, "/werkzeuge/neu?teil="+e.partA)
	wantBody(t, "Vorschlag", page, []string{`value="Messer-A`, `name="aus_lager"`, `value="` + e.sharp + `" selected`}, nil)
	wantBody(t, "fremdes Teil", e.get(e.full, "/werkzeuge/neu?teil="+e.partB), nil, []string{"Messer-B", `name="aus_lager"`})
	form := func(part, node string) url.Values {
		return url.Values{"once": {newBookOnce()}, "name": {"Einzelmesser"}, "kind_id": {e.kind}, "storage_node_id": {e.sharp}, "teil": {part}, "aus_lager": {node}}
	}
	wantCode(t, "ohne Lagerort", e.do("POST", toolingURL, e.full, form(e.partA, "")), 422)
	wantCode(t, "ohne Lagerrecht", e.do("POST", toolingURL, e.noStock, form(e.partA, e.sharp)), 422)
	wantCode(t, "fremdes Teil", e.do("POST", toolingURL, e.full, form(e.partB, e.foreign)), 422)
	e.stock("nichts gebucht", "50", "0", "0", "0")
	f := form(e.partA, e.sharp)
	w := e.do("POST", toolingURL, e.full, f)
	answer(t, "Übernahme", w, true)
	wantCode(t, "doppelt", e.do("POST", toolingURL, e.full, f), 303)
	e.stock("Übernahme", "49", "0", "0", "0")
	item := e.str(`SELECT id::text FROM tooling_items WHERE part_id = $1::uuid`, e.partA)
	wantBody(t, "Akte", e.get(e.full, toolingURL+"/"+item), []string{"/inventory/" + e.partA}, nil)
	wantBody(t, "Kleinteil", e.get(e.full, toolingPartsURL+"/"+e.partA), []string{toolingURL + "/" + item}, nil)
	admin := e.newFrameUser("ktdel", "tooling.view@"+e.dA, "tooling.admin@"+e.dA, "inventory.view@"+e.dA)
	answer(t, "löschen ohne Lagerrecht", e.do("POST", toolingURL+"/"+item+"/delete", admin, url.Values{}), false)
	e.grant(admin, "inventory.book", e.dA, true)
	e.warm()
	answer(t, "löschen", e.do("POST", toolingURL+"/"+item+"/delete", admin, url.Values{}), true)
	e.stock("gelöscht", "50", "0", "0", "0")
}

// Einzelwerkzeug raus, Kleinteile rein: Der Lagerort des ausgebauten Werkzeugs wird trotzdem geprüft.
func TestToolingPartSwapFromToolNodeRight(t *testing.T) {
	e := newTLParts(t)
	item := e.tool("KT-Band ", e.dA, e.sharp)
	e.warm()
	wantCode(t, "Einbau", e.change(e.full, e.place, "", item, newBookOnce(), nil), 303)
	swap := func(node string) *httptest.ResponseRecorder {
		return e.change(e.full, e.place, e.openUse(e.place), e.pick(e.partA, e.sharp), newBookOnce(), url.Values{"in_qty": {"5"}, "storage_node_id": {node}})
	}
	w := swap(e.foreign)
	wantCode(t, "fremder Lagerort", w, 422)
	if !strings.Contains(w.Body.String(), "Für diesen Lagerort fehlt dir das Recht.") {
		t.Error("Meldung fehlt")
	}
	e.stock("nichts gebucht", "50", "0", "0", "0")
	wantCode(t, "eigener Lagerort", swap(e.sharp), 303)
	e.stock("Wechsel", "45", "5", "0", "0")
}

// Zurücknehmen verlangt an jedem Lagerort dasselbe Werkzeugrecht wie der Schritt selbst.
func TestToolingPartUndoNodeRight(t *testing.T) {
	e := newTLParts(t)
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "10"), 303)
	wantCode(t, "Ausbau", e.change(e.full, e.place, e.openUse(e.place), "", newBookOnce(), url.Values{"nichts": {"1"}, "qty_blunt": {"10"}}), 303)
	answer(t, "versenden", e.partStep(e.full, e.partA, "versenden", url.Values{"von": {e.blunt}, "qty": {"4"}}), true)
	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = $1::uuid`, e.away, e.dB)
	some := e.newFrameUser("ktteil", "tooling.view", "inventory.view", "inventory.book", "tooling.sharpen@"+e.dA)
	undo := func(uid string) url.Values { return url.Values{"event": {e.lastPartEvent()}, "note": {"vertippt"}} }
	answer(t, "ohne Schärfrecht am Zielort", e.partStep(some, e.partA, "zurueck", undo(some)), false)
	e.stock("nichts zurück", "40", "0", "6", "4")
	all := e.newFrameUser("ktalle", "tooling.view", "inventory.view", "inventory.book", "tooling.sharpen")
	answer(t, "mit Recht", e.partStep(all, e.partA, "zurueck", undo(all)), true)
	e.stock("zurück", "40", "0", "10", "0")
}

// Schärfen abschalten wartet auf einen laufenden Ausbau und sieht dessen stumpfe Teile.
func TestToolingPartKindOffWhileUnmount(t *testing.T) {
	e := newTLParts(t)
	all := e.newFrameUser("ktartall", "tooling.view", "tooling.edit", "inventory.view")
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "5"), 303)
	use := e.openUse(e.place)
	in := tooling.ChangeInput{PlaceID: e.place, ExpectUse: use, Stamp: e.stamp(use), OutBlunt: 5, At: time.Now(), By: e.full}
	name := e.str(`SELECT name FROM tooling_kinds WHERE id = $1::uuid`, e.kind)
	var w *httptest.ResponseRecorder
	e.whileHeldTx(func() {
		w = e.do("POST", "/werkzeuge/arten/"+e.kind, all, url.Values{"name": {name}, "active": {"1"}})
	}, func(tx pgx.Tx) error {
		if err := tooling.LockStockFirst(e.ctx, tx); err != nil {
			return err
		}
		if err := tooling.ResolveParts(e.ctx, tx, &in); err != nil {
			return err
		}
		_, err := tooling.Change(e.ctx, tx, in)
		return err
	})
	answer(t, "Schärfen abschalten", w, false)
	if e.str(`SELECT sharpenable::text FROM tooling_kinds WHERE id = $1::uuid`, e.kind) != "true" {
		t.Error("Schärfen ist aus, obwohl stumpfe Teile da sind")
	}
	e.stock("Ausbau", "45", "0", "5", "0")
}

// Mengen haben höchstens drei Nachkommastellen; für unbenutzte Teile stehen nur Lagerorte für scharfe zur Wahl.
func TestToolingPartQtyDecimalsAndStorages(t *testing.T) {
	e := newTLParts(t)
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "24"), 303)
	w := e.change(e.full, e.place, e.openUse(e.place), "", newBookOnce(), url.Values{"nichts": {"1"}, "qty_blunt": {"23,6665"}, "qty_back": {"0,3335"}, "storage_node_id": {e.sharp}})
	wantCode(t, "vier Nachkommastellen", w, 422)
	wantBody(t, "Meldung", w.Body.String(), []string{"höchstens drei Nachkommastellen"}, nil)
	page := e.get(e.full, "/werkzeuge/wechsel?stelle="+e.place)
	i := strings.Index(page, `name="storage_node_id"`)
	if i < 0 {
		t.Fatal("Auswahl fehlt")
	}
	list := page[i : i+strings.Index(page[i:], "</select>")]
	if !strings.Contains(list, e.sharp) {
		t.Error("scharf fehlt")
	}
	for _, n := range []string{e.inUse, e.blunt, e.away} {
		if strings.Contains(list, n) {
			t.Errorf("Lagerort mit Aufgabe %s steht zur Wahl", n)
		}
	}
}
