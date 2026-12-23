package urgency

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func day(n int) time.Time { return t0.AddDate(0, 0, n) }

func ids(items []Item) string {
	var s []string
	for _, i := range items {
		s = append(s, i.ID)
	}
	return strings.Join(s, ",")
}

func TestHigh(t *testing.T) {
	for p, want := range map[string]bool{"high": true, "critical": true, "HIGH": true, " high ": true,
		"medium": false, "low": false, "": false, "urgent": false} {
		if got := High(p); got != want {
			t.Errorf("High(%q) = %v, erwartet %v", p, got, want)
		}
	}
}

func TestSortHighFirstThenDue(t *testing.T) {
	items := []Item{
		{ID: "mittel-frueh", Prio: "medium", Due: day(1)},
		{ID: "hoch-spaet", Prio: "high", Due: day(30)},
		{ID: "ohne-faellig", Prio: "low"},
		{ID: "kritisch-frueh", Prio: "critical", Due: day(2)},
		{ID: "hoch-ohne", Prio: "high"},
		{ID: "mittel-ueberfaellig", Prio: "medium", Due: day(-5)},
	}
	Sort(items, func(i Item) Item { return i })
	want := "kritisch-frueh,hoch-spaet,hoch-ohne,mittel-ueberfaellig,mittel-frueh,ohne-faellig"
	if got := ids(items); got != want {
		t.Errorf("Reihenfolge %s, erwartet %s", got, want)
	}
}

func TestSortStableByCreatedThenID(t *testing.T) {
	items := []Item{
		{ID: "c", Prio: "low", Due: day(3), Created: day(2)},
		{ID: "b", Prio: "low", Due: day(3), Created: day(1)},
		{ID: "a2", Prio: "low", Due: day(3), Created: day(1)},
		{ID: "a1", Prio: "low", Due: day(3), Created: day(1)},
	}
	Sort(items, func(i Item) Item { return i })
	if got, want := ids(items), "a1,a2,b,c"; got != want {
		t.Errorf("Reihenfolge %s, erwartet %s", got, want)
	}
	again := append([]Item(nil), items...)
	Sort(again, func(i Item) Item { return i })
	if ids(again) != ids(items) {
		t.Error("zweites Sortieren ändert die Reihenfolge")
	}
}

func TestLessIsStrictOrder(t *testing.T) {
	a := Item{ID: "x", Prio: "high", Due: day(1)}
	if Less(a, a) {
		t.Error("Less(a, a) muss falsch sein")
	}
}

func TestSortKeepsOrderOnFullTie(t *testing.T) {
	type row struct {
		n int
		i Item
	}
	rows := []row{{1, Item{}}, {2, Item{}}, {3, Item{}}}
	Sort(rows, func(r row) Item { return r.i })
	if rows[0].n != 1 || rows[1].n != 2 || rows[2].n != 3 {
		t.Errorf("bei Gleichstand muss die Reihenfolge bleiben: %v", rows)
	}
}

func TestOrderBy(t *testing.T) {
	got := OrderBy("r.priority", "r.due_date", "r.created_at", "r.id")
	want := "(COALESCE((r.priority)::text, '') IN ('high','critical')) DESC, (r.due_date) ASC NULLS LAST, (r.created_at) ASC, (r.id) ASC"
	if got != want {
		t.Errorf("OrderBy:\n%s\nerwartet:\n%s", got, want)
	}
	if got := OrderBy("", "r.due_date", "", ""); got != "(r.due_date) ASC NULLS LAST" {
		t.Errorf("ohne Priorität: %s", got)
	}
}

// Die SQL-Menge und die Go-Menge dürfen nie auseinanderlaufen.
func TestHighSQLListMatchesHigh(t *testing.T) {
	for _, p := range []string{"high", "critical"} {
		if !High(p) || !strings.Contains(highSQLList, "'"+p+"'") {
			t.Errorf("%s fehlt in Go oder SQL", p)
		}
	}
	if strings.Count(highSQLList, "'")/2 != 2 {
		t.Errorf("SQL-Liste hat zusätzliche Werte: %s", highSQLList)
	}
}

func TestChooseExplicitWins(t *testing.T) {
	def := OrderBy("r.priority", "r.due_date", "r.created_at", "r.id")
	if got := Choose("r.title ASC", def); got != "r.title ASC" {
		t.Errorf("Spaltenkopf muss gewinnen, bekam %s", got)
	}
	if got := Choose("  ", def); got != def {
		t.Errorf("ohne Wahl gilt die Dringlichkeit, bekam %s", got)
	}
}
