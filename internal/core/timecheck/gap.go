package timecheck

import (
	"context"
	"sort"
	"time"

	"pdh/pkg/database"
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

// longestGap: aus dem gewünschten Bereich [ws, we) die längste zusammenhängende freie Strecke, bei gleicher
// Länge die späteste. Mindestlänge wie bei latestGap: 1 Minute, bei einem kürzeren gewünschten Bereich dessen
// Länge. Gibt es keine, ok = false.
func longestGap(ws, we time.Time, busy []busyIv) (gs, ge time.Time, ok bool) {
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
	var best time.Duration
	consider := func(a, b time.Time) {
		// >= : bei gleicher Länge gewinnt die spätere Strecke (Durchlauf von vorn nach hinten)
		if l := b.Sub(a); l >= minLen && l >= best {
			gs, ge, ok, best = a, b, true, l
		}
	}
	cursor := ws // Beginn der nächsten freien Strecke
	for _, o := range occ {
		if o.s.After(cursor) {
			consider(cursor, o.s)
		}
		if o.e.After(cursor) {
			cursor = o.e
		}
	}
	if we.After(cursor) {
		consider(cursor, we)
	}
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	return gs, ge, true
}

// fitEdit passt eine von der Person korrigierte Zeit [s, e) in die freie Zeit der Person ein (Modus FitEdit).
// Die Person ist schon gesperrt (Create, Change). Belegungen wie im Auslöser, die eigene Zeile (excludeID)
// ausgenommen.
//   - Abgeschlossen: die längste freie Strecke im gewünschten Bereich (longestGap; wird Frage F4 mit „späteste“
//     beantwortet, steht hier latestGap). Nichts frei → *database.Refusal mit msgNoGap und der ersten Belegung.
//     Eine leere Zeit (Ende = Beginn) belegt nichts und bleibt.
//   - Laufend (e == nil): Eine andere laufende Zeit oder laufende Terminal-Arbeit der Person lehnt ab (nie zwei
//     laufende Zeiten). Sonst beginnt die Zeit nach dem spätesten Ende der Belegungen ab s, wenn bis jetzt
//     mindestens 1 Minute frei bleibt, sonst Ablehnung.
//
// shortened = die gebuchte Strecke weicht von der gewünschten ab (eingepasst).
func fitEdit(ctx context.Context, q Querier, userID, actorID, excludeID string, s time.Time, e *time.Time) (gs time.Time, ge *time.Time, shortened bool, err error) {
	if e != nil && !e.After(s) {
		return s, e, false, nil
	}
	busy, err := readBusy(ctx, q, userID, excludeID, s, e, false)
	if err != nil {
		return s, e, false, err
	}
	if len(busy) == 0 {
		return s, e, false, nil
	}
	refuse := func(b busyIv) (time.Time, *time.Time, bool, error) {
		msg, err := overlapText(ctx, q, userID, actorID, b)
		if err != nil {
			return s, e, false, err
		}
		return s, e, false, &database.Refusal{Msg: msgNoGap + " " + msg}
	}
	if e != nil {
		a, b, ok := longestGap(s, *e, busy)
		if !ok {
			return refuse(busy[0])
		}
		return a, &b, !a.Equal(s) || !b.Equal(*e), nil
	}
	// laufend: alle Belegungen, die nach s enden (readBusy mit offenem Ende) – auch eine in der Zukunft
	// beginnende Buchung, denn die laufende Zeit belegt ab ihrem Beginn alles
	last := busy[0]
	for _, b := range busy {
		if b.End.Equal(farFuture) {
			return refuse(b)
		}
		if b.End.After(last.End) {
			last = b
		}
	}
	start := trunc(last.End)
	if start.Before(s) { // kann nicht sein (readBusy liefert nur Enden nach s), sicher ist sicher
		start = s
	}
	if time.Now().Sub(start) < time.Minute {
		return refuse(last)
	}
	return start, nil, !start.Equal(s), nil
}
