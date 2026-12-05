package timecheck

import (
	"context"
	"sort"
	"time"
)

// latestGap: aus dem gewünschten Bereich [ws, we) die späteste zusammenhängende freie Strecke
// (am Ende beginnend rückwärts), die mindestens 1 Minute lang ist – bei einem kürzeren
// gewünschten Bereich mindestens dessen Länge. Gibt es keine, ok = false.
func latestGap(ws, we time.Time, busy []busyIv) (gs, ge time.Time, ok bool) {
	want := we.Sub(ws)
	if want <= 0 {
		return time.Time{}, time.Time{}, false
	}
	minLen := time.Minute
	if want < minLen {
		minLen = want
	}
	type iv struct{ s, e time.Time }
	var occ []iv
	for _, b := range busy {
		s, e := b.Start, b.End
		if s.Before(ws) {
			s = ws
		}
		if e.After(we) {
			e = we
		}
		if e.After(s) {
			occ = append(occ, iv{s, e})
		}
	}
	sort.Slice(occ, func(i, j int) bool { return occ[i].s.Before(occ[j].s) })
	// von hinten: Ende der freien Strecke wandert zurück, sobald eine Belegung hineinragt
	cursor := we
	merged := occ[:0:0]
	for _, o := range occ { // zusammenfassen
		if n := len(merged); n > 0 && !o.s.After(merged[n-1].e) {
			if o.e.After(merged[n-1].e) {
				merged[n-1].e = o.e
			}
			continue
		}
		merged = append(merged, o)
	}
	for i := len(merged) - 1; i >= -1; i-- {
		lower := ws
		if i >= 0 {
			lower = merged[i].e
		}
		if cursor.Sub(lower) >= minLen {
			return lower, cursor, true
		}
		if i >= 0 {
			cursor = merged[i].s
		}
	}
	return time.Time{}, time.Time{}, false
}

// fit sucht für [s, e) die späteste freie Lücke. Ohne Ende (läuft) gibt es nichts zu kürzen: ist
// die Strecke ab dem Beginn belegt, ist ok = false, sonst bleibt alles, wie es ist.
func fit(ctx context.Context, q Querier, userID, excludeID string, s time.Time, e *time.Time, skipRunning bool) (gs time.Time, ge *time.Time, shortened, ok bool, err error) {
	busy, err := readBusy(ctx, q, userID, excludeID, s, e, skipRunning)
	if err != nil {
		return
	}
	if e == nil {
		return s, nil, false, len(busy) == 0, nil
	}
	a, b, found := latestGap(s, *e, busy)
	if !found {
		return s, e, false, false, nil
	}
	return a, &b, b.Sub(a) < e.Sub(s), true, nil
}
