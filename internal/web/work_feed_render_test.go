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
		workPeekData: workPeekData{Kind: k, ID: wfID, Title: "T", StatusLabel: "Offen", HasPrio: true, PriorityLabel: "Hoch", HasDue: true, InfraName: "Halle 1", Who: "A. B.", Created: "01.12.2026"},
		Lang:         "de", Desc: "Beschreibung",
	}
	d.Sections = []feedSection{
		{Key: "actions", Title: "Maßnahmen", Total: 25, Entries: []feedEntry{{Kind: "action", Text: "Filter getauscht", Who: "A. B.", When: "08.12.2026 10:00"}}, MoreURL: "/work/ticket/" + wfID + "/feed?sec=actions&n=40"},
		{Key: "cause", Title: "Ursache und Lösung", Total: 1, Entries: []feedEntry{{Kind: "cause", Part: "Ursache", Text: "Verschleiß"}}},
		{Key: "comments", Title: "Kommentare", Total: 1, Entries: []feedEntry{{Kind: "comment", Text: "<script>alert(1)</script>", Who: "C. D."}}},
		{Key: "chat", Title: "Chat"},
		{Key: "links", Title: "Verknüpfungen", Total: 1, Entries: []feedEntry{{Kind: "link", Text: "Störung X", URL: "/faults/abc"}}},
		{Key: "history", Title: "Verlauf"},
	}
	return d
}

func TestWorkFeedRender(t *testing.T) {
	out := feedRender(t, "wa-feed", feedTestData())
	for _, want := range []string{`class="wa-feed" data-wa-feed-for="` + wfID + `" data-wa-feed-kind="ticket"`, "Offen", "Hoch", "Halle 1", "A. B.", "Beschreibung", "kein Termin",
		"Filter getauscht", "Weitere laden", `hx-get="/work/ticket/` + wfID + `/feed?sec=actions&amp;n=40"`, `hx-swap="outerHTML"`,
		`wa-tag t-action`, `wa-tag t-cause`, `wa-tag t-comment`, `wa-tag t-link`, `href="/faults/abc"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	pos := -1
	for _, key := range []string{`data-sec="actions"`, `data-sec="cause"`, `data-sec="comments"`, `data-sec="chat"`, `data-sec="links"`, `data-sec="history"`} {
		i := strings.Index(out, key)
		if i < 0 || i < pos {
			t.Fatalf("Abschnitt %s fehlt oder steht an falscher Stelle", key)
		}
		pos = i
	}
	if strings.Count(out, `wa-feed-empty`) != 2 { // Chat und Verlauf leer
		t.Errorf("leere Abschnitte: %d", strings.Count(out, `wa-feed-empty`))
	}
	if strings.Count(out, "Weitere laden") != 1 {
		t.Error("„Weitere laden“ nur bei MoreURL")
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

func TestWorkFeedSectionAlone(t *testing.T) {
	d := feedTestData()
	out := feedRender(t, "wa-feed-section", feedSectionView{Lang: "de", Kind: "ticket", ID: wfID, S: d.Sections[0]})
	if !strings.HasPrefix(strings.TrimSpace(out), `<section class="wa-feed-sec" data-sec="actions"`) || strings.Contains(out, "wa-feed-head") {
		t.Errorf("Einzelabschnitt:\n%s", out)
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