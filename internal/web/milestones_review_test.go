package web

// Befunde der Prüfung zu Meilensteine Paket 3: Quelltext- und Skript-Wächter.

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// funcBody: Quelltext einer Funktion bis zur nächsten.
func funcBody(t *testing.T, file, name string) string {
	t.Helper()
	src := readStatic(t, file)
	m := regexp.MustCompile(`(?s)\nfunc (\([^)]*\) )?` + name + `\(.*?\n}\n`).FindString(src)
	if m == "" {
		t.Fatalf("%s: %s fehlt", file, name)
	}
	return m
}

// Freigabe, Sicht und Meilensteine der Folie kommen aus einer Abfrage: eine zurückgenommene
// Freigabe darf nicht zwischen Prüfung und Laden fallen.
func TestMilestonesSlideSingleQuery(t *testing.T) {
	body := funcBody(t, "milestones_board.go", "milestonesSlide")
	if n := strings.Count(body, "h.db.Query"); n != 1 {
		t.Errorf("milestonesSlide fragt %d-mal ab statt einmal", n)
	}
}

// Tabelle im PDF und Prüfstand der Freigabe stammen aus demselben Lesen.
func TestProjectMilestonesReadOnce(t *testing.T) {
	if body := funcBody(t, "protocol_project.go", "projectMilestoneData"); strings.Contains(body, "msSnapshot(ctx") {
		t.Error("projectMilestoneData liest die Meilensteine ein zweites Mal")
	}
}

func TestSlideMilestonesFreshOnShow(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node fehlt")
	}
	out, err := exec.Command(node, filepath.Join("testdata", "slide_ms_dom.js"), "../../web/static/ui/pdh-slides.js").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// Das Projektfeld steht im Formular auch dann, wenn die Folienart erst gewechselt wird.
func TestSlideFormProjectFieldOnKindChange(t *testing.T) {
	src := readStatic(t, "../../web/templates/terminal_slide_form.gohtml")
	if !regexp.MustCompile(`\{\{if or \.NewFrame \(eq \.Slide\.Kind "milestones"\)\}\}\s*<div data-sf-kind="milestones"`).MatchString(src) {
		t.Error("Projektfeld fehlt beim Wechsel der Folienart")
	}
}
