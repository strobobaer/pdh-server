package web

import (
	"strings"
	"testing"
)

// Kacheln der Startseite öffnen im neuen Rahmen den Baustein „Meldungen“ (Plan Vorgang-Lesebereich,
// Aufgabe 8); der klassische Rahmen und Zeilen ohne Baustein (Ersatzteil, Rüstzeit) bleiben unverändert.
func TestDashboardListFeedAttrs(t *testing.T) {
	def := func(tp string) WidgetDef { d, _ := widgetDef(tp); return d }
	items := []listItem{
		{Icon: "ti-ticket", Title: "Presse prüfen", URL: "/tickets/7", FeedKind: "ticket", FeedID: "7"},
		{Icon: "ti-package", Title: "Dichtung", URL: "/inventory/3"},
	}
	neu := renderWidgetBody(t, widgetBody{Def: def("list_mine"), Data: items, Feed: true})
	for _, want := range []string{`data-feed-scope`, `data-feed-kind="ticket" data-feed-id="7"`, `data-feed-host`, `href="/tickets/7"`} {
		if !strings.Contains(neu, want) {
			t.Errorf("neuer Rahmen ohne %q: %s", want, neu)
		}
	}
	if n := strings.Count(neu, "data-feed-kind"); n != 1 {
		t.Errorf("nur die Zeile mit Baustein trägt data-feed-kind, %d: %s", n, neu)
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
