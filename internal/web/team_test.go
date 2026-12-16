package web

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTeamDeptSetIncludesSubDepartments(t *testing.T) {
	depts := map[string]teamDept{
		"tech":  {name: "Technik"},
		"ih":    {name: "Instandhaltung", parent: "tech"},
		"nacht": {name: "Nachtschicht", parent: "ih"},
		"ew":    {name: "Elektrowerkstatt"},
		"vk":    {name: "Verkauf"},
		"a":     {name: "Kreis A", parent: "b"},
		"b":     {name: "Kreis B", parent: "a"},
	}
	got := teamDeptSet(depts, []string{"Instandhaltung", "Elektro"})
	for id, want := range map[string]bool{"ih": true, "nacht": true, "ew": true, "tech": false, "vk": false, "a": false, "b": false} {
		if got[id] != want {
			t.Errorf("Abteilung %s: %v, soll %v", id, got[id], want)
		}
	}
}

// Jede Vorlage mit einer Zuweisungsauswahl nutzt den gemeinsamen Baustein.
func TestAssignmentTemplatesUseTeamBlock(t *testing.T) {
	required := []string{
		"assignment_board.gohtml", "assignment_new.gohtml", "fault_detail.gohtml", "global_dashboard.gohtml",
		"infra_detail.gohtml", "kvp_detail.gohtml", "maintenance_detail.gohtml", "maintenance_plan.gohtml",
		"planner.gohtml", "plant_watch.gohtml", "project_detail.gohtml", "projects.gohtml", "task_detail.gohtml",
		"ticket_detail.gohtml", "widgets/calendar_board.gohtml", "widgets/create_wizard.gohtml",
		"widgets/energy_thresholds.gohtml", "widgets/hose_list.gohtml",
	}
	root := filepath.Join("..", "..", "web", "templates")
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".gohtml") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		src, name := string(b), filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if name == "widgets/team_all.gohtml" { // der Baustein selbst
			return nil
		}
		// die Mehrfachauswahl trägt Filter und Kennzeichen selbst; Bereich und Haken stehen an
		// jeder Stelle, die sie einbindet
		picker := strings.Contains(src, `{{template "assignee-picker"`)
		if name == "widgets/assignee_picker.gohtml" {
			for _, want := range []string{"data-team-select data-asg-source", "data-other"} {
				if !strings.Contains(src, want) {
					t.Errorf("%s: ohne %s", name, want)
				}
			}
			return nil
		}
		// eine Auswahl mit gekennzeichneten Fremden braucht den Filter am select
		for _, sel := range strings.Split(src, "<select")[1:] {
			inner, _, _ := strings.Cut(sel, "</select>")
			tag := inner[:strings.Index(inner+"<option", "<option")]
			if strings.Contains(inner, "data-other") && !strings.Contains(tag, "data-team-select") {
				t.Errorf("%s: Auswahl mit data-other ohne data-team-select: <select%.90s", name, tag)
			}
		}
		if !strings.Contains(src, "data-team-select") && !picker {
			return nil
		}
		found = append(found, name)
		wants := []string{"data-team-scope", `{{template "team-all"}}`}
		if strings.Contains(src, "data-team-select") && !picker {
			wants = append(wants, "data-other")
		}
		for _, want := range wants {
			if !strings.Contains(src, want) {
				t.Errorf("%s: Zuweisungsauswahl ohne %s", name, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range required {
		if !slices.Contains(found, name) {
			t.Errorf("%s nutzt den gemeinsamen Baustein nicht mehr", name)
		}
	}
}

// pdh-team.js: gewählte und gespeicherte Personen bleiben (Node, gespielte Browser-Teile).
func TestTeamScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-team.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "team_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
