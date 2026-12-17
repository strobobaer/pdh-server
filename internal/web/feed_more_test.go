package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Arten des Lesebereichs außerhalb der Vorgänge (feed_more.go).
func TestFeedMoreKinds(t *testing.T) {
	for _, k := range []string{"setup", "downtime", "kvp", "project"} {
		mk, ok := feedMoreKind(k)
		if !ok || mk.Key != k || !mk.NoCompletion {
			t.Errorf("%s: %+v %v", k, mk, ok)
		}
	}
	for _, k := range []string{"ticket", "fault", "task", "maintenance", "nix", ""} {
		if _, ok := feedMoreKind(k); ok {
			t.Errorf("%s gehört nicht zum Lesebereich von feed_more.go", k)
		}
	}
	if got := feedInfraRefs("setup"); strings.Join(got, ",") != "setup,clean" {
		t.Errorf("Rüstzeit: %v", got)
	}
	if feedInfraRefs("kvp") != nil {
		t.Error("KVP hat eigene Kommentare")
	}
}

// Vorlage: Infos-Spalte mit eigenen Zeilen, „…“ lädt nach, keine Bearbeiten-Taste, Hinweis.
func TestFeedMoreTemplate(t *testing.T) {
	h := &Handler{tmpl: loadTestTemplates(t)}
	k, _ := feedMoreKind("downtime")
	d := workFeedData{Lang: "de", Rows: 5, MsgTotal: 9, MsgMore: true, HistTotal: 0, Reload: true, NoEdit: true,
		Props: []feedProp{{Label: "Grund", Value: "Werkzeugbruch"}}, Note: "Am Gerät nur lesen.",
		Flags: []feedFlag{{Text: "Hoch", Class: "b-red"}}}
	d.Kind, d.ID, d.StatusLabel = k, "11111111-1111-1111-1111-111111111111", "beendet"
	rec := httptest.NewRecorder()
	h.renderFragment(rec, "wa-feed", d)
	body := rec.Body.String()
	for _, want := range []string{"Werkzeugbruch", `data-wa-all="msgs"`, "Am Gerät nur lesen.", `class="badge b-red">Hoch`, `data-wa-feed-kind="downtime"`} {
		if !strings.Contains(body, want) {
			t.Errorf("ohne %q:\n%s", want, body)
		}
	}
	for _, no := range []string{"Keine Beschreibung", "Bearbeiten", "Stammdaten", "Zuständig"} {
		if strings.Contains(body, no) {
			t.Errorf("mit %q", no)
		}
	}
	// Meldungen ohne Seite, Verlauf mit Seite: nur die Meldungen laden nach
	d.Reload, d.MsgsReload, d.HistMore, d.HistHref = false, true, true, "/setup/x?tab=history"
	rec = httptest.NewRecorder()
	h.renderFragment(rec, "wa-feed", d)
	body = rec.Body.String()
	if !strings.Contains(body, `data-wa-all="msgs"`) || strings.Contains(body, `data-wa-all="hist"`) || !strings.Contains(body, `href="/setup/x?tab=history"`) {
		t.Errorf("„…“ je Spalte falsch:\n%s", body)
	}
}

// KVP: „Meine Vorschläge“ ist eine Ansicht im Menüband, „Vorschläge“ führt ohne den Filter zurück.
func TestKVPRibbonMine(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true, KVP: &kvpFrame{Page: "list", Tab: "ideas", Query: url.Values{"status": {"mine"}, "q": {"x"}}}}
	var mine, all *ribbonItem
	for _, g := range kvpPageActs(b).Band {
		for i := range g.Items {
			switch g.Items[i].Key {
			case "view-mine":
				mine = &g.Items[i]
			case "view-items":
				all = &g.Items[i]
			}
		}
	}
	if mine == nil || all == nil {
		t.Fatal("Ansichten ohne „Meine Vorschläge“ oder „Vorschläge“")
	}
	if !mine.On || all.On || !strings.Contains(mine.Href, "status=mine") || strings.Contains(all.Href, "status=mine") || !strings.Contains(all.Href, "q=x") {
		t.Errorf("mine=%+v all=%+v", *mine, *all)
	}
}
