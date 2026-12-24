package web

import (
	"os"
	"strings"
	"testing"
)

// Die Statistik-Sicht für „Stunden je Kostenstelle“ rechnet nach derselben Regel wie das PDH.
func TestTimeCostCenterGrafanaSameRule(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/458_statistics_department_sight.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	want := "c.id = " + strings.Join(strings.Fields(timeCostCenterSQL), " ")
	if !strings.Contains(strings.Join(strings.Fields(string(raw)), " "), want) {
		t.Errorf("Sicht weicht von timeCostCenterSQL ab, erwartet:\n%s", want)
	}
}
