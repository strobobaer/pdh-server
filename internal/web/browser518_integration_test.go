//go:build integration

// Funde der Browserprüfung 0.82.518.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Browser518 ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
)

// selectOf: Inhalt der ersten Auswahl name nach from.
func selectOf(t *testing.T, page, from, name string) string {
	t.Helper()
	i := strings.Index(page, from)
	if i < 0 {
		t.Fatalf("%q fehlt", from)
	}
	page = page[i:]
	if i = strings.Index(page, `<select name="`+name+`"`); i < 0 {
		t.Fatalf("Auswahl %s fehlt", name)
	}
	page = page[i:]
	return page[:strings.Index(page, "</select>")]
}

func TestBrowser518KindSettings(t *testing.T) {
	e := newTLParts(t)
	all := e.newFrameUser("b518all", "tooling.view", "tooling.edit")
	name := e.str(`SELECT name FROM tooling_kinds WHERE id = $1::uuid`, e.kind)

	// Ablehnung nennt das Feld, das Formular bleibt samt Eingaben stehen (data-refuse-stay)
	page := e.get(all, toolingSettingsURL)
	for _, action := range []string{"/werkzeuge/arten", "/werkzeuge/arten/" + e.kind, "/werkzeuge/einheiten", "/werkzeuge/gruende"} {
		if !regexp.MustCompile(`<form method="post" action="` + action + `"[^>]*data-refuse-stay`).MatchString(page) {
			t.Errorf("%s: Formular ohne data-refuse-stay", action)
		}
	}
	unit := e.unit()
	for _, c := range []struct{ field, value string }{{"ready_min", ""}, {"warn_percent", "0"}, {"auto_order_from", "abc"}, {"every_days", "x"}, {"every_" + unit, "abc"},
		{"max_sharpenings", "x"}, {"min_size", "x"}, {"sort", "x"}, {"name", " "}} {
		f := url.Values{"name": {"B518 neu " + e.sfx}, "sharpenable": {"1"}, "tracking": {"quantity"}, "ready_warn": {"1"}, "ready_min": {"5"}, "einheiten": {"1"}, "unit": {unit}, "unit_main": {unit}}
		f.Set(c.field, c.value)
		if q := answer(t, c.field, e.do("POST", "/werkzeuge/arten", all, f), false); q.Get("feld") != c.field {
			t.Errorf("%s: feld=%q (%s)", c.field, q.Get("feld"), q.Get("fehler"))
		}
	}

	// Führung in der Zeile der Art, Einzahl
	line := func() string {
		page := e.get(all, toolingSettingsURL)
		i := strings.Index(page, "<b>"+name+"</b>")
		page = page[i+len(name)+7:]
		return page[:strings.Index(page, "</summary>")]
	}
	id := e.tool("B518 eins ", e.dA, e.sharp)
	wantBody(t, "beides", line(), []string{"1 Werkzeug ", "auch als Menge"}, []string{"1 Werkzeuge"})
	e.exec(`DELETE FROM tooling_items WHERE id = $1::uuid`, id)
	e.exec(`UPDATE tooling_kinds SET tracking = 'quantity' WHERE id = $1::uuid`, e.kind)
	wantBody(t, "nur Menge", line(), []string{"nur als Menge"}, []string{"auch als Menge", "Werkzeug"})
}

func TestBrowser518PartPage(t *testing.T) {
	e := newTLParts(t)
	base := toolingPartsURL + "/" + e.partA
	page := e.get(e.full, base)
	for _, action := range []string{"/bereit", "/art"} {
		if !regexp.MustCompile(`<form method="post" action="` + base + action + `"[^>]*data-refuse-stay`).MatchString(page) {
			t.Errorf("%s: Formular ohne data-refuse-stay", action)
		}
	}
	if n := len(regexp.MustCompile(`<div class="card lb-noprint"><div class="card-title"><span>(Warnung|Werkzeugart)`).FindAllString(page, -1)); n != 2 {
		t.Errorf("nur %d von 2 Bedienkarten bleiben vom Papier weg", n)
	}

	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "2"), 303)
	q := answer(t, "aus dem Archiv nehmen", e.do("POST", base+"/art", e.full, url.Values{"kind_id": {""}}), false)
	if s := q.Get("fehler"); !strings.Contains(s, "aus dem Werkzeugarchiv nehmen") || strings.Contains(s, "Die Art lässt sich") {
		t.Errorf("Meldung beim Herausnehmen: %s", s)
	}
}

func TestBrowser518Pieces(t *testing.T) {
	e := newTLParts(t)
	page := e.get(e.full, "/werkzeuge/wechsel?stelle="+e.place)
	wantBody(t, "Bestand und Einheit für „Weiter“", page, []string{`data-tl-have="50"`, `data-tl-whole`, `data-tl-of="Stk"`}, nil)

	half := e.mount(e.full, newBookOnce(), "1,5")
	wantCode(t, "1,5 Stück", half, 422)
	wantBody(t, "1,5 Stück", half.Body.String(), []string{"ganze Zahl", `data-field="in_qty"`}, nil)
	bad := e.mount(e.full, newBookOnce(), "abc").Body.String()
	wantBody(t, "keine Zahl", bad, []string{"„Wie viele werden eingebaut?“ ist keine gültige Zahl"}, []string{"„Stückzahl“"})
	e.stock("nichts gebucht", "50", "0", "0", "0")

	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "24"), 303)
	w := e.change(e.full, e.place, e.openUse(e.place), "", newBookOnce(), url.Values{"nichts": {"1"}, "qty_blunt": {"23,5"}, "qty_back": {"0,5"}, "storage_node_id": {e.sharp}})
	wantCode(t, "halbe Stücke beim Ausbau", w, 422)
	wantBody(t, "halbe Stücke beim Ausbau", w.Body.String(), []string{"ganze Zahl", `data-field="qty_blunt"`}, nil)
	wantCode(t, "Ausbau", e.change(e.full, e.place, e.openUse(e.place), "", newBookOnce(), url.Values{"nichts": {"1"}, "qty_blunt": {"24"}}), 303)
	if q := answer(t, "halbes Stück versenden", e.partStep(e.full, e.partA, "versenden", url.Values{"von": {e.blunt}, "qty": {"1,5"}}), false); q.Get("feld") != "qty" || !strings.Contains(q.Get("fehler"), "ganze Zahl") {
		t.Errorf("versenden: %v", q)
	}

	// Ein krummer Altbestand lässt sich als Ganzes weiterbuchen, Meterware bleibt teilbar
	e.exec(`UPDATE spare_part_stock SET qty = 1.5 WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, e.partA, e.blunt)
	answer(t, "Altbestand", e.partStep(e.full, e.partA, "versenden", url.Values{"von": {e.blunt}, "qty": {"1,5"}}), true)
	e.exec(`UPDATE spare_parts SET unit = 'm' WHERE id = $1::uuid`, e.partA)
	wantBody(t, "Meterware", e.get(e.full, "/werkzeuge/wechsel?stelle="+e.place), []string{`data-tl-of="m"`}, []string{"data-tl-whole"})
	wantCode(t, "Meterware", e.mount(e.full, newBookOnce(), "1,5"), 303)
}

func TestBrowser518Choices(t *testing.T) {
	e := newTLParts(t)
	// Arten, die nur als Menge geführt werden, gibt es für Einzelwerkzeuge nicht
	only := e.id(`INSERT INTO tooling_kinds (name, tracking) VALUES ('B518 Menge ' || $1, 'quantity') RETURNING id::text`, e.sfx)
	t.Cleanup(func() { e.exec(`DELETE FROM tooling_kinds WHERE id = $1::uuid`, only) })
	id := e.tool("B518 Band ", e.dA, e.sharp)
	pages := []string{"/werkzeuge/neu", "/werkzeuge/reihe", "/werkzeuge/" + id + "?tab=master"}
	for _, path := range pages {
		page := e.get(e.full, path)
		if list := selectOf(t, page, `name="name"`, "kind_id"); strings.Contains(list, only) || !strings.Contains(list, e.kind) {
			t.Errorf("%s: falsche Arten zur Wahl", path)
		}
		// „im Einsatz“ ist für Kleinteile: kein Lagerort eines Einzelwerkzeugs
		if list := selectOf(t, page, `name="name"`, "storage_node_id"); strings.Contains(list, e.inUse) || !strings.Contains(list, e.sharp) {
			t.Errorf("%s: falsche Lagerorte zur Wahl", path)
		}
	}
	if list := selectOf(t, e.get(e.full, pages[2]), `name="name"`, "storage_node_id"); strings.Contains(list, e.blunt) || strings.Contains(list, e.away) {
		t.Error("scharfes Werkzeug: Orte für stumpfe Teile zur Wahl")
	}
	edit := func(kind, node string) url.Values {
		return url.Values{"name": {"B518 Band"}, "kind_id": {kind}, "storage_node_id": {node}, "department_id": {e.dA}, "start_sharpenings": {"0"}}
	}
	for what, node := range map[string]string{"im Einsatz": e.inUse, "stumpf": e.blunt} {
		w := e.do("POST", "/werkzeuge/"+id+"/edit", e.full, edit(e.kind, node))
		wantCode(t, what, w, 422)
		wantBody(t, what, w.Body.String(), []string{`data-field="storage_node_id"`}, nil)
	}
	w := e.do("POST", "/werkzeuge/"+id+"/edit", e.full, edit(only, e.sharp))
	wantCode(t, "Art nur Menge", w, 422)
	wantBody(t, "Art nur Menge", w.Body.String(), []string{`data-field="kind_id"`, "nur als Menge"}, nil)
	f := edit(e.kind, e.inUse)
	f.Set("once", newBookOnce())
	wantCode(t, "anlegen", e.do("POST", "/werkzeuge", e.full, f), 422)

	// Ein Altbestand mit so einem Lagerort bleibt bearbeitbar und zeigt ihn an
	e.exec(`UPDATE tooling_items SET storage_node_id = $2::uuid WHERE id = $1::uuid`, id, e.inUse)
	if !strings.Contains(selectOf(t, e.get(e.full, pages[2]), `name="name"`, "storage_node_id"), `value="`+e.inUse+`" selected`) {
		t.Error("gespeicherter Lagerort fehlt in der Auswahl")
	}
	wantCode(t, "Altbestand", e.do("POST", "/werkzeuge/"+id+"/edit", e.full, edit(e.kind, e.inUse)), 303)
	e.exec(`UPDATE tooling_items SET storage_node_id = $2::uuid, status = 'waiting' WHERE id = $1::uuid`, id, e.blunt)
	if list := selectOf(t, e.get(e.full, "/werkzeuge/"+id+"?aktion=geschaerft"), `/geschaerft"`, "storage_node_id"); strings.Contains(list, e.inUse) || strings.Contains(list, e.blunt) || !strings.Contains(list, e.sharp) {
		t.Error("geschärft zurück: falsche Lagerorte zur Wahl")
	}
	e.step(e.full, id, "geschaerft", url.Values{"storage_node_id": {e.inUse}})
	if s := e.status(id); s != "waiting" {
		t.Errorf("an „im Einsatz“ geschärft zurück: %s", s)
	}
	// Ohne Wahl bliebe es am bisherigen Ort – der ist für stumpfe Teile
	answer(t, "scharf am Ort für stumpfe", e.step(e.full, id, "geschaerft", nil), false)
	if s := e.status(id); s != "waiting" {
		t.Errorf("am stumpfen Lagerort geschärft zurück: %s", s)
	}
	e.step(e.full, id, "geschaerft", url.Values{"storage_node_id": {e.sharp}})
	if s := e.status(id); s != "stock" {
		t.Errorf("geschärft zurück: %s", s)
	}
}

func TestBrowser518Terminal(t *testing.T) {
	v := newVgEnv(t, false)
	e := v.e
	v.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	single := e.id(`INSERT INTO tooling_kinds (name) VALUES ('B518 Band ' || $1) RETURNING id::text`, e.sfx)
	small := e.id(`INSERT INTO tooling_kinds (name, tracking) VALUES ('B518 Messer ' || $1, 'quantity') RETURNING id::text`, e.sfx)
	place := func(name, kind string) string {
		return e.id(`INSERT INTO tooling_places (infrastructure_id, name, kind_id) VALUES ($1::uuid, $2 || $3::text, $4::uuid) RETURNING id::text`, v.plant, name, e.sfx, kind)
	}
	band, knife := place("Bandstelle ", single), place("Messerkopf ", small)
	t.Cleanup(func() {
		for _, k := range []string{single, small} {
			e.exec(`DELETE FROM tooling_places WHERE kind_id = $1::uuid`, k)
			e.exec(`DELETE FROM tooling_kinds WHERE id = $1::uuid`, k)
		}
	})
	card := v.vgCard()
	_, err := v.h.setTerminalFunctionsDetail(e.ctx, v.term, map[string]bool{"werkzeug": true})
	e.must(err)
	v.pdhEnv.card(card)
	for _, p := range []string{"tooling.view", "tooling.change", "infrastructure.view"} {
		e.grant(card, p, v.dept, true)
	}
	e.warm()
	get := func() string { return v.do("GET", terminalToolURL, nil, v.devCookie).Body.String() }
	captureText(t, "eine Stelle und Kleinteile", get(), []string{"Wo wird gewechselt?", "stelle=" + band, "Messerkopf ", "am PC wechseln"}, []string{"data-tl-wizard", "stelle=" + knife})
	e.exec(`DELETE FROM tooling_places WHERE id = $1::uuid`, band)
	captureText(t, "nur Kleinteile", get(), []string{"Messerkopf ", "am PC wechseln"}, []string{"keine passende Einsatzstelle"})
	e.exec(`DELETE FROM tooling_places WHERE id = $1::uuid`, knife)
	place("Bandstelle ", single)
	captureText(t, "nur eine Stelle", get(), []string{"data-tl-wizard"}, nil)
}

// Nicht eingerichteter Tresor: eine lesbare Seite im Rahmen – aber nur, wer die Seite auch sonst öffnen dürfte, erfährt davon.
func TestBrowser518VaultOff(t *testing.T) {
	e := newTLEnv(t)
	may, none := e.newFrameUser("b518tresor", permVaultUse, permVaultView), e.newFrameUser("b518ohne")
	const text = "Der Kennwort-Tresor ist auf diesem Server nicht eingerichtet"
	for path, page := range map[string]http.HandlerFunc{"/kennwoerter": e.h.VaultOwnPage, vaultAdminURL: e.h.VaultPeoplePage} {
		open := func(uid string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			page(w, e.req("GET", path, uid, nil))
			return w
		}
		w := open(may)
		wantCode(t, path, w, http.StatusNotFound)
		wantBody(t, path, w.Body.String(), []string{text, "</html>"}, []string{"404 page not found", "client_secret", "/kennwoerter/aufklaerung"})
		w = open(none)
		wantCode(t, path+" ohne Recht", w, http.StatusForbidden)
		wantBody(t, path+" ohne Recht", w.Body.String(), nil, []string{text})
	}
}
