package web

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Das Grafana-Dashboard „Stunden je Kostenstelle“ rechnet nach derselben Regel wie das PDH.
func TestTimeCostCenterGrafanaSameRule(t *testing.T) {
	raw, err := os.ReadFile("../../grafana/provisioning/dashboards/pdh-overview.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				RawSQL string `json:"rawSql"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	want := "c.id = " + strings.Join(strings.Fields(timeCostCenterSQL), " ")
	for _, p := range d.Panels {
		if p.Title == "Stunden je Kostenstelle" {
			if len(p.Targets) != 1 || !strings.Contains(p.Targets[0].RawSQL, want) {
				t.Errorf("Dashboard-Abfrage weicht von timeCostCenterSQL ab, erwartet:\n%s", want)
			}
			return
		}
	}
	t.Error("Panel „Stunden je Kostenstelle“ fehlt")
}
