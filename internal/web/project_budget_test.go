package web

import "testing"

func TestParseCents(t *testing.T) {
	for in, want := range map[string]int64{
		"": -1, "0": 0, "1234": 123400, "1234,5": 123450, "1234,56": 123456, "1.234,56": 123456, "1.234": 123400,
		"1.234.567": 123456700, "1234.56": 123456, " 12,30 € ": 1230, "0,07": 7,
	} {
		got, err := parseCents(in)
		if want < 0 {
			if err != nil || got != nil {
				t.Errorf("%q: %v %v, erwartet leer", in, got, err)
			}
			continue
		}
		if err != nil || got == nil || *got != want {
			t.Errorf("%q: %v %v, erwartet %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"-1", "abc", "1,234", "1,2,3", "1e3", "NaN", "1000000000000", ",", "12.3456"} {
		if got, err := parseCents(bad); err == nil {
			t.Errorf("%q angenommen: %d", bad, *got)
		}
	}
}

func TestFormatCents(t *testing.T) {
	for in, want := range map[int64]string{0: "0,00 €", 7: "0,07 €", 123456: "1.234,56 €", 100000000: "1.000.000,00 €", -250: "-2,50 €"} {
		if got := formatCents(in); got != want {
			t.Errorf("%d: %q, erwartet %q", in, got, want)
		}
	}
	if got := centsInput(123450); got != "1234,50" {
		t.Errorf("Eingabefeld: %q", got)
	}
}

func TestBudgetLevel(t *testing.T) {
	p := func(v int64) *int64 { return &v }
	for _, c := range []struct {
		name       string
		plan       *int64
		ist        int64
		incomplete bool
		level      string
		pct        int
	}{
		{"ohne Plan", nil, 500, false, "", 0},
		{"unter 80", p(1000), 799, false, "ok", 79},
		{"genau 80 gelb", p(1000), 800, false, "warn", 80},
		{"99,9 gelb", p(1000), 999, false, "warn", 99},
		{"genau 100 rot", p(1000), 1000, false, "over", 100},
		{"darüber", p(1000), 1125, false, "over", 112},
		{"Plan 0 ohne Ist", p(0), 0, false, "ok", 0},
		{"Plan 0 mit Ist", p(0), 1, false, "over", -1},
		{"Rückgaben mehr als Entnahmen", p(1000), -100, false, "ok", 0},
		{"unvollständig nie grün", p(1000), 100, true, "open", 10},
		{"unvollständig, schon gelb", p(1000), 850, true, "warn", 85},
		{"unvollständig, schon rot", p(1000), 1200, true, "over", 120},
	} {
		level, pct := budgetLevel(c.plan, c.ist, c.incomplete)
		if level != c.level || pct != c.pct {
			t.Errorf("%s: %q %d, erwartet %q %d", c.name, level, pct, c.level, c.pct)
		}
	}
	for _, c := range [][3]string{{"", "ok", "ok"}, {"ok", "open", "open"}, {"open", "warn", "warn"}, {"warn", "over", "over"}, {"over", "ok", "over"}, {"", "", ""}} {
		if got := budgetWorst(c[0], c[1]); got != c[2] {
			t.Errorf("schlimmste %q %q: %q", c[0], c[1], got)
		}
	}
}
