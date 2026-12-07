package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/ruesten"
)

// Wächter „klassisch unverändert“ (Baum und Detail, Paket 1): Der Inhalt der
// Vorgangsseiten im klassischen Rahmen (NewFrame=false, Work=nil) bleibt Byte für
// Byte gleich, auch wenn die Vorlagen für den neuen Rahmen Zweige mit {{if .Work}}
// bzw. .TreeMode bekommen. Festgehalten in testdata/classic_work_<vorlage>.golden,
// neu schreiben nur bewusst mit PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit
// nennen).

var classicVendorRe = regexp.MustCompile(`/vendor/[^/"']+/`)

func classicWorkCases(t *testing.T) map[string][]classicCase {
	t.Helper()
	cases := map[string][]classicCase{}

	// work_board: Störungen, Tickets, Aufgaben, Rüstzeiten – alle Reiter, dazu Liste
	// mit Anlagenbaum und Meldung sowie Liste nach Infrastruktur gruppiert.
	for _, key := range []string{"fault", "ticket", "task", "setup"} {
		areas := workGoldenAreas(key)
		k := workKinds[key]
		k.Icon = recordIcon(k.Module)
		items := areas["items"]
		items.Notice = "Gespeichert."
		items.Infra, items.InfraLabel, items.AllURL = "i1", "Halle › Presse 3", k.Base+"?tab=items&chip=open"
		items.InfraTree = []infraTreeRow{
			{ID: "h1", Name: "Halle", Path: "Halle", Icon: "ti-building", Depth: 0, Subtree: 1, URL: k.Base + "?tab=items&infra=h1"},
			{ID: "i1", Name: "Presse 3", Path: "Halle › Presse 3", Icon: "ti-building-factory-2", Depth: 1, Count: 1, Subtree: 1, Active: true, URL: k.Base + "?tab=items&infra=i1"},
		}
		items.GroupFlatURL, items.GroupInfraURL = k.Base+"?tab=items&chip=open", k.Base+"?tab=items&chip=open&group=infra"
		group := areas["items"]
		group.Group, group.GroupFlatURL, group.GroupInfraURL = "infra", k.Base+"?tab=items", k.Base+"?tab=items&group=infra"
		group.Groups = []workGroup{
			{Key: "i1", Label: "Presse 3", Path: "Halle › Presse 3", Icon: "ti-building-factory-2", Depth: 1, Count: 1, Items: group.Items, URL: k.Base + "?tab=items&infra=i1"},
			{Label: "Ohne Anlage", Path: "Ohne Anlage", Icon: "ti-building-off", Count: 1, Items: []workCard{{ID: "c9", Title: "Ohne Ort", Status: k.Flow[0].Key, StatusLabel: "Offen"}}},
		}
		list := []struct {
			name string
			a    workArea
		}{
			{"dashboard", areas["dashboard"]}, {"items", items}, {"items_group", group},
			{"archive", areas["archive"]}, {"done", areas["done"]}, {"board", areas["board"]}, {"rules", areas["rules"]},
		}
		for _, c := range list {
			d := WorkBoardData{Area: c.a}
			d.Title = k.Title
			cases["work_board"] = append(cases["work_board"], classicCase{key + "/" + c.name, d})
		}
		if key == "setup" {
			d := WorkBoardData{Area: areas["items"], NoNew: true}
			d.Title = k.Title
			cases["work_board"] = append(cases["work_board"], classicCase{"setup/items_nonew", d})
		}
	}

	// maintenance: Aufträge (Liste, Dashboard), Archiv und Jahresplan
	mk := workKinds["maintenance"]
	mk.Icon = recordIcon(mk.Module)
	mAreas := workGoldenAreas("maintenance")
	extra := []workLink{{"year", "/maintenance?view=year", "ti-calendar-month", "Jahresplan"}, {"plans", "/maintenance?view=plans", "ti-repeat", "Pläne"},
		{"rounds", "/maintenance?view=rounds", "ti-route", "Rundgänge"}, {"checklists", "/maintenance?view=checklists", "ti-list-check", "Checklisten"}}
	mItems := mAreas["items"]
	mItems.Extra, mItems.Notice = extra, "Auftrag angelegt."
	mDash := mAreas["dashboard"]
	mDash.Extra = extra
	mArch := mAreas["archive"]
	mArch.Extra, mArch.ExtraActive = extra, ""
	mDone := mAreas["done"] // Chip „Erledigt“ (0.82.102): Wartungs-Archiv mit Chip done
	mDone.Extra = extra
	var year [12][]yearMark
	year[0] = []yearMark{{Kind: "done", TaskID: "m1", Date: "05.01.2026"}}
	year[3] = []yearMark{{Kind: "planned", Date: "06.04.2026"}}
	yearArea := workArea{Kind: mk, Extra: extra, ExtraActive: "year"}
	for _, c := range []struct {
		name string
		d    MaintenancePageData
	}{
		{"area/items", MaintenancePageData{View: "area", Area: mItems}},
		{"area/dashboard", MaintenancePageData{View: "area", Area: mDash}},
		{"archive", MaintenancePageData{View: "archive", Area: mArch}},
		{"done", MaintenancePageData{View: "archive", Area: mDone}},
		{"year", MaintenancePageData{View: "year", Area: yearArea, Year: 2026, PrevYear: 2025, NextYear: 2027,
			Months:   []string{"Jan", "Feb", "Mär", "Apr", "Mai", "Jun", "Jul", "Aug", "Sep", "Okt", "Nov", "Dez"},
			YearRows: []yearRow{{PlanID: "p1", Name: "Kompressor prüfen", InfraName: "Kompressor", IntervalLabel: "vierteljährlich", Months: year}}}},
	} {
		c.d.Title = "Wartung"
		cases["maintenance"] = append(cases["maintenance"], classicCase{c.name, c.d})
	}

	// Detailseiten mit festen Daten
	fault := FaultDetailData{Fault: FaultDetailView{ID: "f1", Title: "Presse steht", Description: "seit gestern", Symptoms: []string{"Geräusch"},
		Status: "in_progress", StatusLabel: "In Bearbeitung", StatusClass: "b-blue", Severity: "high", SeverityClass: "b-red",
		InfraID: "i1", InfraName: "Presse 3", DetectedAgo: "vor 2 Stunden", AssignedID: "u1", AssignedName: "Tim Technik",
		DueDate: "01.10.2026", DueDateISO: "2026-10-01"},
		Users: []UserOption{{ID: "u1", Name: "Tim Technik"}}}
	fault.Title = "Presse steht"
	fault.Material = materialView{Reserve: true, Remove: true}
	cases["fault_detail"] = []classicCase{{"open", fault}}

	ticket := TicketDetailData{Ticket: TicketView{ID: "t1", Title: "Drucker defekt", Description: "Papierstau", InfraID: "i1", InfraName: "Büro",
		Priority: "medium", PriorityClass: "b-amber", Status: "open", StatusLabel: "Offen", StatusClass: "b-amber", CreatedAgo: "vor 1 Tag",
		AssignedID: "u1", AssignedName: "Tim Technik", DueDate: "02.10.2026", DueDateISO: "2026-10-02"},
		CommentCount: 2, StatusOptions: []StatusOption{{"open", "Offen"}, {"in_progress", "In Arbeit"}, {"pending", "Wartet"}},
		Users: []UserOption{{ID: "u1", Name: "Tim Technik"}}}
	ticket.Title = "Drucker defekt"
	ticket.Material = materialView{Reserve: true, Remove: true}
	cases["ticket_detail"] = []classicCase{{"open", ticket}}

	task := TaskDetailData{Task: TaskView{ID: "a1", Title: "Kabel ziehen", Description: "Halle 2", Status: "open", StatusLabel: "Offen",
		StatusClass: "b-amber", Priority: "high", PriorityClass: "b-red", DueDate: "03.10.2026", DueDateISO: "2026-10-03",
		ProjectID: "p1", ProjectName: "Umbau", InfraID: "i1", InfraName: "Halle 2", ResponsibleID: "u1", ResponsibleName: "Tim Technik",
		AssigneeNames: "Tim Technik", AssignedIDSet: map[string]bool{"u1": true}, CanResolve: true},
		Users: []UserOption{{ID: "u1", Name: "Tim Technik"}}, ProjectOptions: []ProjectOption{{ID: "p1", Name: "Umbau"}}}
	task.Title = "Kabel ziehen"
	task.Material = materialView{Reserve: true, Remove: true}
	cases["task_detail"] = []classicCase{{"open", task}}

	maint := MaintenanceTaskDetailData{CanDelete: true, Task: MaintenanceTaskDetailView{ID: "m1", Title: "Kompressor prüfen", TypeLabel: "Inspektion",
		InfraID: "i1", InfraName: "Kompressor", PlanID: "p1", PlanName: "Kompressor vierteljährlich", PlanInterval: "vierteljährlich",
		Priority: "medium", PriorityClass: "b-amber", PriorityDot: "d-amber", Status: "open", StatusLabel: "Anstehend", StatusClass: "b-amber",
		DueDate: "04.10.2026", DueDateISO: "2026-10-04", AssignedID: "u1", AssigneeName: "Tim Technik", IsOpen: true},
		Users: []UserOption{{ID: "u1", Name: "Tim Technik"}}, ProtocolURL: "/maintenance/tasks/m1/protocol"}
	maint.Title = "Kompressor prüfen"
	cases["maintenance_detail"] = []classicCase{{"open", maint}}

	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.Local)
	reasons := []ruesten.Reason{{ID: "r1", Name: "Produktumstellung", Active: true}}
	setupRun := newSetupDetail(setupTestEntry(ruesten.StatusRunning, now), now)
	setupRun.Reasons, setupRun.CanEdit, setupRun.CanDelete = reasons, true, true
	setupRun.Title = setupRun.Code + " · Formatwechsel"
	setupRO := newSetupDetail(setupTestEntry(ruesten.StatusDone, now), now)
	setupRO.Reasons = reasons
	setupNew := SetupDetailData{IsNew: true, CanEdit: true, Reasons: reasons, StartValue: "2026-11-14T08:00", InfraID: "i1", InfraName: "Presse 3"}
	setupNew.Title = "Rüstzeit anlegen"
	cases["setup_detail"] = []classicCase{{"running_edit", setupRun}, {"done_readonly", setupRO}, {"new", setupNew}}
	return cases
}

type classicCase struct {
	name string
	data any
}

func TestClassicWorkContentUnchanged(t *testing.T) {
	base := loadTestTemplates(t)
	cases := classicWorkCases(t)
	pages := make([]string, 0, len(cases))
	for p := range cases {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, page := range pages {
		c, err := base.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		var out strings.Builder
		for _, cc := range cases[page] {
			var buf bytes.Buffer
			if err := c.ExecuteTemplate(&buf, "content", cc.data); err != nil {
				t.Fatalf("%s/%s: %v", page, cc.name, err)
			}
			fmt.Fprintf(&out, "===== %s =====\n%s\n", cc.name, buf.String())
		}
		got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(out.String(), "\r\n", "\n"), "/vendor/V/")
		golden := filepath.Join("testdata", "classic_work_"+page+".golden")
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
			t.Errorf("Inhalt von %s im klassischen Rahmen hat sich verändert (%s): %s", page, golden, firstDiff(w, got))
		}
	}
}

// firstDiff: Stelle des ersten Unterschieds mit etwas Umgebung.
func firstDiff(want, got string) string {
	i := 0
	for i < len(want) && i < len(got) && want[i] == got[i] {
		i++
	}
	cut := func(s string) string {
		a, b := i-80, i+80
		if a < 0 {
			a = 0
		}
		if b > len(s) {
			b = len(s)
		}
		if a > len(s) {
			a = len(s)
		}
		return s[a:b]
	}
	return fmt.Sprintf("ab Zeichen %d\n--- erwartet\n%s\n--- erhalten\n%s", i, cut(want), cut(got))
}
