package readings

import (
	"testing"
	"time"
)

func TestFileColumns(t *testing.T) {
	c, err := FileColumns([]string{"Anlage", "Messgröße", "Datum/Zeit", "Wert", "Vermerk"}, true)
	if err != nil || c != (FileCols{0, 1, 2, 3, 4}) {
		t.Fatalf("Standardkopf: %+v %v", c, err)
	}
	c, err = FileColumns([]string{"zeit", "WERT", "messgroesse"}, false)
	if err != nil || c.Anlage != -1 || c.When != 0 || c.Value != 1 || c.Field != 2 || c.Note != -1 {
		t.Fatalf("Aliase: %+v %v", c, err)
	}
	if _, err := FileColumns([]string{"Messgröße", "Wert", "Datum/Zeit"}, true); err == nil {
		t.Error("Anlage fehlt, aber kein Fehler")
	}
	if _, err := FileColumns([]string{"Anlage", "Wert"}, false); err == nil {
		t.Error("Spalten fehlen, aber kein Fehler")
	}
}

func TestParseWhen(t *testing.T) {
	loc := time.FixedZone("T", 3600)
	ok := map[string]time.Time{
		"17.12.2026 08:05":    time.Date(2026, 12, 17, 8, 5, 0, 0, loc),
		"7.1.2026 8:05":       time.Date(2026, 1, 7, 8, 5, 0, 0, loc),
		"17.12.2026":          time.Date(2026, 12, 17, 0, 0, 0, 0, loc),
		"2026-12-17 08:05:30": time.Date(2026, 12, 17, 8, 5, 30, 0, loc),
		"2026-12-17T08:05":    time.Date(2026, 12, 17, 8, 5, 0, 0, loc),
		"46373":               time.Date(2026, 12, 17, 0, 0, 0, 0, loc), // Excel-Datum
		"46373,5":             time.Date(2026, 12, 17, 12, 0, 0, 0, loc),
	}
	for in, want := range ok {
		got, err := ParseWhen(in, loc)
		if err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v, erwartet %v", in, got, err, want)
		}
	}
	// Tag der Zeitumstellung (29.03.2026, 02:00 → 03:00 in Berlin): 3,5 Stunden nach „Mitternacht“ ist die Uhr
	// in Excel 03:30, nicht 04:30.
	if berlin, err := time.LoadLocation("Europe/Berlin"); err == nil {
		got, err := ParseWhen("46110,1458333333", berlin)
		if err != nil || got.Hour() != 3 || got.Minute() != 30 || got.Day() != 29 {
			t.Errorf("Zeitumstellung: %v %v", got, err)
		}
	}
	if got, err := ParseWhen("2026-12-17T08:05:00Z", loc); err != nil || !got.Equal(time.Date(2026, 12, 17, 8, 5, 0, 0, time.UTC)) {
		t.Errorf("RFC 3339: %v %v", got, err)
	}
	for _, in := range []string{"", "gestern", "2026", "31.02.2026", "17.12.26"} {
		if _, err := ParseWhen(in, loc); err == nil {
			t.Errorf("%q sollte fehlschlagen", in)
		}
	}
}

func TestCheckValueAndMatch(t *testing.T) {
	num := Config{Name: "Druck", FieldType: "number", Kind: KindMeasure}
	if err := CheckValue(num, "4,5"); err != nil {
		t.Errorf("4,5: %v", err)
	}
	if err := CheckValue(num, "abc"); err == nil {
		t.Error("abc ist keine Zahl")
	}
	if err := CheckValue(num, "1.234"); err == nil {
		t.Error("1.234 ist mehrdeutig")
	}
	if err := CheckValue(num, " "); err == nil {
		t.Error("leer")
	}
	sel := Config{Name: "Zustand", FieldType: "select", Options: []string{"gut", "schlecht"}}
	if err := CheckValue(sel, "GUT"); err != nil {
		t.Errorf("Auswahl: %v", err)
	}
	if err := CheckValue(sel, "defekt"); err == nil {
		t.Error("unzulässiger Wert")
	}
	cs := []Config{{Name: "Druck"}, {Name: "Stunden"}, {Name: "stunden"}}
	if c, n := MatchField(cs, " druck "); n != 1 || c.Name != "Druck" {
		t.Errorf("Druck: %v %d", c, n)
	}
	if _, n := MatchField(cs, "STUNDEN"); n != 2 {
		t.Errorf("mehrdeutig: %d", n)
	}
	if _, n := MatchField(cs, "Temperatur"); n != 0 {
		t.Errorf("unbekannt: %d", n)
	}
	v := 12.5
	if !SameValue(num, "12,5", &v, "12.5") || SameValue(num, "12,6", &v, "12.5") {
		t.Error("SameValue Zahl")
	}
	if !SameValue(sel, "Gut", nil, "gut") {
		t.Error("SameValue Text")
	}
}
