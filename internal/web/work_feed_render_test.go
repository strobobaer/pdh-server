package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const wfID = "01a20000-0000-7000-8000-0000000000f1"

func feedRender(t *testing.T, name string, data interface{}) string {
	t.Helper()
	var buf bytes.Buffer
	if err := bindLang(loadTestTemplates(t), "de").ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func feedTestData() workFeedData {
	k := workKinds["ticket"]
	d := workFeedData{
		workPeekData: workPeekData{Kind: k, ID: wfID, Title: "T", StatusLabel: "Offen", HasPrio: true, PriorityLabel: "Hoch", HasDue: true, InfraName: "Halle 1", Who: "A. B.", Created: "01.12.2026", URL: "/tickets/" + wfID},
		Lang:         "de", Desc: "Beschreibung", Rows: 5, MaxLen: feedMaxLen, PostURL: "/work/ticket/" + wfID + "/feed",
		MsgTotal: 25, MsgMore: true,
		Msgs: []feedEntry{
			{Kind: "action", Text: "Filter getauscht", Who: "A. B.", When: "08.12.2026 10:00"},
			{Kind: "cause", Part: "Ursache", Text: "Verschleiß"},
			{Kind: "comment", Text: "<script>alert(1)</script>", Who: "C. D."},
		},
		Links:     []feedEntry{{Kind: "link", Text: "Störung X", URL: "/faults/abc"}},
		MsgsHref:  "/tickets/" + wfID + "?tab=msgs",
		HistHref:  "/tickets/" + wfID + "?tab=history",
		HistTotal: 0,
	}
	return d
}

func TestWorkFeedRender(t *testing.T) {
	out := feedRender(t, "wa-feed", feedTestData())
	for _, want := range []string{`class="wa-feed" data-wa-feed-for="` + wfID + `" data-wa-feed-kind="ticket"`, `data-wa-rows="5"`, "Offen", "Hoch", "Halle 1", "A. B.", "Beschreibung", "kein Termin",
		"Filter getauscht", `wa-tag t-action`, `wa-tag t-cause`, `wa-tag t-comment`, `wa-tag t-link`, `href="/faults/abc"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	// drei Spalten in dieser Reihenfolge
	pos := -1
	for _, key := range []string{`wa-col wa-col-info`, `wa-col wa-col-msgs`, `wa-col wa-col-hist`} {
		i := strings.Index(out, key)
		if i < 0 || i < pos {
			t.Fatalf("Spalte %s fehlt oder steht an falscher Stelle", key)
		}
		pos = i
	}
	if strings.Contains(out, "Weitere laden") || strings.Contains(out, `hx-get`) {
		t.Error("kein „Weitere laden“ mehr")
	}
	if strings.Count(out, `wa-feed-empty`) != 1 { // der Verlauf ist leer
		t.Errorf("leere Spalten: %d", strings.Count(out, `wa-feed-empty`))
	}
}

// Dokumente statt Verlauf (0.82.312): mit DocsOn zeigt die dritte Spalte Bilder und Dateien, ohne
// (Gäste, Arten ohne Anhänge, keine Sicht) bleibt der Verlauf.
func TestWorkFeedDocsColumn(t *testing.T) {
	d := feedTestData()
	d.DocsOn, d.DocsTotal, d.DocsMore = true, 7, true
	d.DocsHref = "/tickets/" + wfID + "?tab=docs"
	d.Docs = []feedDoc{{Name: "Schaden.jpg", URL: "/uploads/a/Schaden.jpg", Image: true}, {Name: "Datenblatt.pdf", URL: "/uploads/a/Datenblatt.pdf"}}
	out := feedRender(t, "wa-feed", d)
	for _, want := range []string{`wa-col wa-col-docs`, `<img src="/uploads/a/Schaden.jpg"`, `ti-file-description`, "Datenblatt.pdf", `?tab=docs" data-wa-back title="Alle Dokumente"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `wa-col-hist`) {
		t.Error("mit Dokumenten kein Verlauf in der dritten Spalte")
	}
	d.DocsOn = false
	if out := feedRender(t, "wa-feed", d); !strings.Contains(out, `wa-col-hist`) || strings.Contains(out, `wa-col-docs`) {
		t.Error("ohne Dokumente bleibt der Verlauf")
	}
}

// Reiter „Meldungen“ der Detailseite (0.82.309): nur die Meldungsliste mit Vermerk je Eintrag und
// Eingabe „Neue Meldung“ (htmx, ohne Fenster), keine Spalten Infos und Verlauf; Reiter laden den Baustein.
func TestWorkFeedMsgsView(t *testing.T) {
	d := feedTestData()
	d.View, d.PostURL = "msgs", d.PostURL+"?view=msgs"
	d.Kinds = []feedWriteKind{{"action", "Maßnahme"}, {"comment", "Kommentar"}, {"cause", "Ursache"}, {"resolution", "Lösung"}}
	out := feedRender(t, "wa-feed", d)
	for _, want := range []string{`wa-cols wa-cols-one`, `wa-col wa-col-msgs`, `wa-tag t-action`, `wa-tag t-cause`, `wa-tag t-comment`, "Maßnahme", "Ursache/Lösung", "Kommentar",
		`class="wa-feed-add wa-feed-inline"`, `hx-post="/work/ticket/` + wfID + `/feed?view=msgs"`, `hx-target="closest .wa-feed"`, `<option value="comment" selected>`, "Gezeigt werden die neuesten 200 Einträge."} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{`wa-col-info`, `wa-col-hist`, `<dialog`, `data-wa-new`, `wa-more`} {
		if strings.Contains(out, bad) {
			t.Errorf("Meldungsansicht enthält %q", bad)
		}
	}
	slot := feedRender(t, "record-msgs-slot", map[string]any{"Kind": "fault", "ID": wfID})
	if !strings.Contains(slot, `hx-get="/work/fault/`+wfID+`/feed?view=msgs"`) {
		t.Errorf("Reiter lädt den Baustein nicht:\n%s", slot)
	}
}

// „…“ nur bei mehr Einträgen als Zeilen; Detailseite mit Rücksprung-Anker, am Gerät eine Taste zum Nachladen.
func TestWorkFeedMoreButton(t *testing.T) {
	d := feedTestData()
	d.MsgMore = false
	if out := feedRender(t, "wa-feed", d); strings.Contains(out, "wa-more") {
		t.Error("ohne mehr Einträge kein „…“")
	}
	d.MsgMore, d.HistMore, d.HistTotal = true, true, 9
	out := feedRender(t, "wa-feed", d)
	for _, want := range []string{`class="btn btn-small wa-more" href="/tickets/` + wfID + `?tab=msgs" data-wa-back title="Alle Meldungen" aria-label="Alle Meldungen"`, `?tab=history" data-wa-back title="Ganzer Verlauf" aria-label="Ganzer Verlauf"`, `ti-dots`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	d.Reload = true
	out = feedRender(t, "wa-feed", d)
	if !strings.Contains(out, `data-wa-all="msgs"`) || !strings.Contains(out, `data-wa-all="hist"`) || strings.Contains(out, "data-wa-back") {
		t.Errorf("am Gerät lädt „…“ nach, ohne Verweis:\n%s", out)
	}
}

// „Neue Meldung“ ist ein Fenster mit Art (Vorgabe Kommentar); bei abgewiesener Eingabe öffnet es wieder.
func TestWorkFeedNewDialog(t *testing.T) {
	d := feedTestData()
	if out := feedRender(t, "wa-feed", d); strings.Contains(out, "wa-new-dlg") || strings.Contains(out, "<textarea") {
		t.Error("ohne Recht kein Fenster")
	}
	d.Kinds = []feedWriteKind{{"action", "Maßnahme"}, {"comment", "Kommentar"}, {"cause", "Ursache"}, {"resolution", "Lösung"}}
	out := feedRender(t, "wa-feed", d)
	for _, want := range []string{`data-wa-new`, `<dialog class="wa-new-dlg"`, `action="/work/ticket/` + wfID + `/feed"`, `<option value="comment" selected>`, `<option value="resolution">`, `maxlength="4000"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "data-reopen") {
		t.Error("ohne Fehler bleibt das Fenster zu")
	}
	d.Error, d.Draft, d.DraftKind = "Bitte eine Meldung eingeben.", "Entwurf <b>", "action"
	out = feedRender(t, "wa-feed", d)
	for _, want := range []string{`data-reopen="1"`, `wa-feed-err`, "Bitte eine Meldung eingeben.", `<option value="action" selected>`, "Entwurf &lt;b&gt;"} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
}

// Meldungen von Gästen tragen das Schild „über Link, ohne Anmeldung“ (Warnfarbe).
func TestWorkFeedGuestTag(t *testing.T) {
	es := []feedEntry{{Kind: "comment", Text: "Pumpe läuft", Guest: true}, {Kind: "comment", Text: "normal"}}
	if !es[0].Guest || es[1].Guest {
		t.Fatalf("Kennzeichen: %+v", es)
	}
	d := feedTestData()
	d.Msgs = es
	if out := feedRender(t, "wa-feed", d); strings.Count(out, "wa-tag t-guest") != 1 || !strings.Contains(out, "über Link, ohne Anmeldung") {
		t.Errorf("Schild:\n%s", out)
	}
}

// Frage „Vorgang jetzt beenden?“: nur nach einer Lösung und nur mit Recht zum Fertigstellen.
func TestWorkFeedAskDialog(t *testing.T) {
	d := feedTestData()
	if out := feedRender(t, "wa-feed", d); strings.Contains(out, "wa-feed-ask") || strings.Contains(out, "data-can-complete") || strings.Contains(out, "data-posted") {
		t.Error("ohne Recht und ohne Ergänzung keine Frage")
	}
	d.Posted = "resolution"
	if out := feedRender(t, "wa-feed", d); strings.Contains(out, "wa-feed-ask") {
		t.Error("ohne Recht zum Fertigstellen keine Frage")
	}
	d.CanComplete = true
	out := feedRender(t, "wa-feed", d)
	for _, want := range []string{`data-can-complete="1"`, `data-posted="resolution"`, `<dialog class="wa-feed-ask"`, `data-ask="yes"`, `data-ask="no"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q", want)
		}
	}
	d.Posted = "comment"
	if out := feedRender(t, "wa-feed", d); strings.Contains(out, "wa-feed-ask") {
		t.Error("ein Kommentar fragt nicht nach dem Beenden")
	}
}

func TestWorkFeedEscapes(t *testing.T) {
	out := feedRender(t, "wa-feed", feedTestData())
	if strings.Contains(out, "<script>alert") || !strings.Contains(out, "&lt;script&gt;") {
		t.Errorf("Kommentar nicht escaped:\n%s", out)
	}
}

func TestWorkFeedTokensOnly(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-feed.css")) // eigene Datei, auch vom Leitstand geladen
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, ".wa-feed") || strings.HasPrefix(l, ".wa-tag") {
			rules = append(rules, l)
		}
	}
	if len(rules) < 10 {
		t.Fatalf("nur %d Regeln gefunden", len(rules))
	}
	for _, l := range rules {
		if strings.Contains(l, "#") || strings.Contains(l, "rgb") || strings.Contains(l, "hsl") {
			t.Errorf("feste Farbe: %s", l)
		}
	}
	tk, _ := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "tokens.css"))
	if !strings.Contains(string(tk), "--chat:") {
		t.Error("Token --chat fehlt")
	}
}
