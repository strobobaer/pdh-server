package web

import (
	"os"
	"strings"
	"testing"
)

// Kartenreihe der Übersicht (0.82.320): Störung, Ticket, Aufgabe und Wartungsauftrag zeigen links neben den
// Details die Leiste „Maßnahmen | Meldungen | Kommentare | Dokumente | Ursachen“ mit je einem Feld darunter.

func recSideRead(t *testing.T, p ...string) string {
	t.Helper()
	b, err := os.ReadFile(strings.Join(p, "/"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRecSideOnVorgangsseiten(t *testing.T) {
	for f, kind := range map[string]string{"fault_detail": "fault", "ticket_detail": "ticket", "task_detail": "task", "maintenance_detail": "maintenance"} {
		s := recSideRead(t, "../../web/templates", f+".gohtml")
		if strings.Count(s, `template "rec-side-tabs" (dict "Kind" "`+kind+`"`) != 1 {
			t.Errorf("%s: Kartenreihe fehlt oder doppelt", f)
		}
		if strings.Contains(s, "rec-split") {
			t.Errorf("%s: der alte Container rec-split ist noch da", f)
		}
	}
	// Reiter „Meldungen“ und „Dokumente“ der oberen Leiste bleiben (Gäste, schmale Geräte)
	for _, f := range []string{"fault_detail", "ticket_detail", "task_detail"} {
		s := recSideRead(t, "../../web/templates", f+".gohtml")
		for _, p := range []string{`data-pane="msgs"`, `data-pane="docs"`} {
			if !strings.Contains(s, p) {
				t.Errorf("%s: Fläche %s fehlt", f, p)
			}
		}
	}
	// die Galerie mit id steht nur einmal: im Wartungsauftrag in der Kartenreihe, sonst im Reiter „Dokumente“
	m := recSideRead(t, "../../web/templates", "maintenance_detail.gohtml")
	if strings.Contains(m, `id="attachments-`) || !strings.Contains(m, `"DocsID" true`) {
		t.Error("maintenance_detail: Galerie gehört in die Kartenreihe")
	}
}

func TestRecSideWidgetAndScript(t *testing.T) {
	w := recSideRead(t, "../../web/templates/widgets", "rec_side_tabs.gohtml")
	for _, want := range []string{`role="tablist"`, `role="tab"`, `aria-selected`, `aria-controls`, `role="tabpanel"`, `view=side`,
		`data-side-tab="actions"`, `data-side-tab="chat"`, `data-side-tab="comments"`, `data-side-tab="docs"`, `data-side-tab="cause"`, `hx-trigger="intersect once"`} {
		if !strings.Contains(w, want) {
			t.Errorf("rec_side_tabs.gohtml ohne %q", want)
		}
	}
	// Reihenfolge der Knöpfe wie gewünscht
	pos := -1
	for _, k := range []string{"actions", "chat", "comments", "docs", "cause"} {
		i := strings.Index(w, `data-side-tab="`+k+`"`)
		if i < 0 || i < pos {
			t.Errorf("Knopf %s fehlt oder steht an falscher Stelle", k)
		}
		pos = i
	}
	js := recSideRead(t, "../../web/static/ui", "pdh-side.js")
	for _, want := range []string{"sessionStorage", "ArrowRight", "aria-selected", "htmx:load", "pdh:gallery"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-side.js ohne %q", want)
		}
	}
	if strings.Contains(js, "{{") {
		t.Error("pdh-side.js: Vorlagen-Syntax")
	}
	css := recSideRead(t, "../../web/static/ui", "pdh.css")
	for _, want := range []string{".rec-side-tab", ".rec-side-pane[hidden]", ".rec-ov-grid", "max-width:899px"} {
		if !strings.Contains(css, want) {
			t.Errorf("pdh.css ohne %q", want)
		}
	}
	if strings.Contains(css, ".rec-split") || strings.Contains(recSideRead(t, "../../web/static/ui", "pdh-viewer.js"), "rec-split") {
		t.Error("alte Regeln .rec-split sind noch da")
	}
	if !strings.Contains(recSideRead(t, "../../web/static/ui", "pdh-attachments.js"), "pdh:gallery") {
		t.Error("pdh-attachments.js meldet fertige Galerien nicht")
	}
}

// Reiter mit Haken „Dauerhaft anzeigen“: Leiste und Flächen sind markiert, das Skript legt die Haken an und merkt sie,
// die Auswahlliste „Reiter“ entfällt für diese Arten.
func TestRecTabsPinning(t *testing.T) {
	for f, kind := range map[string]string{"fault_detail": "fault", "ticket_detail": "ticket", "task_detail": "task", "maintenance_detail": "maintenance"} {
		s := recSideRead(t, "../../web/templates", f+".gohtml")
		if !strings.Contains(s, `template "rec-side-tabs" (dict "Kind" "`+kind+`"`) || strings.Count(s, `<div class="rec-panes">`) != 1 {
			t.Errorf("%s: Kartenreihe oder Container rec-panes fehlt", f)
		}
		// der Container schließt nach der letzten Fläche (Historie)
		i := strings.Index(s, `data-pane="history"`)
		if i < 0 || !strings.Contains(s[i:], "</div>\n</div>") && !strings.Contains(s[i:], "</div>\r\n</div>") {
			t.Errorf("%s: rec-panes schließt nicht hinter der Historie", f)
		}
	}
	js := recSideRead(t, "../../web/static/ui", "pdh-side.js")
	for _, want := range []string{"pdh.pins.", "localStorage", "rec-pin", "pin-left", "has-pins", "stopPropagation"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-side.js ohne %q", want)
		}
	}
	css := recSideRead(t, "../../web/static/ui", "pdh.css")
	for _, want := range []string{".rec-panes.has-pins", ".rec-pin", ".rec-tabs-pin>.rec-tab"} {
		if !strings.Contains(css, want) {
			t.Errorf("pdh.css ohne %q", want)
		}
	}
	if !strings.Contains(recSideRead(t, "../../web/static/ui", "pdh-tree.js"), "!wt.querySelector('[data-side]')") ||
		!strings.Contains(recSideRead(t, "../../web/static/ui", "worktree.css"), ".wt-main .rec-tabs.rec-tabs-pin{display:flex}") {
		t.Error("Baumansicht: Reiterleiste muss bleiben, Auswahlliste entfallen")
	}
}

// Die Felder: ein Aufruf liefert vier Felder, die Eingabe nur dort, wo die Person eintragen darf.
func TestWorkFeedSideRender(t *testing.T) {
	d := feedTestData()
	d.View = "side"
	d.PostURL += "?view=side"
	d.Kinds = []feedWriteKind{{"action", "Maßnahme"}, {"comment", "Kommentar"}, {"cause", "Ursache"}, {"resolution", "Lösung"}}
	d.Sections = []feedSection{
		{Key: "actions", Total: 2, Entries: []feedEntry{{Kind: "action", Text: "Filter getauscht"}, {Kind: "action", Text: "Motor geprüft"}}},
		{Key: "comments", Total: 1, Entries: []feedEntry{{Kind: "comment", Text: "<b>x</b>"}}},
		{Key: "cause", Total: 1, Entries: []feedEntry{{Kind: "cause", Part: "Ursache", Text: "Verschleiß"}}},
		{Key: "chat", Total: 0},
	}
	feedSideFill(&d)
	if len(d.Side) != 4 {
		t.Fatalf("%d Felder", len(d.Side))
	}
	out := feedRender(t, "wa-side", d)
	for _, want := range []string{`data-side-pane="actions" data-n="2"`, `data-side-pane="chat" data-n="0"`, `data-side-pane="comments" data-n="1"`, `data-side-pane="cause" data-n="1"`,
		`hx-target="closest .rec-side-data"`, `name="art" value="action"`, `name="art" value="comment"`, "Filter getauscht", "Verschleiß"} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<b>x</b>") {
		t.Error("Kommentar nicht maskiert")
	}
	if n := strings.Count(out, `<form`); n != 3 { // Maßnahmen, Kommentare, Ursachen; der Chat hat keine Eingabe
		t.Errorf("%d Eingaben, erwartet 3", n)
	}
	if strings.Count(out, `<option value="cause"`) != 1 || strings.Count(out, `<option value="resolution"`) != 1 {
		t.Error("Ursachen: Auswahl Ursache/Lösung fehlt")
	}
	// nur lesen (geschlossen/archiviert): keine Eingabe, Hinweis
	d.Kinds, d.Side, d.Archived = nil, nil, true
	feedSideFill(&d)
	out = feedRender(t, "wa-side", d)
	if strings.Contains(out, `<form`) || !strings.Contains(out, "Archivierter Vorgang") {
		t.Errorf("nur lesen:\n%s", out)
	}
	// Abgelehnte Eingabe: Fehler und Entwurf im passenden Feld
	d.Archived, d.Side = false, nil
	d.Kinds = []feedWriteKind{{"comment", "Kommentar"}}
	d.Error, d.Draft, d.DraftKind = "Bitte Text eingeben.", "halber Text", "comment"
	feedSideFill(&d)
	out = feedRender(t, "wa-side", d)
	if !strings.Contains(out, `role="alert"`) || !strings.Contains(out, ">halber Text</textarea>") {
		t.Errorf("Fehler/Entwurf fehlt:\n%s", out)
	}
	// Maintenance/ohne Ursache: kein Feld „Ursachen“
	d.Kind = workKinds["maintenance"]
	d.Side = nil
	feedSideFill(&d)
	for _, s := range d.Side {
		if s.Key == "cause" {
			t.Error("Wartungsauftrag hat keine Ursachen")
		}
	}
}

// Das Gerüst (Leiste, Galerie, Lader) rendert für alle vier Arten.
func TestRecSideTabsRender(t *testing.T) {
	out := feedRender(t, "rec-side-tabs", map[string]any{"Kind": "fault", "ID": wfID, "Module": "fault", "Cause": true, "DocsID": false})
	for _, want := range []string{`data-side="fault:` + wfID + `"`, `hx-get="/work/fault/` + wfID + `/feed?view=side"`, `data-attach-ref="fault:` + wfID + `"`, `data-side-tab="cause"`, `pdh-side.js`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `id="attachments-`) {
		t.Error("Galerie mit id obwohl DocsID false")
	}
	out = feedRender(t, "rec-side-tabs", map[string]any{"Kind": "maintenance", "ID": wfID, "Module": "maintenance_task", "Cause": false, "DocsID": true})
	if strings.Contains(out, `data-side-tab="cause"`) || !strings.Contains(out, `id="attachments-`+wfID+`"`) {
		t.Errorf("Wartungsauftrag:\n%s", out)
	}
}
