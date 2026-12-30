//go:build integration

package web

import (
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/inventory"
)

// „Zu wenig einsatzbereit“: je Art eingeschaltet, je Teil änderbar, gezählt werden nur scharfe Teile, gemeldet wird einmal je Unterschreiten.
func TestToolingPartReady(t *testing.T) {
	e := newTLParts(t)
	const badge = `<span class="badge b-red">zu wenig einsatzbereit</span>`
	part := toolingPartsURL + "/" + e.partA
	resp := e.newFrameUser("ktresp", "tooling.view@"+e.dA, "inventory.view@"+e.dA)
	buyer := e.newFrameUser("ktbuyer", "tooling.view@"+e.dA, "inventory.view@"+e.dA)
	blind := e.newFrameUser("ktblind", "tooling.view@"+e.dB, "inventory.view@"+e.dB)
	all := e.newFrameUser("ktreadyall", "tooling.view", "tooling.edit", "inventory.view")
	e.exec(`UPDATE spare_parts SET buyer_id = $2::uuid WHERE id = $1::uuid`, e.partA, buyer)
	run := func() { t.Helper(); e.must(e.h.runToolingReady(e.ctx)) }
	told := func(uid string) int { return strings.Count(e.messages(uid), "Zu wenig einsatzbereit") }
	short := func(what string, want bool) {
		t.Helper()
		in, out := []string{badge}, []string(nil)
		if !want {
			in, out = nil, in
		}
		wantBody(t, what, e.get(e.full, part), in, out)
	}
	kind := func(warn, min string) url.Values {
		t.Helper()
		f := url.Values{"name": {"KT-Art " + e.sfx}, "sharpenable": {"1"}, "tracking": {"both"}, "active": {"1"}, "einheiten": {"1"}, "ready_warn": {warn}, "ready_min": {min}}
		return f
	}
	own := func(v string) {
		t.Helper()
		answer(t, "Teil "+v, e.partStep(e.full, e.partA, "bereit", url.Values{"ready_min": {v}}), true)
	}

	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "40"), 303) // 10 scharf, 40 eingebaut
	short("ab Werk aus", false)
	own("20")
	short("am Teil eine Zahl, Art aus", false)
	answer(t, "an ohne Zahl", e.do("POST", "/werkzeuge/arten/"+e.kind, all, kind("1", "")), false)
	answer(t, "negative Zahl", e.do("POST", "/werkzeuge/arten/"+e.kind, all, kind("1", "-1")), false)
	answer(t, "Art an", e.do("POST", "/werkzeuge/arten/"+e.kind, all, kind("1", "10")), true)
	short("eigene Zahl 20", true)
	own("")
	short("Zahl der Art: genau erreicht", false)
	own("0")
	answer(t, "Art 45", e.do("POST", "/werkzeuge/arten/"+e.kind, all, kind("1", "45")), true)
	short("für dieses Teil aus", false)
	own("")
	short("Zahl der Art 45", true)
	answer(t, "ungültig", e.partStep(e.full, e.partA, "bereit", url.Values{"ready_min": {"viel"}}), false)
	wantCode(t, "ohne Recht", e.partStep(e.foreignUser, e.partA, "bereit", url.Values{"ready_min": {"1"}}), 403)

	wantBody(t, "Filter", e.get(e.full, toolingPartsURL+"?zustand=knapp"), []string{part + `"`, badge}, nil)
	wantBody(t, "am Ersatzteil", e.serve("/inventory/{id}", e.h.PartDetailPage, e.req("GET", "/inventory/"+e.partA, e.full, nil)).Body.String(), []string{badge}, nil)
	d, err := loadStatToolingParts(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
	e.must(err)
	if s := d.(statData); !s.Warn || !strings.HasPrefix(s.Sub, "1 Teil zu wenig einsatzbereit") || !strings.HasSuffix(s.URL, "?zustand=knapp") {
		t.Errorf("Widget: %+v", s)
	}

	// ohne Zuständige mit Sicht an den Einkäufer, je Unterschreiten einmal
	e.exec(`UPDATE tooling_kinds SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.kind, blind)
	run()
	run()
	if told(blind) != 0 || told(buyer) != 1 {
		t.Errorf("Meldungen: ohne Sicht %d, Einkäufer %d", told(blind), told(buyer))
	}
	e.exec(`UPDATE tooling_kinds SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.kind, resp)
	svc := inventory.NewService(inventory.NewRepository(e.pool))
	book := func(typ inventory.MovementType, qty float64) {
		t.Helper()
		_, err := svc.Book(e.ctx, &inventory.BookMovementInput{PartID: e.partA, Type: typ, Qty: qty, StorageNodeID: e.sharp, Reference: "Test"}, e.full)
		e.must(err)
	}
	book(inventory.MovementOut, 1)
	run()
	if told(resp) != 0 || told(buyer) != 1 {
		t.Errorf("jede Buchung meldet: %d, %d", told(resp), told(buyer))
	}
	book(inventory.MovementIn, 40)
	run()
	short("wieder genug", false)
	book(inventory.MovementOut, 40)
	run()
	run()
	if told(resp) != 1 || told(buyer) != 1 {
		t.Errorf("neues Unterschreiten: Zuständige %d, Einkäufer %d", told(resp), told(buyer))
	}

	// Entschieden wird mit dem Stand unter der Sperre, nicht mit dem vom Beginn des Laufs
	stand := func() toolingPartRow {
		t.Helper()
		list, err := e.h.toolingPartRows(e.ctx, map[string]bool{e.partA: true}, "")
		e.must(err)
		return list[0]
	}
	low := stand()
	book(inventory.MovementIn, 40)
	run()
	enough := stand()
	e.must(e.h.toolingReady(e.ctx, low))
	if told(resp) != 1 {
		t.Error("überholter Stand meldet, obwohl inzwischen genug da ist")
	}
	book(inventory.MovementOut, 40)
	run()
	e.must(e.h.toolingReady(e.ctx, enough))
	run()
	if told(resp) != 2 {
		t.Errorf("überholter Stand „genug“ gibt den Merker frei: %d", told(resp))
	}
}
