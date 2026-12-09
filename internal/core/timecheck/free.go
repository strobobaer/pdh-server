package timecheck

import (
	"context"
	"sort"
	"time"
)

// Interval: eine belegte oder freie Strecke [Start, End); Open = bis offen (laufend, End ist dann leer).
type Interval struct {
	Start, End time.Time
	Open       bool
	Kind       string // "entry", "running", "terminal"; bei Lücken ""
}

// Busy: belegte Strecken der Person in [from, to) nach genau der Regel des Auslösers (readBusy ohne
// eigene Zeile und mit laufenden Zeiten). Für die Anzeige freier Zeit – der Auslöser bleibt letzte Instanz.
func Busy(ctx context.Context, q Querier, userID string, from, to time.Time) ([]Interval, error) {
	end := to
	raw, err := readBusy(ctx, q, userID, "", from, &end, false)
	if err != nil {
		return nil, err
	}
	out := make([]Interval, 0, len(raw))
	for _, b := range raw {
		iv := Interval{Start: b.Start, End: b.End}
		switch b.Kind {
		case busyRunning:
			iv.Kind, iv.Open, iv.End = "running", true, time.Time{}
		case busyTerminal:
			iv.Kind, iv.Open, iv.End = "terminal", true, time.Time{}
		default:
			iv.Kind = "entry"
		}
		out = append(out, iv)
	}
	return out, nil
}

// FreeGaps: Lücken in [from, to) zwischen den (zusammengefassten) belegten Strecken, jede mindestens min
// lang. Eine offene Strecke belegt bis to.
func FreeGaps(busy []Interval, from, to time.Time, min time.Duration) []Interval {
	if !to.After(from) {
		return nil
	}
	type iv struct{ s, e time.Time }
	occ := make([]iv, 0, len(busy))
	for _, b := range busy {
		s, e := b.Start, b.End
		if b.Open {
			e = to
		}
		if s.Before(from) {
			s = from
		}
		if e.After(to) {
			e = to
		}
		if e.After(s) {
			occ = append(occ, iv{s, e})
		}
	}
	sort.Slice(occ, func(i, j int) bool { return occ[i].s.Before(occ[j].s) })
	var out []Interval
	cursor := from
	add := func(a, b time.Time) {
		if b.Sub(a) >= min && b.After(a) {
			out = append(out, Interval{Start: a, End: b})
		}
	}
	for _, o := range occ {
		if o.s.After(cursor) {
			add(cursor, o.s)
		}
		if o.e.After(cursor) {
			cursor = o.e
		}
	}
	if to.After(cursor) {
		add(cursor, to)
	}
	return out
}
