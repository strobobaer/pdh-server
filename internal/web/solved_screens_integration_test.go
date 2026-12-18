//go:build integration

// Gelöste Störungen und Tickets bleiben auch am Leitstand und am Terminal 24 Stunden stehen
// (solved_screens.go): erledigt markiert, nicht gezählt, ohne Aktionen, Sicht unverändert.
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// solve setzt einen Vorgang auf den Zustand status, vor ago gelöst.
func (e *atEnv) solve(table, id, status, ago string) {
	e.t.Helper()
	e.exec(`UPDATE `+table+` SET status = '`+status+`', resolved_at = now() - $2::interval WHERE id = $1::uuid`, id, ago)
}

func TestSolvedStaysOnLeitstand(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	mk := func(table, status, title string) string {
		id := e.id(`INSERT INTO `+table+` (title, description, status, created_by, infrastructure_id, due_date)
			VALUES ($1, '', '`+status+`', $2::uuid, $3::uuid, now() - interval '3 days') RETURNING id::text`, title+" "+e.sfx, e.creator, e.halle)
		t.Cleanup(func() {
			bg := context.Background()
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, id)
			_, _ = e.pool.Exec(bg, `DELETE FROM `+table+` WHERE id = $1::uuid`, id)
		})
		return id
	}
	open := mk("tickets", "open", "LsOffen")
	fresh := mk("faults", "detected", "LsFrisch")
	e.solve("faults", fresh, "resolved", "1 hour")
	closed := mk("tickets", "open", "LsZu")
	e.solve("tickets", closed, "closed", "23 hours")
	old := mk("tickets", "open", "LsAlt")
	e.solve("tickets", old, "resolved", "25 hours")
	gone := mk("tickets", "open", "LsArchiv")
	e.solve("tickets", gone, "resolved", "1 hour")
	e.exec(`UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, gone)

	rec := httptest.NewRecorder()
	dreq := httptest.NewRequest("GET", "/global/data", nil)
	dreq.RemoteAddr = "10.10.20.5:4000" // Firmennetz: Gäste sehen die Tafel nur dort
	h.GlobalDashboardData(rec, dreq)
	if rec.Code != 200 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var d GlobalDashboardData
	e.must(json.Unmarshal(rec.Body.Bytes(), &d))
	byID := map[string]GlobalBoardItem{}
	firstDone, lastOpen := -1, -1
	for i, it := range d.Items {
		byID[it.ID] = it
		if it.Done && firstDone < 0 {
			firstDone = i
		}
		if !it.Done {
			lastOpen = i
		}
	}
	if it, ok := byID[open]; !ok || it.Done {
		t.Errorf("offenes Ticket: %v %+v", ok, it)
	}
	for _, id := range []string{fresh, closed} {
		if it, ok := byID[id]; !ok || !it.Done || it.Upcoming {
			t.Errorf("gerade gelöst %s: %v %+v", id, ok, it)
		}
	}
	for _, id := range []string{old, gone} {
		if _, ok := byID[id]; ok {
			t.Errorf("alt bzw. archiviert steht noch da: %+v", byID[id])
		}
	}
	if firstDone >= 0 && firstDone < lastOpen {
		t.Errorf("Gelöstes steht vor Offenem (%d < %d)", firstDone, lastOpen)
	}
	// keine Aktion am Gelösten
	for _, c := range [][2]string{{"fault", fresh}, {"ticket", closed}} {
		req := httptest.NewRequest("GET", "/", nil)
		if h.globalBoardRecordActive(req, c[0], c[1]) {
			t.Errorf("gelöster Vorgang gilt noch als offen: %v", c)
		}
		if h.feedGuestSees(req, workKinds[c[0]], c[1]) {
			t.Errorf("Gäste sehen Meldungen eines gelösten Vorgangs: %v", c)
		}
	}
}

func TestSolvedStaysOnGlobalTerminal(t *testing.T) {
	g := newGTEnv(t)
	cG := g.cookie(g.termG, g.devG)
	g.e.solve("faults", g.fResolve, "resolved", "1 hour")
	g.e.solve("faults", g.fB, "resolved", "1 hour") // fremde Abteilung
	s := g.slide(terminalSlide{Kind: "vorgaenge", InfraIDs: []string{g.infraA}, ShowFaults: true, ShowTickets: true, Active: true})
	_ = s
	g.slide(terminalSlide{Kind: "vorgaenge", ShowFaults: true, Active: true})

	d := g.slidesJSON(cG)
	v := d.Slides[0]
	if v.FaultsTotal != 2 || len(v.Faults) != 3 {
		t.Fatalf("Folie: total %d, %d Einträge: %s", v.FaultsTotal, len(v.Faults), itemTitles(v.Faults))
	}
	last := v.Faults[2]
	if last.ID != g.fResolve || !last.Done || last.StatusLabel != statusLabel("resolved") || v.Faults[0].Done || v.Faults[1].Done {
		t.Errorf("Gelöstes steht am Ende und ist markiert: %+v", v.Faults)
	}
	for _, it := range d.Slides[1].Faults {
		if it.ID == g.fB {
			t.Error("gelöste Störung aus fremder Abteilung sichtbar")
		}
	}

	view := func(id string) *httptest.ResponseRecorder { return g.do("GET", "/terminal/vorgang/fault/"+id, cG, nil) }
	rec := view(g.fResolve)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "v-main is-done") {
		t.Errorf("Ansicht eines gerade Gelösten: %d\n%s", rec.Code, rec.Body.String())
	}
	if rec := view(g.fB); rec.Code != http.StatusNotFound {
		t.Errorf("fremde Abteilung: %d", rec.Code)
	}
	if rec := view(g.fA); strings.Contains(rec.Body.String(), "v-main is-done") {
		t.Error("offene Störung als erledigt markiert")
	}
	g.e.solve("faults", g.fResolve, "resolved", "25 hours")
	if rec := view(g.fResolve); rec.Code != http.StatusNotFound {
		t.Errorf("nach 24 Stunden: %d", rec.Code)
	}
	if v := g.slidesJSON(cG).Slides[0]; len(v.Faults) != 2 {
		t.Errorf("nach 24 Stunden noch auf der Folie: %s", itemTitles(v.Faults))
	}
}

func TestSolvedStaysOnPlantTerminal(t *testing.T) {
	v := newVgEnv(t, true)
	v.e.solve("faults", v.fault, "resolved", "1 hour")
	v.e.solve("faults", v.foreignFault, "resolved", "1 hour")

	// Startseite (info.json): markiert, nicht gezählt
	var info terminalInfo
	rec := v.req("GET", "/terminal/info.json", nil, v.devCookie, nil)
	v.e.must(json.Unmarshal(rec.Body.Bytes(), &info))
	if info.FaultsTotal != 0 || len(info.Faults) != 1 || !info.Faults[0].Done || info.Faults[0].ID != v.fault {
		t.Errorf("info.json: total %d, %+v", info.FaultsTotal, info.Faults)
	}

	for _, path := range []string{"/terminal/info", "/terminal/info?fragment=bar", "/terminal/vorgaenge"} {
		body := v.req("GET", path, nil, v.devCookie, nil).Body.String()
		if !strings.Contains(body, "VG-Störung") || !strings.Contains(body, "is-done") {
			t.Errorf("%s: gerade Gelöstes fehlt oder ist nicht markiert", path)
		}
		if strings.Contains(body, "VG-Fremd") {
			t.Errorf("%s: fremde Anlage", path)
		}
		// keine Aktion am Gelösten: kein Verweis auf das Fenster, keine Formulare mit seiner Kennung
		for _, bad := range []string{"sel=fault:" + v.fault, "sel=fault%3a" + v.fault, `value="` + v.fault + `"`} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: Aktion am Gelösten (%s)", path, bad)
			}
		}
	}
	// von Hand aufgerufen: kein Fenster, kein Schreibweg
	win := v.req("GET", "/terminal/vorgaenge?sel=fault:"+v.fault, nil, v.devCookie, nil).Body.String()
	if strings.Contains(win, `action="/terminal/vorgaenge/start"`) {
		t.Error("Fenster zu einem gelösten Vorgang")
	}
	if rec := v.req("POST", "/terminal/vorgaenge/start", url.Values{"type": {"fault"}, "id": {v.fault}, "people": {v.anna}}, v.devCookie, nil); rec.Code != http.StatusNotFound {
		t.Errorf("Starten am gelösten Vorgang: %d", rec.Code)
	}

	v.e.solve("faults", v.fault, "resolved", "25 hours")
	for _, path := range []string{"/terminal/info", "/terminal/vorgaenge"} {
		if strings.Contains(v.req("GET", path, nil, v.devCookie, nil).Body.String(), "VG-Störung") {
			t.Errorf("%s: nach 24 Stunden noch da", path)
		}
	}
}
