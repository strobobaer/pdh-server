package timecheck

import (
	"strings"
	"testing"
	"time"

	"pdh/pkg/appsettings"
)

func berlin(y int, mo time.Month, d, h, m int) time.Time {
	return time.Date(y, mo, d, h, m, 0, 0, Location)
}

func TestSpanText(t *testing.T) {
	// 05.12.2026 ist ein Samstag, 04.12. ein Freitag
	if got := spanText(berlin(2026, 12, 5, 10, 0), berlin(2026, 12, 5, 11, 30)); got != "Sa 05.12. 10:00 bis 11:30" {
		t.Errorf("gleicher Tag: %q", got)
	}
	if got := spanText(berlin(2026, 12, 4, 22, 0), berlin(2026, 12, 5, 6, 0)); got != "Fr 04.12. 22:00 bis Sa 05.12. 06:00" {
		t.Errorf("über Mitternacht: %q", got)
	}
	// 09:00 UTC = 10:00 in Berlin (Winterzeit)
	if got := spanText(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)); got != "Sa 05.12. 10:00 bis 11:30" {
		t.Errorf("UTC-Eingabe: %q", got)
	}
	if got := atText(time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)); got != "Sa 05.12. 08:00" {
		t.Errorf("atText: %q", got)
	}
}

func TestMinutes(t *testing.T) {
	s := berlin(2026, 12, 5, 10, 0)
	if Minutes(s, nil) != nil {
		t.Error("laufend: nil erwartet")
	}
	for _, c := range []struct {
		d    time.Duration
		want int
	}{{0, 0}, {30 * time.Second, 1}, {59 * time.Second, 1}, {90 * time.Minute, 90}, {90*time.Minute + 59*time.Second, 90}, {-time.Minute, 0}} {
		e := s.Add(c.d)
		if got := Minutes(s, &e); got == nil || *got != c.want {
			t.Errorf("%v: %v, erwartet %d", c.d, got, c.want)
		}
	}
}

func TestStaleDescription(t *testing.T) {
	if got := staleDescription(""); got != StaleNote {
		t.Errorf("leer: %q", got)
	}
	if got := staleDescription("  "); got != StaleNote {
		t.Errorf("Leerzeichen: %q", got)
	}
	want := "Wartung Presse – vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen"
	if got := staleDescription("Wartung Presse"); got != want {
		t.Errorf("mit Text: %q", got)
	}
}

func TestValidateTexts(t *testing.T) {
	now := time.Now()
	s := now.Add(-time.Hour)
	before := s.Add(-time.Minute)
	if err := validate(s, &before, now); err == nil || err.Error() != "Das Ende liegt vor dem Beginn." {
		t.Errorf("Ende vor Beginn: %v", err)
	}
	if err := validate(now.Add(6*time.Minute), nil, now); err == nil || err.Error() != "Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen." {
		t.Errorf("Zukunft: %v", err)
	}
	ok := now.Add(4 * time.Minute)
	if err := validate(s, &ok, now); err != nil {
		t.Errorf("4 Minuten in der Zukunft: %v", err)
	}
}

// Die vergessene Zeit wird auf die Regelarbeitszeit gekappt; das geht nur, wenn deren Höchstwert
// unter der Schwelle liegt, ab der eine Zeit als vergessen gilt.
func TestRegularMaxBelowStale(t *testing.T) {
	if time.Duration(appsettings.MaxTimeRegularDayMinutes)*time.Minute >= StaleAfter {
		t.Errorf("Höchstwert der Regelarbeitszeit (%d min) muss unter StaleAfter (%v) liegen", appsettings.MaxTimeRegularDayMinutes, StaleAfter)
	}
	if !strings.HasPrefix(StaleNote, "vergessen") {
		t.Error("Vermerk geändert?")
	}
}
