package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// renderLeitstandFeed: den Leitstand mit den gegebenen Rahmen-/Anmeldeangaben rendern.
func renderLeitstandFeed(t *testing.T, feed, loggedIn bool) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "global_dashboard.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "global_dashboard.gohtml", GlobalDashboardPageData{Feed: feed, LoggedIn: loggedIn}); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// Leitstand (Plan Vorgang-Lesebereich, Aufgabe 8): klassisch unverändert; im neuen Rahmen lädt er
// den Baustein, den Wirt trägt nur die angemeldete Seite; der Gast hat kein data-feed-* und öffnet
// nur nach einer geprüften Karte (Kurzsitzung mit Token der Fertigmeldung).
func TestLeitstandFeed(t *testing.T) {
	classic := renderLeitstandFeed(t, false, true)
	for _, bad := range []string{"data-feed", `id="edit-feed"`, "pdh-feed", uiURL("tokens.css")} {
		if strings.Contains(classic, bad) {
			t.Errorf("klassischer Leitstand enthält %q", bad)
		}
	}
	guest := renderLeitstandFeed(t, true, false)
	if !strings.Contains(guest, `<section id="edit-feed" data-feed-host`) {
		t.Error("Gast-Leitstand ohne Wirt: Gäste lesen und ergänzen über /global/feed")
	}
	for _, want := range []string{uiURL("pdh-feed.js"), uiURL("pdh-feed.css"), uiURL("tokens.css"), "{guest: true, board: FEED_BOARD}", "feedSession = {key: itemKey(item), token: result.token}", "ensureHost(editPanel)"} {
		if !strings.Contains(guest, want) {
			t.Errorf("Gast-Leitstand ohne %q", want)
		}
	}
	if i, j := strings.Index(guest, uiURL("tokens.css")), strings.Index(guest, ":root{"); i < 0 || j < i {
		t.Error("tokens.css muss vor dem eigenen :root des Leitstands stehen, damit dessen Farben gelten")
	}
	in := renderLeitstandFeed(t, true, true)
	if !strings.Contains(in, `<section id="edit-feed" data-feed-host`) {
		t.Error("angemeldeter Leitstand ohne Wirt im Vorgangsfenster")
	}
}

// Die Kachel-Listen laden den Baustein nur im neuen Rahmen: widgetFragment setzt Feed über den
// Rahmen der Person (klassisch bleibt Byte für Byte wie bisher).
func TestWidgetFragmentFeedOnlyNewFrame(t *testing.T) {
	h := sfHandler()
	h.tmpl = loadTestTemplates(t)
	wb := widgetBoard{Key: "x", Base: "/x", Categories: []string{"K"},
		Load: func(*Handler, context.Context, string) []WidgetInstance { return nil },
		Defs: []WidgetDef{{Type: "list_mine", Name: "Mir", Size: 2, Category: "K",
			load: func(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error) {
				return []listItem{{Title: "Presse", URL: "/tickets/7", FeedKind: "ticket", FeedID: "7"}}, nil
			}}}}
	get := func() string {
		r := sfReq("/x/w/new?type=list_mine")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", "new")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		h.widgetFragment(w, r, wb, func(string) bool { return true })
		return w.Body.String()
	}
	if out := get(); strings.Contains(out, "data-feed") || !strings.Contains(out, `href="/tickets/7"`) {
		t.Errorf("klassischer Rahmen: %s", out)
	}
	if err := h.setUserUIFrame(context.Background(), "u1", "new"); err != nil {
		t.Fatal(err)
	}
	if out := get(); !strings.Contains(out, `data-feed-kind="ticket" data-feed-id="7"`) {
		t.Errorf("neuer Rahmen: %s", out)
	}
}

// Zeilen der Listen-Widgets tragen Art und Kennung des Vorgangs; Rüstzeiten und Ersatzteile keine.
func TestListLoadersFeedKinds(t *testing.T) {
	src, err := os.ReadFile("dashboard_widgets.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	vsrc, verr := os.ReadFile("widget_vorgaenge.go") // Widget Aktuelle Störungen (alle vier Arten)
	if verr != nil || !strings.Contains(string(vsrc), `FeedKind: k.Key, FeedID: r.id`) {
		t.Error("widget_vorgaenge.go ohne FeedKind")
	}
	for _, want := range []string{`FeedKind: "maintenance", FeedID: id`, `it.FeedKind, it.FeedID = k, id`, `k != setupRef`} {
		if !strings.Contains(s, want) {
			t.Errorf("Lader ohne %q", want)
		}
	}
	// Arten, die der Baustein kennt, sind genau die der Vorgangsliste
	for _, k := range []string{"fault", "ticket", "task", "maintenance"} {
		if _, ok := workKinds[k]; !ok {
			t.Errorf("workKinds ohne %q", k)
		}
	}
}

// Verhalten der Kacheln und der Anmeldung des Bausteins (testdata/feed_tiles_dom.js) gegen das HTML
// der echten Vorlagen: einfacher Klick liest, Strg-/Mittelklick und Doppelklick öffnen die Seite,
// zweiter Klick schließt; mit Token geht die Anmeldung des Leitstands in jede Anfrage.
func TestFeedTilesScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	def, _ := widgetDef("list_mine")
	tiles := renderWidgetBody(t, widgetBody{Def: def, Feed: true, Data: []listItem{
		{Title: "Presse prüfen", URL: "/tickets/7", FeedKind: "ticket", FeedID: "7"},
		{Title: "Dichtung", URL: "/inventory/3"},
		{Title: "Pumpe", URL: "/faults/9", FeedKind: "fault", FeedID: "9"},
	}})
	d := feedTestData()
	d.CanWrite = true
	d.URL = "/tickets/7"
	d.Kinds = []feedWriteKind{{Key: "comment", Label: "Kommentar"}}
	b, err := json.Marshal(map[string]string{"tiles": tiles, "feed": feedRender(t, "wa-feed", d)})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	if out, err := exec.Command(node, filepath.Join("testdata", "feed_tiles_dom.js"), filepath.Join(ui, "pdh-feed.js"), f).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Kacheln der Startseite öffnen im neuen Rahmen den Baustein „Meldungen“ (Plan Vorgang-Lesebereich,
// Aufgabe 8); der klassische Rahmen und Zeilen ohne Baustein (Ersatzteil, Rüstzeit) bleiben unverändert.
func TestDashboardListFeedAttrs(t *testing.T) {
	def := func(tp string) WidgetDef { d, _ := widgetDef(tp); return d }
	items := []listItem{
		{Icon: "ti-ticket", Title: "Presse prüfen", URL: "/tickets/7", FeedKind: "ticket", FeedID: "7"},
		{Icon: "ti-package", Title: "Dichtung", URL: "/inventory/3"},
	}
	neu := renderWidgetBody(t, widgetBody{Def: def("list_mine"), Data: items, Feed: true})
	for _, want := range []string{`data-feed-kind="ticket" data-feed-id="7"`, `href="/tickets/7"`} {
		if !strings.Contains(neu, want) {
			t.Errorf("neuer Rahmen ohne %q: %s", want, neu)
		}
	}
	if n := strings.Count(neu, "data-feed-kind"); n != 1 {
		t.Errorf("nur die Zeile mit Baustein trägt data-feed-kind, %d: %s", n, neu)
	}
	if strings.Contains(neu, "data-feed-host") {
		t.Errorf("der Wirt der aufgeklappten Zeile entsteht erst beim Klick (pdh-feed.js): %s", neu)
	}
	klassisch := renderWidgetBody(t, widgetBody{Def: def("list_mine"), Data: items})
	if strings.Contains(klassisch, "data-feed") {
		t.Errorf("klassischer Rahmen bleibt unverändert: %s", klassisch)
	}
	leer := renderWidgetBody(t, widgetBody{Def: def("list_faults"), Data: []listItem(nil), Feed: true})
	if !strings.Contains(leer, "Nichts offen") {
		t.Errorf("leere Liste: %s", leer)
	}
}

// Das Skript unterscheidet Kacheln (a.dw-li): einfacher Klick liest, Strg-Klick und Doppelklick
// öffnen die Seite; die Gestaltung markiert die gelesene Kachel.
func TestDashboardFeedWiring(t *testing.T) {
	js := uiFile(t, "pdh-feed.js")
	for _, want := range []string{"a.dw-li[data-feed-kind]", "e.ctrlKey", "dblclick", "preventDefault"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-feed.js ohne %q", want)
		}
	}
	if !strings.Contains(uiFile(t, "pdh.css"), ".dw-li.wa-reading") {
		t.Error("pdh.css: gelesene Kachel nicht gestaltet")
	}
}

// K1: der klassische Rahmen lädt die Gestaltung des Bausteins nicht (er bleibt Byte für Byte gleich).
func TestFeedCSSOnlyInNewFrame(t *testing.T) {
	shared, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_shared.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(shared), "pdh-feed.css") {
		t.Error("frame_shared.gohtml lädt pdh-feed.css auch im klassischen Rahmen")
	}
	neu, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "frame.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(neu), "pdh-feed.css") {
		t.Error("frame.gohtml lädt pdh-feed.css nicht")
	}
}