package duedate

import (
	"strings"
	"testing"
	"time"
)

func d(s string) time.Time {
	t, err := time.ParseInLocation(iso, s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

// 2027: 01.01. (Neujahr) ist ein Freitag, 04.01. ein Montag.
func cal(absent map[string][]span, free ...string) *Calendar {
	c := &Calendar{free: map[string]string{"2027-01-01": "Neujahr"}, absent: absent, until: d("2027-12-31")}
	for _, f := range free {
		c.free[f] = "Betriebsruhe"
	}
	return c
}

func vacation(from, to string) []span { return []span{{from: from, to: to}} }

func TestResolve(t *testing.T) {
	today := d("2026-12-28") // Montag
	a := map[string][]span{"a": vacation("2027-01-11", "2027-01-15")}
	for _, c := range []struct {
		name, planned, want, reason string
		cal                         *Calendar
		people                      []string
		today                       time.Time
		away                        bool
	}{
		{name: "Arbeitstag bleibt", planned: "2027-01-05", want: "2027-01-05", cal: cal(nil)},
		{name: "Samstag", planned: "2027-01-09", want: "2027-01-08", reason: Weekend, cal: cal(nil)},
		{name: "Sonntag", planned: "2027-01-10", want: "2027-01-08", reason: Weekend, cal: cal(nil)},
		{name: "Feiertag", planned: "2027-01-01", want: "2026-12-31", reason: Holiday, cal: cal(nil)},
		{name: "Betriebsruhe", planned: "2027-01-06", want: "2027-01-04", reason: Holiday, cal: cal(nil, "2027-01-05", "2027-01-06")},
		{name: "Abwesenheit", planned: "2027-01-13", want: "2027-01-08", reason: Absence, cal: cal(a), people: []string{"a"}},
		{name: "halber erster Tag zählt", planned: "2027-01-13", want: "2027-01-11", reason: Absence,
			cal: cal(map[string][]span{"a": {{from: "2027-01-11", to: "2027-01-15", halfStart: true}}}), people: []string{"a"}},
		{name: "halber Einzeltag", planned: "2027-01-13", want: "2027-01-13",
			cal: cal(map[string][]span{"a": {{from: "2027-01-13", to: "2027-01-13", halfEnd: true}}}), people: []string{"a"}},
		{name: "einer von zweien da", planned: "2027-01-13", want: "2027-01-13", cal: cal(a), people: []string{"a", "b"}},
		{name: "beide weg", planned: "2027-01-13", want: "2027-01-11", reason: Absence, people: []string{"a", "b"},
			cal: cal(map[string][]span{"a": a["a"], "b": vacation("2027-01-12", "2027-01-20")})}, // 11.01. ist b noch da
		{name: "ohne Person keine Abwesenheit", planned: "2027-01-13", want: "2027-01-13", cal: cal(a)},
		{name: "heute frei: vorwärts", planned: "2027-01-02", want: "2027-01-04", reason: Weekend, cal: cal(nil), today: d("2027-01-02")},
		{name: "kurz weg: erster Tag danach", planned: "2027-01-12", want: "2027-01-18", reason: Absence,
			cal: cal(a), people: []string{"a"}, today: d("2027-01-11")},
		{name: "lange weg: allgemeiner Arbeitstag", planned: "2027-01-12", want: "2027-01-11", reason: Absence,
			cal: cal(map[string][]span{"a": vacation("2027-01-11", "2027-03-31")}), people: []string{"a"}, today: d("2027-01-11"), away: true},
		{name: "überfällig bleibt", planned: "2026-12-26", want: "2026-12-26", reason: Weekend, cal: cal(nil)},
	} {
		now := today
		if !c.today.IsZero() {
			now = c.today
		}
		got := c.cal.Resolve(d(c.planned), c.people, now)
		if !got.Day.Equal(d(c.want)) || got.Reason != c.reason || got.Away != c.away {
			t.Errorf("%s: %s reason=%q away=%v, erwartet %s reason=%q away=%v", c.name, got.Day.Format(iso), got.Reason, got.Away,
				c.want, c.reason, c.away)
		}
	}
}

func TestOnDayKeepsClock(t *testing.T) {
	old := time.Date(2027, 3, 29, 14, 30, 0, 0, time.Local) // nach der Zeitumstellung
	got := OnDay(old, d("2027-03-26"))
	if got.Format("2006-01-02 15:04") != "2027-03-26 14:30" {
		t.Fatal(got)
	}
}

func TestFreeDayMessage(t *testing.T) {
	for _, c := range []struct {
		e    FreeDayError
		want string
	}{
		{FreeDayError{Day: d("2027-01-01"), Suggest: d("2026-12-31"), Reason: Holiday, Name: "Neujahr"},
			"Der 01.01.2027 ist frei (Neujahr). Letzter Arbeitstag davor: 31.12.2026."},
		{FreeDayError{Day: d("2027-01-02"), Suggest: d("2027-01-04"), Reason: Weekend, Name: "Samstag"},
			"Der 02.01.2027 ist ein Samstag. Nächster Arbeitstag: 04.01.2027."},
		{FreeDayError{Day: d("2027-01-13"), Suggest: d("2027-01-08"), Reason: Absence},
			"Am 13.01.2027 ist die zuständige Person nicht da. Letzter Arbeitstag davor: 08.01.2027."},
	} {
		if got := c.e.Error(); got != c.want {
			t.Errorf("%q", got)
		}
	}
	if strings.Contains((&FreeDayError{Day: d("2027-01-13"), Reason: Absence}).Error(), "Urlaub") {
		t.Error("Art der Abwesenheit darf nicht genannt werden")
	}
}
