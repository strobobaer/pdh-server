package web

import (
	"strings"
	"testing"
)

// Zeilen des Reiters „Vorgänge“ tragen Art und Kennung für den Baustein „Meldungen“; Rüstzeit und
// Stillstand haben keinen Baustein (Plan Vorgang-Lesebereich, Aufgabe 7).
func TestInfraRecordsFeedAttrs(t *testing.T) {
	e, root, all := recordsEnv(t)
	if body := e.getRecords(all, root, ""); strings.Contains(body, "data-feed") {
		t.Errorf("klassischer Rahmen bleibt unverändert, kein data-feed: %s", body)
	}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, all.ID)
	body := e.getRecords(all, root, "")
	if n := strings.Count(body, `data-feed-kind="ticket"`); n != 3 {
		t.Errorf("drei Ticket-Zeilen (offen, erledigt, archiviert) mit data-feed-kind erwartet, %d: %s", n, body)
	}
	if strings.Count(body, `data-feed-id="`) != 3 {
		t.Errorf("nur die drei Tickets haben eine Kennung (Stillstand nicht): %s", body)
	}
	if i := strings.Index(body, "D-Grund"); i < 0 || strings.Contains(body[strings.LastIndex(body[:i], "<tr"):i], "data-feed") {
		t.Error("Stillstand-Zeile darf keinen Baustein anbieten")
	}
}

func TestInfraRecordRowFeedKind(t *testing.T) {
	for kind, want := range map[string]string{"fault": "fault", "ticket": "ticket", "task": "task", "maintenance_task": "maintenance", "setup": "", "downtime": ""} {
		if got := (InfraRecordRow{Kind: kind}).FeedKind(); got != want {
			t.Errorf("%s: %q statt %q", kind, got, want)
		}
	}
}

// Verdrahtung: Wirt in der Anlagenseite, Klick-Delegation im Skript, Gestaltung.
func TestInfraRecordsFeedWiring(t *testing.T) {
	tpl := readTemplate(t, "infra_detail.gohtml")
	if !strings.Contains(tpl, "data-feed-scope") {
		t.Error("infra_detail.gohtml: Bereich für die Meldungen fehlt")
	}
	if strings.Contains(tpl, "wa-board-reader") {
		t.Error("infra_detail.gohtml: fester Lesebereich unten ist durch die Aufklappzeile unter der Zeile ersetzt")
	}
	js := uiFile(t, "pdh-feed.js")
	for _, want := range []string{"[data-feed-kind]", "[data-feed-scope]", "expToggle", "wa-reading"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-feed.js ohne %q", want)
		}
	}
	if !strings.Contains(uiFile(t, "pdh.css"), "tr[data-feed-kind]") {
		t.Error("pdh.css: Zeile mit Baustein nicht gestaltet")
	}
}
