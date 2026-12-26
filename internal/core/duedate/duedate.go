// Package duedate ist die eine Regel „Fälligkeiten nur an Arbeitstagen“ (Entwurf
// 2026-12-26-faelligkeit-arbeitstage-design.md) für Tickets, Aufgaben und Wartung.
//
// Vorverlegt wird auf den letzten Arbeitstag davor, an dem auch die zuständige Person da ist; läge der vor
// heute, gilt der nächste mögliche Arbeitstag ab heute. Der gerechnete Tag bleibt in due_shifts erhalten.
// Störungen und Maschinenstillstand sind ausgenommen (Exempt).
package duedate

import (
	"context"
	"fmt"
	"time"

	"pdh/internal/core/workdays"
)

// Gründe, aus denen ein Tag nicht geht.
const (
	Weekend = "weekend"
	Holiday = "holiday" // Feiertag oder Betriebsruhe (Name nennt sie)
	Absence = "absence"
)

// maxAway: Ist die Person ab heute noch länger als so viele Arbeitstage weg, gilt der nächste allgemeine
// Arbeitstag und es wird zum Umverteilen geraten.
const maxAway = 5

const iso = "2006-01-02"

// Day: Kalendertag von t in Ortszeit, 0 Uhr. Gilt auch für DATE-Spalten (pgx: Mitternacht UTC), solange die
// Ortszeit östlich von UTC liegt.
func Day(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// OnDay: t (Ortszeit) auf den Tag day verlegt, die Uhrzeit bleibt.
func OnDay(t, day time.Time) time.Time {
	t = t.Local()
	return time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.Local)
}

type span struct {
	from, to           string
	halfStart, halfEnd bool
}

// absent: ganztägig abwesend am Tag d (ein halber Tag zählt als Arbeitstag).
func (s span) absent(d string) bool {
	if d < s.from || d > s.to {
		return false
	}
	return !(d == s.from && s.halfStart) && !(d == s.to && s.halfEnd)
}

// Calendar: freie Tage und genehmigte Abwesenheiten eines Zeitraums.
type Calendar struct {
	free   map[string]string
	absent map[string][]span
}

// Load liest freie Tage und die Abwesenheiten von people (nil = aller) für from–to.
func Load(ctx context.Context, q Querier, from, to time.Time, people []string) (*Calendar, error) {
	free, err := workdays.FreeDaysQ(ctx, q, from, to)
	if err != nil {
		return nil, err
	}
	c := &Calendar{free: free, absent: map[string][]span{}}
	if people != nil && len(people) == 0 {
		return c, nil
	}
	rows, err := q.Query(ctx, `SELECT user_id::text, start_date::text, end_date::text, half_start, half_end FROM absences
		WHERE status = 'approved' AND end_date >= $1::date AND start_date <= $2::date
		  AND ($3::text[] IS NULL OR user_id::text = ANY($3))`, from.Format(iso), to.Format(iso), people)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		var s span
		if err := rows.Scan(&u, &s.from, &s.to, &s.halfStart, &s.halfEnd); err != nil {
			return nil, err
		}
		c.absent[u] = append(c.absent[u], s)
	}
	return c, rows.Err()
}

// general: Grund, aus dem der Tag für alle frei ist ("" = Arbeitstag).
func (c *Calendar) general(d time.Time) (string, string) {
	switch d.Weekday() {
	case time.Saturday:
		return Weekend, "Samstag"
	case time.Sunday:
		return Weekend, "Sonntag"
	}
	if n, ok := c.free[d.Format(iso)]; ok {
		return Holiday, n
	}
	return "", ""
}

// allAway: alle Personen fehlen (ohne Person: nie).
func (c *Calendar) allAway(d time.Time, people []string) bool {
	if len(people) == 0 {
		return false
	}
	day := d.Format(iso)
next:
	for _, p := range people {
		for _, s := range c.absent[p] {
			if s.absent(day) {
				continue next
			}
		}
		return false
	}
	return true
}

// Reason: warum an d nichts fällig sein soll ("" = geht). name nur bei Wochenende und Feiertag.
func (c *Calendar) Reason(d time.Time, people []string) (reason, name string) {
	if r, n := c.general(d); r != "" {
		return r, n
	}
	if c.allAway(d, people) {
		return Absence, ""
	}
	return "", ""
}

// Result: gerechneter Tag, gesetzter Tag und Grund (vom gerechneten Tag).
type Result struct {
	Planned, Day time.Time
	Reason, Name string
	Away         bool // Person länger weg: umverteilen
}

// Shifted: der Termin wird verlegt.
func (r Result) Shifted() bool { return !r.Day.Equal(r.Planned) }

// Resolve: der Tag, auf den ein für planned gerechneter Termin fällt. Vor today wird nichts verlegt, was
// schon überfällig ist (planned < today bleibt).
func (c *Calendar) Resolve(planned time.Time, people []string, today time.Time) Result {
	planned, today = Day(planned), Day(today)
	res := Result{Planned: planned, Day: planned}
	res.Reason, res.Name = c.Reason(planned, people)
	if res.Reason == "" || planned.Before(today) {
		return res
	}
	for d := planned; !d.Before(today); d = d.AddDate(0, 0, -1) {
		if r, _ := c.Reason(d, people); r == "" {
			res.Day = d
			return res
		}
	}
	// davor geht nichts mehr: ab heute vorwärts
	away, first := 0, time.Time{}
	d := today
	for i := 0; i < 800; i, d = i+1, d.AddDate(0, 0, 1) {
		if r, _ := c.general(d); r != "" {
			continue
		}
		if first.IsZero() {
			first = d
		}
		if !c.allAway(d, people) {
			res.Day = d
			return res
		}
		if away++; away > maxAway {
			res.Day, res.Away = first, true
			return res
		}
	}
	return res
}

// window: Zeitraum, den Resolve für diesen Termin braucht.
func window(day, today time.Time) (time.Time, time.Time) {
	from, to := Day(today), Day(day)
	if to.Before(from) {
		from = to.AddDate(0, 0, -60)
		to = Day(today)
	}
	return from, to.AddDate(0, 0, 400)
}

// Resolve lädt den nötigen Kalender und rechnet.
func Resolve(ctx context.Context, q Querier, day time.Time, people []string, now time.Time) (Result, error) {
	from, to := window(day, now)
	c, err := Load(ctx, q, from, to, nonNil(people))
	if err != nil {
		return Result{Planned: Day(day), Day: Day(day)}, err
	}
	return c.Resolve(day, people, now), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// FreeDayError: von Hand auf einen Tag gelegt, an dem nichts fällig sein soll.
type FreeDayError struct {
	Day, Suggest time.Time
	Reason, Name string
}

// Error nennt nie Art oder Grund der Abwesenheit.
func (e *FreeDayError) Error() string {
	d := e.Day.Format("02.01.2006")
	var s string
	switch e.Reason {
	case Weekend:
		s = fmt.Sprintf("Der %s ist ein %s.", d, e.Name)
	case Holiday:
		s = fmt.Sprintf("Der %s ist frei (%s).", d, e.Name)
	default:
		s = fmt.Sprintf("Am %s ist die zuständige Person nicht da.", d)
	}
	if e.Suggest.Before(e.Day) {
		return s + " Letzter Arbeitstag davor: " + e.Suggest.Format("02.01.2006") + "."
	}
	return s + " Nächster Arbeitstag: " + e.Suggest.Format("02.01.2006") + "."
}

// Check: nil, wenn an day etwas fällig sein kann, sonst *FreeDayError mit Vorschlag.
func Check(ctx context.Context, q Querier, day time.Time, people []string, now time.Time) (*FreeDayError, error) {
	day = Day(day)
	today := Day(now)
	if day.Before(today) { // rückdatiert: Vorschlag ist der Arbeitstag davor
		today = day.AddDate(0, 0, -30)
	}
	res, err := Resolve(ctx, q, day, people, today)
	if err != nil || res.Reason == "" || !res.Shifted() {
		return nil, err
	}
	return &FreeDayError{Day: day, Suggest: res.Day, Reason: res.Reason, Name: res.Name}, nil
}
