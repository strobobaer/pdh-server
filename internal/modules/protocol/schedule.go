package protocol

import "time"

// Häufigkeiten und Zeiträume der Zeitplan-Regeln.
const (
	FreqDaily   = "daily"
	FreqWeekly  = "weekly"
	FreqMonthly = "monthly"

	PeriodDay   = "prev_day"
	PeriodWeek  = "prev_week"
	PeriodMonth = "prev_month"

	// Vorgangsplanung: der Zeitraum nach dem Termin.
	PeriodNextWeek   = "next_week"
	PeriodNext2Weeks = "next_2weeks"
	PeriodNextMonth  = "next_month"
)

// DueSlot: der jüngste Termin der Regel, der bei now schon erreicht ist, in der
// Zeitzone von now. weekday 1 (Montag) bis 7, monthday 1 bis 31 (kürzere Monate:
// letzter Tag). Eine durch die Zeitumstellung ausgefallene Uhrzeit rückt nach.
func DueSlot(freq string, weekday, monthday int, clock string, now time.Time) time.Time {
	hm, err := time.Parse("15:04", clock)
	if err != nil {
		hm = time.Date(0, 1, 1, 6, 0, 0, 0, time.UTC)
	}
	at := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, hm.Hour(), hm.Minute(), 0, 0, now.Location())
	}
	y, m, d := now.Date()
	switch freq {
	case FreqWeekly:
		back := (isoWeekday(now) - weekday + 7) % 7
		slot := at(y, m, d-back)
		if slot.After(now) {
			slot = at(y, m, d-back-7)
		}
		return slot
	case FreqMonthly:
		in := func(y int, m time.Month) time.Time {
			last := time.Date(y, m+1, 0, 12, 0, 0, 0, time.UTC).Day()
			return at(y, m, min(max(monthday, 1), last))
		}
		slot := in(y, m)
		if slot.After(now) {
			prev := time.Date(y, m-1, 1, 12, 0, 0, 0, time.UTC)
			slot = in(prev.Year(), prev.Month())
		}
		return slot
	default:
		slot := at(y, m, d)
		if slot.After(now) {
			slot = at(y, m, d-1)
		}
		return slot
	}
}

func isoWeekday(t time.Time) int {
	if wd := int(t.Weekday()); wd != 0 {
		return wd
	}
	return 7
}

// Period: erster und letzter Tag (Mitternacht) des Zeitraums vor bzw. (next_*)
// nach dem Termin.
func Period(p string, slot time.Time) (from, to time.Time) {
	y, m, d := slot.Date()
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, slot.Location()) }
	nextMonday := d - (isoWeekday(slot) - 1) + 7
	switch p {
	case PeriodNextWeek:
		return day(y, m, nextMonday), day(y, m, nextMonday+6)
	case PeriodNext2Weeks:
		return day(y, m, nextMonday), day(y, m, nextMonday+13)
	case PeriodNextMonth:
		return day(y, m+1, 1), day(y, m+2, 0)
	case PeriodWeek:
		monday := d - (isoWeekday(slot) - 1)
		return day(y, m, monday-7), day(y, m, monday-1)
	case PeriodMonth:
		return day(y, m-1, 1), day(y, m, 0)
	default:
		return day(y, m, d-1), day(y, m, d-1)
	}
}
