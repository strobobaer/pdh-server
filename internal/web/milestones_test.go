package web

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestMilestoneState(t *testing.T) {
	today := "2026-12-16"
	cases := []struct {
		name, stored, planned, forecast, reached, want string
	}{
		{"offen in der Zukunft", msOpen, "2027-01-10", "", "", msOpen},
		{"Termin vorbei, nicht erreicht = verpasst", msOpen, "2026-12-01", "", "", msMissed},
		{"Prognose in der Zukunft = in Gefahr", msOpen, "2026-12-01", "2026-12-30", "", msAtRisk},
		{"Prognose später als geplant = in Gefahr", msOpen, "2027-01-10", "2027-02-01", "", msAtRisk},
		{"gespeichert in Gefahr bleibt", msAtRisk, "2027-01-10", "", "", msAtRisk},
		{"erreicht bleibt erreicht", msReached, "2026-12-01", "", "2026-12-10", msReached},
		{"entfällt wird nie verpasst", msDropped, "2026-12-01", "", "", msDropped},
		{"Prognose vorbei = verpasst", msOpen, "2027-01-10", "2026-12-15", "", msMissed},
	}
	for _, c := range cases {
		if got := milestoneState(c.stored, c.planned, c.forecast, c.reached, today); got != c.want {
			t.Errorf("%s: %s, erwartet %s", c.name, got, c.want)
		}
	}
}

func TestMilestoneParseDate(t *testing.T) {
	if _, ok := parseMsDate("2026-12-31"); !ok {
		t.Error("gültiges Datum abgelehnt")
	}
	for _, bad := range []string{"", "31.13.2026", "2026-02-30", "morgen"} {
		if _, ok := parseMsDate(bad); ok && bad != "" {
			t.Errorf("%q hätte abgelehnt werden müssen", bad)
		}
	}
}

func TestTimelineSettings(t *testing.T) {
	if timelineMonths("3") != 3 || timelineMonths("12") != 12 || timelineMonths("99") != 6 || timelineMonths("") != 6 {
		t.Error("timelineMonths")
	}
	id := "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	if got := timelineScope("mine, " + id + ",x'; DROP,mine"); got != "mine,"+id {
		t.Errorf("timelineScope: %q", got)
	}
	if timelineScope("") != "" {
		t.Error("leere Auswahl muss leer bleiben")
	}
}

// Die Schreibwege der Meilensteine haben Rechte-Regeln: Bearbeiten für Anlegen/Ändern/Reihenfolge,
// Bereichsadministrator zum Löschen; der Status-Weg prüft Bearbeiten oder Verantwortung selbst.
func TestMilestoneGateRules(t *testing.T) {
	p := "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	m := "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"
	for path, want := range map[string]string{
		"/projects/" + p + "/milestones":                  "projects.edit",
		"/projects/" + p + "/milestones/" + m:             "projects.edit",
		"/projects/" + p + "/milestones/" + m + "/move":   "projects.edit",
		"/projects/" + p + "/milestones/" + m + "/delete": "projects.admin",
	} {
		_, perm, refType, _, ok := matchGate(http.MethodPost, path)
		if !ok || perm != want || refType != "project" {
			t.Errorf("POST %s: Regel gefunden=%v, Recht %q (%s), erwartet %q", path, ok, perm, refType, want)
		}
	}
}

// Ablauf des Info-Fensters (Maus, Tastatur, Berührung) – Logik in pdh-mstl.js, geprüft mit Node.
func TestMstlScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-mstl.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "mstl_logic.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// Wächter: Jeder Schreibweg der Meilensteine geht durch msWriteGate (Spiegel, Wartung, Sicht) und prüft
// danach selbst das Bearbeiten-Recht (oder, beim Status, die Verantwortung); jeder Lesweg durch msReadGate.
// Jede POST-Route unter /milestones hat eine Rechte-Regel oder ist ausdrücklich der Status-Weg.
func TestMilestoneHandlersGuarded(t *testing.T) {
	b, err := os.ReadFile("milestones.go")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := os.ReadFile("project_plan.go")
	if err != nil {
		t.Fatal(err)
	}
	board, err := os.ReadFile("milestones_board.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b) + "\n" + string(plan) + "\n" + string(board)
	body := func(name string) string {
		i := strings.Index(src, "func (h *Handler) "+name+"(")
		if i < 0 {
			t.Fatalf("%s fehlt", name)
		}
		rest := src[i+10:]
		if j := strings.Index(rest, "\nfunc "); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	for name, right := range map[string]string{
		"MilestoneCreateWeb": "mayEditMilestones(", "MilestoneUpdateWeb": "mayEditMilestones(", "MilestoneMoveWeb": "mayEditMilestones(",
		"MilestoneStatusWeb": "mayEditMilestones(", "MilestoneDeleteWeb": "mayAdminMilestones(",
		"MilestoneTasksWeb": "mayEditMilestones(", // project_plan.go
		"MilestoneBoardWeb": "mayEditMilestones(", // milestones_board.go
	} {
		fb := body(name)
		if !strings.Contains(fb, "h.msWriteGate(w, r, ") || !strings.Contains(fb, right) {
			t.Errorf("%s: ohne msWriteGate oder %s", name, right)
		}
	}
	for _, name := range []string{"MilestonesPaneWeb", "MilestoneBriefWeb"} {
		if !strings.Contains(body(name), "h.msReadGate(w, r, ") {
			t.Errorf("%s: ohne msReadGate", name)
		}
	}
	h, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`r\.Post\("(/projects/\{id\}/milestones[^"]*)"`).FindAllStringSubmatch(string(h), -1)
	if len(routes) != 7 {
		t.Fatalf("%d Schreibrouten der Meilensteine statt 7", len(routes))
	}
	for _, m := range routes {
		path := strings.NewReplacer("{id}", "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "{mid}", "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c").Replace(m[1])
		if _, _, _, _, ok := matchGate(http.MethodPost, path); !ok && !strings.HasSuffix(path, "/status") {
			t.Errorf("POST %s hat keine Rechte-Regel", m[1])
		}
	}
}
