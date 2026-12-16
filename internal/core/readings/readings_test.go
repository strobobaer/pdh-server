package readings

import (
	"strings"
	"testing"
)

func TestParseNumber(t *testing.T) {
	for in, want := range map[string]float64{
		"1234": 1234, "1234,5": 1234.5, "1234.5": 1234.5, "1.234,5": 1234.5, "1.234.567": 1234567,
		"0.123": 0.123, "-3,5": -3.5, " 1 234 ": 1234, "1,234": 1.234, "12.34": 12.34,
	} {
		if got, ok := ParseNumber(in); !ok || got != want {
			t.Errorf("%q: %v %v, erwartet %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"1.234", "-12.500", "1,234.5", "1.23,4", "abc", "", "NaN", "Inf"} {
		if got, ok := ParseNumber(in); ok {
			t.Errorf("%q angenommen: %v", in, got)
		}
	}
	if msg := NumberError("1.234"); !strings.Contains(msg, "mehrdeutig") || !strings.Contains(msg, "1234") || !strings.Contains(msg, "1,234") {
		t.Errorf("Meldung: %s", msg)
	}
}
