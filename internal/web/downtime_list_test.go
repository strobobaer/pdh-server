package web

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// Zeile der Stillstandsliste wie die der Störungsliste: Anlagenpfad, Punkt, Grund als Titel,
// Notiz und verknüpfte Störung, Erfasst von, Status, Beginn, Ende, Dauer; laufende rot.
func TestDowntimeRowLikeFaultRow(t *testing.T) {
	tmpl := loadTestTemplates(t)
	page, err := tmpl.ParseFiles("../../web/templates/downtime.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	render := func(e downtimeEntry) string {
		var buf bytes.Buffer
		if err := bindLang(page, "de").ExecuteTemplate(&buf, "downtime-row", e); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	start := time.Now().Add(-2*time.Hour - time.Minute)
	out := render(downtimeEntry{ID: wbID, InfraPath: "Werk › Presse", Reason: "Material fehlt", Note: "Kein Leim",
		Actor: "MS", Origin: "terminal", Start: start, FaultID: "f1", FaultTitle: "Pumpe <b>"})
	for _, want := range []string{`data-wa-row="` + wbID + `"`, `data-wa-brief="/downtime/` + wbID + `/brief"`, `class="wa-overdue"`,
		"wa-main", "wa-row-top", `class="wa-row-infra"`, "Werk › Presse", "act-dot d-red", `class="wa-title"`, "Material fehlt", "Kein Leim",
		`href="/faults/f1"`, "Pumpe &lt;b&gt;", "Anlagenterminal", "vor 2h", `data-col="who"`, `data-col="status"`, `data-col="beginn"`,
		`data-col="ende"`, `data-col="dauer"`, ">MS<", "b-red", downtimeEntry{Start: start}.StartText()} {
		if !strings.Contains(out, want) {
			t.Errorf("laufende Zeile ohne %q:\n%s", want, out)
		}
	}
	end := start.Add(25 * time.Minute)
	done := render(downtimeEntry{ID: wbID, Reason: "Material fehlt", Start: start, End: &end})
	for _, not := range []string{"wa-overdue", "d-red", "/faults/", "wa-row-infra", "dt-note"} {
		if strings.Contains(done, not) {
			t.Errorf("beendete Zeile mit %q:\n%s", not, done)
		}
	}
	for _, want := range []string{"25 Min.", "Beendet", downtimeEntry{End: &end}.EndText()} {
		if !strings.Contains(done, want) {
			t.Errorf("beendete Zeile ohne %q:\n%s", want, done)
		}
	}
}

// Verknüpfte Störung: Suche findet sie, die CSV nennt sie.
func TestDowntimeSearchFault(t *testing.T) {
	in := []downtimeEntry{{ID: "a", FaultTitle: "Hydraulikpumpe"}, {ID: "b"}}
	if got := downtimeSearch(in, "hydraulik"); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("Suche: %+v", got)
	}
}

// Rüstzeit-Zeile: Beginn, Ende bzw. laufende Dauer, abweichender Grund, Bediener, Notiz.
func TestSetupRowText(t *testing.T) {
	start := time.Date(2026, 12, 14, 6, 10, 0, 0, workLocation)
	end := start.Add(25 * time.Minute)
	got := setupRowText("de", setupRowFacts{Start: start, End: &end, Reason: "Werkzeugwechsel", Button: "Messer", Operator: "MS", Note: "neues\nMesser"}, end)
	if want := "Beginn 14.12.2026 06:10 · Ende 14.12.2026 06:35 · Dauer 25 Min. · Grund: Werkzeugwechsel · Bediener: MS · neues Messer"; got != want {
		t.Errorf("beendet: %q", got)
	}
	got = setupRowText("de", setupRowFacts{Start: start, Reason: "Messer", Button: "Messer"}, start.Add(2*time.Hour))
	if want := "Beginn 14.12.2026 06:10 · läuft seit 2 Std. 0 Min."; got != want {
		t.Errorf("laufend: %q", got)
	}
	long := setupRowText("de", setupRowFacts{Start: start, Note: strings.Repeat("ä", 300)}, start)
	if !strings.HasSuffix(long, "…") || len([]rune(long)) > 200 {
		t.Errorf("lange Notiz ungekürzt: %d", len([]rune(long)))
	}
}
