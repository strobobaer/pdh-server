package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Wächter „klassisch unverändert“ für die gemischten Listen (Art-Symbol, Aufgabe 1.8):
// das Fragment „Vorgänge“ der Anlage und die Zeile der Zeitbuchungen bleiben im
// klassischen Rahmen (Symbols=false) Byte für Byte gleich. Festgehalten in
// testdata/classic_infra_records.golden und classic_time_list.golden; neu schreiben nur
// bewusst mit PDH_GOLDEN_UPDATE=1.

func classicListGolden(t *testing.T, name, tmplName, file string, datas []classicCase) {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if file != "" {
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", file)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	var out strings.Builder
	for _, cc := range datas {
		var buf bytes.Buffer
		if err := c.ExecuteTemplate(&buf, tmplName, cc.data); err != nil {
			t.Fatalf("%s/%s: %v", name, cc.name, err)
		}
		fmt.Fprintf(&out, "===== %s =====\n%s\n", cc.name, buf.String())
	}
	got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(out.String(), "\r\n", "\n"), "/vendor/V/")
	golden := filepath.Join("testdata", "classic_"+name+".golden")
	if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
	}
	if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
		t.Errorf("%s hat sich im klassischen Rahmen verändert (%s): %s", name, golden, firstDiff(w, got))
	}
}

func TestClassicInfraRecordsUnchanged(t *testing.T) {
	rows := []InfraRecordRow{
		{Kind: "fault", ID: "f1", Title: "Presse steht", State: "offen", Who: "Tim Technik", URL: "/faults/f1"},
		{Kind: "ticket", ID: "t1", Title: "Lampe", State: "erledigt", ClosedLabel: "01.12.2026", URL: "/tickets/t1"},
		{Kind: "maintenance_task", ID: "m1", Title: "Ölwechsel", State: "archiviert", ClosedLabel: "01.11.2026", URL: "/maintenance/tasks/m1", Reopen: "/records/maintenance_task/m1/reopen"},
		{Kind: "setup", ID: "s1", Title: "Rüsten", State: "offen", URL: "/setup/s1"},
		{Kind: "downtime", ID: "d1", Title: "Störung Antrieb", State: "erledigt", ClosedLabel: "02.12.2026", Who: "Eva"},
	}
	full := &InfraRecordsResult{Lang: "de", Rows: rows, Total: 5, Shown: 5, Counts: []InfraRecordCount{{"offen", 2}, {"erledigt", 2}, {"archiviert", 1}}}
	more := &InfraRecordsResult{Lang: "de", Rows: rows[:2], Total: 9, Shown: 2, MoreURL: "/infrastructure/x/records?after=1", Next: true}
	empty := &InfraRecordsResult{Lang: "de"}
	classicListGolden(t, "infra_records", "infra-records-results", "", []classicCase{{"full", full}, {"empty", empty}})
	classicListGolden(t, "infra_records_more", "infra-records-more", "", []classicCase{{"more", more}})
}

func TestClassicTimeRowUnchanged(t *testing.T) {
	row := func(id, title, label, dot string, running bool) TimeEntryView {
		return TimeEntryView{ID: id, Title: title, RefTypeLabel: label, RefTypeDot: dot, StartedStr: "08:00 01.12.", EndedStr: "09:00 01.12.",
			DurationStr: "1h 00min", Running: running, InfraPath: "Halle › Linie", UserName: "Tim Technik", Origin: "PDH", CanEdit: true, Mine: true}
	}
	var cases []classicCase
	cases = append(cases,
		classicCase{"stoerung", map[string]any{"E": row("e1", "Presse steht", "Störung", "d-red", false), "Admin": true}},
		classicCase{"anlage", map[string]any{"E": row("e2", "Anlage: Reinigung", "Anlage", "d-green", false), "Admin": false}},
		classicCase{"laeuft", map[string]any{"E": row("e3", "Ticket Lampe", "Ticket", "d-blue", true), "Admin": true}})
	classicListGolden(t, "time_list", "te-row", "timetracking.gohtml", cases)
}
