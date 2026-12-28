package assignees

import (
	"os"
	"strings"
	"testing"
)

func TestReconcile(t *testing.T) {
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		name, stored, list string
		single             *string
		want               string
	}{
		{"nur Liste", "a,b", "b,a", nil, "b,a"},
		{"Hauptperson unverändert", "a,b", "b,c", str("a"), "b,c"},
		{"Angaben einig", "a,b", "c,a", str("C"), "c,a"},
		{"neue Hauptperson, gelesene Liste", "a,b", "a,b", str("c"), "c,b"},
		{"weitere wird Hauptperson", "a,b,c", "a,b,c", str("b"), "b,c"},
		{"neue Hauptperson, bisherige bewusst weiter hinten", "a,b", "b,a", str("c"), "c,b,a"},
		{"Hauptperson geleert", "a,b", "a,b", str(""), "b"},
		{"alles geleert", "a", "", str(""), ""},
		{"Liste geleert, Hauptperson unverändert", "a,b", "", str("a"), ""},
		{"neuer Vorgang", "", "a,b", str("c"), "c,a,b"},
	} {
		split := func(s string) IDs { return Normalize(strings.Split(s, ",")) }
		got := Reconcile(split(c.stored), split(c.list), c.single)
		if got == nil || strings.Join(got, ",") != c.want {
			t.Errorf("%s: %v, erwartet %s", c.name, got, c.want)
		}
	}
	if Reconcile([]string{"a"}, nil, str("b")) != nil {
		t.Error("ohne Liste gilt nur die Einzelangabe")
	}
}

// Migration 544 sperrt die Ursprungstabellen, bevor sie die Zuständigen übernimmt.
func TestMigration544LocksFirst(t *testing.T) {
	b, err := os.ReadFile("../../../migrations/544_record_assignees_more.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	lock := strings.Index(string(b), "LOCK TABLE maintenance_plans, maintenance_tasks, setup_times, projects, it_assets IN SHARE ROW EXCLUSIVE MODE;")
	if lock < 0 || lock > strings.Index(string(b), "INSERT INTO record_assignees") {
		t.Errorf("Sperre fehlt oder steht nach der Übernahme (%d)", lock)
	}
}
