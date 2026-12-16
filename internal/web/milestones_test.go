package web

import (
	"net/http"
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
