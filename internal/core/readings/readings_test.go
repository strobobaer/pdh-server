package readings

import (
	"strings"
	"testing"
)

func TestTypedNumber(t *testing.T) {
	c := Config{Name: "km", FieldType: "number"}
	for _, in := range []string{"1234", "1234,5", "1.234,5", "-3,5", "+5", ",5", "12,", " 1 234 ", "1.234.567", "999999999999"} {
		if err := typedNumber(c, in); err != nil {
			t.Errorf("%q abgelehnt: %v", in, err)
		}
	}
	for _, in := range []string{"1e300", "1E3", "0x1p10", "0x10", "1_000", "1000000000001", "-1000000000001", "Infinity"} {
		if err := typedNumber(c, in); err == nil {
			t.Errorf("%q angenommen", in)
		}
	}
	if _, ok := ParseNumber("1e3"); !ok { // Quellen und Dateien lesen weiter wie bisher
		t.Error("ParseNumber geändert")
	}
	if err := typedNumber(Config{Name: "Text", FieldType: "text"}, "1e300"); err != nil {
		t.Errorf("Textfeld: %v", err)
	}
}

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
