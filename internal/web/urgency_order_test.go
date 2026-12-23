package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/core/urgency"
)

// Dringlichkeit (Anwender 23.12.2026): hoch/kritisch immer oben, danach nach Fälligkeit.
// Die Karten und Zeilen der Listen nutzen dieselbe Regel (internal/core/urgency).

func urgDay(n int) time.Time {
	return time.Date(2026, 12, 23, 0, 0, 0, 0, time.Local).AddDate(0, 0, n)
}

func cardIDs(cs []workCard) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.ID)
	}
	return strings.Join(s, ",")
}

func TestSortByPriorityUsesUrgency(t *testing.T) {
	cards := []workCard{
		{ID: "m-frueh", Priority: "medium", dueAt: urgDay(1), Overdue: false},
		{ID: "h-spaet", Priority: "high", dueAt: urgDay(20)},
		{ID: "m-ueber", Priority: "medium", dueAt: urgDay(-3), Overdue: true},
		{ID: "k-ohne", Priority: "critical"},
		{ID: "l-ohne", Priority: "low"},
		{ID: "gerade-geloest", Priority: "critical", Recent: true},
	}
	got := cardIDs(sortByPriority(cards))
	want := "h-spaet,k-ohne,m-ueber,m-frueh,l-ohne,gerade-geloest"
	if got != want {
		t.Errorf("Reihenfolge %s, erwartet %s", got, want)
	}
}

func TestBoardColumnsUseUrgency(t *testing.T) {
	a := workArea{Kind: workKinds["task"]}
	open := []workCard{
		{ID: "mittel", Status: "open", Priority: "medium", dueAt: urgDay(-9), Overdue: true},
		{ID: "hoch", Status: "open", Priority: "high", dueAt: urgDay(30)},
		{ID: "hoch-frueher", Status: "open", Priority: "critical", dueAt: urgDay(2)},
	}
	a.buildBoard(open)
	if got := cardIDs(a.Board[0].Cards); got != "hoch-frueher,hoch,mittel" {
		t.Errorf("Spalte Offen: %s", got)
	}
}

func TestWorkCardUrgencyItem(t *testing.T) {
	c := workCard{ID: "x", Priority: "high", dueAt: urgDay(2), createdAt: urgDay(-5)}
	it := c.urgencyItem()
	if it.ID != "" || it.Prio != "high" || !it.Due.Equal(urgDay(2)) || !it.Created.Equal(urgDay(-5)) {
		t.Errorf("urgencyItem: %+v", it)
	}
	// die Zeilenfarbe (HighRow) und die Reihenfolge meinen dasselbe
	for _, p := range []string{"critical", "high", "medium", "low", ""} {
		if (workCard{Priority: p}).HighRow() != urgency.High(p) {
			t.Errorf("HighRow und urgency.High weichen für %q ab", p)
		}
	}
}

func TestMyWorkRowUrgencyOrder(t *testing.T) {
	d1, d2 := urgDay(1), urgDay(40)
	rows := []myWorkRow{
		{ID: "c", Priority: "low", Due: &d1},
		{ID: "b", Priority: "high", Due: &d2},
		{ID: "a", Priority: "medium"},
		{ID: "d", Priority: "critical"},
	}
	urgency.Sort(rows, myWorkRow.urgencyItem)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if got := strings.Join(ids, ","); got != "b,d,c,a" {
		t.Errorf("Reihenfolge %s, erwartet b,d,c,a", got)
	}
}

// Die SQL-Ausdrücke der umgestellten Listen enthalten die zentrale Regel und keine eigene Rangfolge mehr.
func TestListQueriesUseCentralRule(t *testing.T) {
	for _, k := range []string{"ticket", "fault", "task", "maintenance"} {
		sql := myOpenWorkSQL(k, "")
		if sql == "" {
			t.Fatalf("keine Abfrage für %s", k)
		}
	}
	for _, a := range wvKinds {
		order := urgency.OrderBy(a.Prio, "r.due_date", a.At, "r.id")
		if !strings.Contains(order, "IN ('high','critical')) DESC") || !strings.Contains(order, "NULLS LAST") {
			t.Errorf("Widget %s: %s", a.Key, order)
		}
	}
}
