//go:build integration

// Übersicht je Bereich gegen die Labor-Datenbank (0.90.0): Zusammenstellung je Person in
// user_widget_layouts (page = 'bereich-<bereich>'), Firmenvorgabe nur mit system.ui_defaults
// überall, Widgets nur mit ihrem Recht, klassischer Rahmen ohne Übersicht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'AreaOverview' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestAreaOverviewIntegration(t *testing.T) {
	e := newSREnv(t)
	bg := context.Background()
	key := overviewFirmKey("material")
	var oldDefault *string
	_ = e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&oldDefault)
	t.Cleanup(func() {
		if oldDefault == nil {
			_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, key)
		} else {
			_, _ = e.pool.Exec(bg, `UPDATE app_settings SET value = $2 WHERE key = $1`, key, *oldDefault)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, defaultsInfoKey(overviewPage("material")))
	})
	e.exec(`DELETE FROM app_settings WHERE key = $1`, key)

	plain := e.newFrameUser("aoplain", "inventory.view@"+e.dA, "bereich.material")
	firm := e.newFrameUser("aofirm", "inventory.view", "bereich.material", permUIDefaults)
	firmDept := e.newFrameUser("aofirmd", "inventory.view", "bereich.material", permUIDefaults+"@"+e.dA)
	classic := e.person("aoclassic", "inventory.view", "bereich.material")
	e.warm()
	e.inRepoRoot()

	page := func(uid, area string) *http.Response {
		w := e.serve("/uebersicht/{area}", e.h.AreaOverviewPage, e.req("GET", "/uebersicht/"+area, uid, nil))
		return w.Result()
	}
	body := func(uid, area string) string {
		w := e.serve("/uebersicht/{area}", e.h.AreaOverviewPage, e.req("GET", "/uebersicht/"+area, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", uid, area, w.Code, w.Header().Get("Location"))
		}
		return w.Body.String()
	}
	// Seite: Raster mit eigener Grundadresse, Reiter „Übersicht“ im Menüband, Vorgabe des Bereichs
	html := body(plain, "material")
	if !strings.Contains(html, `data-dw-base="/uebersicht/material"`) || !strings.Contains(html, `stat_stock`) {
		t.Error("Übersicht ohne Raster oder ohne Vorgabe des Bereichs")
	}
	if strings.Contains(html, `"stat_purchases"`) || strings.Contains(html, `"list_purchases"`) {
		t.Error("Bestellungen ohne Recht im Raster")
	}
	if strings.Contains(html, "area-standard") {
		t.Error("„Als Standard für alle“ ohne Recht")
	}
	if !strings.Contains(body(firm, "material"), "area-standard") {
		t.Error("„Als Standard für alle“ fehlt mit Recht überall")
	}
	if strings.Contains(body(firmDept, "material"), "area-standard") {
		t.Error("„Als Standard für alle“ mit Recht nur in einer Abteilung")
	}
	// unbekannter Bereich, Start/Verwaltung und klassischer Rahmen: zurück zur Startseite
	for _, c := range []struct{ uid, area string }{{plain, "gibtsnicht"}, {plain, "start"}, {plain, "verwaltung"}, {classic, "material"}} {
		if res := page(c.uid, c.area); res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/" {
			t.Errorf("%s/%s: %d %s", c.uid, c.area, res.StatusCode, res.Header.Get("Location"))
		}
	}

	save := func(uid, area, js string) int {
		r := e.req("POST", "/uebersicht/"+area+"/widgets", uid, nil)
		r.Body = httpBody(js)
		r.Header.Set("Content-Type", "application/json")
		return e.serve("/uebersicht/{area}/widgets", e.h.AreaOverviewSaveWeb, r).Code
	}
	// eigene Zusammenstellung je Bereich, die Startseite bleibt unberührt
	if c := save(plain, "material", `{"widgets":[{"id":"n1","type":"note","size":1},{"id":"x","type":"vg_table","size":4}]}`); c != http.StatusOK {
		t.Fatalf("speichern: %d", c)
	}
	var stored string
	e.must(e.pool.QueryRow(bg, `SELECT widgets::text FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'bereich-material'`, plain).Scan(&stored))
	if !strings.Contains(stored, `"note"`) || strings.Contains(stored, "vg_table") {
		t.Errorf("gespeichert: %s", stored)
	}
	var dash *string
	e.must(e.pool.QueryRow(bg, `SELECT dashboard_widgets::text FROM users WHERE id = $1::uuid`, plain).Scan(&dash))
	if dash != nil {
		t.Errorf("Startseite verändert: %s", *dash)
	}
	// 41 Widgets werden abgelehnt
	var many []WidgetInstance
	for i := 0; i <= maxWidgets; i++ {
		many = append(many, WidgetInstance{ID: "n" + itoa(i+1), Type: "note", Size: 1})
	}
	js, _ := json.Marshal(map[string]any{"widgets": many})
	if c := save(plain, "material", string(js)); c != http.StatusBadRequest {
		t.Errorf("41 Widgets: %d", c)
	}
	// Widget lädt für sich; ohne Recht nur der Hinweis
	frag := func(uid, id string) string {
		w := e.serve("/uebersicht/{area}/w/{id}", e.h.AreaOverviewWidgetWeb, e.req("GET", "/uebersicht/material/w/"+id, uid, nil))
		return w.Body.String()
	}
	if s := frag(plain, "new?type=list_purchases"); !strings.Contains(s, "Keine Berechtigung") {
		t.Errorf("Bestellungen ohne Recht geladen: %s", s)
	}

	setDefault := func(uid string) int {
		r := e.req("POST", "/uebersicht/material/default", uid, url.Values{"action": {"set"}})
		return e.serve("/uebersicht/{area}/default", e.h.AreaOverviewDefaultWeb, r).Code
	}
	if c := setDefault(firmDept); c != http.StatusForbidden {
		t.Errorf("Firmenvorgabe mit Recht in einer Abteilung: %d", c)
	}
	if c := save(firm, "material", `{"widgets":[{"id":"q1","type":"stat_stock","size":1}]}`); c != http.StatusOK {
		t.Fatalf("speichern (Firma): %d", c)
	}
	if c := setDefault(firm); c != http.StatusSeeOther {
		t.Fatalf("Firmenvorgabe: %d", c)
	}
	var n int
	e.must(e.pool.QueryRow(bg, `SELECT count(*) FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'bereich-material'`, firm).Scan(&n))
	if n != 0 {
		t.Error("eigene Zeile nach „Als Standard für alle“ nicht entfernt")
	}
	// wer nichts Eigenes hat, sieht die Firmenvorgabe; wer etwas Eigenes hat, behält es
	got := overviewBoard("material").Load(e.h, bg, firmDept)
	if len(got) != 1 || got[0].Type != "stat_stock" {
		t.Errorf("Firmenvorgabe nicht übernommen: %+v", got)
	}
	if got := overviewBoard("material").Load(e.h, bg, plain); len(got) != 1 || got[0].Type != "note" {
		t.Errorf("eigene Zusammenstellung verloren: %+v", got)
	}
	// Zurücksetzen: wieder die Vorgabe (Firma)
	if c := save(plain, "material", `{"reset":true}`); c != http.StatusOK {
		t.Fatalf("zurücksetzen: %d", c)
	}
	if got := overviewBoard("material").Load(e.h, bg, plain); len(got) != 1 || got[0].Type != "stat_stock" {
		t.Errorf("nach dem Zurücksetzen: %+v", got)
	}
}
