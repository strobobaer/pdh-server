package energie

import (
	"strings"
	"testing"
	"time"
)

func TestDailyKeyBase(t *testing.T) {
	for in, want := range map[string]string{
		"Stapler 3":          "Stapler-3",
		"Größer Öl-Förderer": "Groesser-Oel-Foerderer",
		"  LKW; „Süd“ [2] ":  "LKW-Sued-2",
		"Café":               "Cafe",
		"叉车":                 "Geraet",
	} {
		if got := dailyKeyBase(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
	if k := dailyKeyBase(strings.Repeat("Radlader ", 20)) + "-99-TANK"; !validKey(k) {
		t.Errorf("zu lang: %q", k)
	}
}

func TestDailyKeysFillUnique(t *testing.T) {
	k := dailyKeys{stored: map[string]string{"c|km": "Wagen-3-KM"}, taken: map[string]map[string]bool{}}
	k.take("Wagen-3-KM", "c|km")
	k.take("wagen-2-bh", meterOwner)
	got := k.fill([]DailyMeter{
		{InfraID: "b", Name: "Wagen", Size: SizeHours}, {InfraID: "b", Name: "Wagen", Size: SizeKm},
		{InfraID: "a", Name: "Wagen", Size: SizeHours}, {InfraID: "c", Name: "Neuer Name", Size: SizeKm},
	})
	var keys []string
	for _, m := range got {
		keys = append(keys, m.Key)
	}
	// a zuerst: „Wagen“; b: „-2“ gehört einer Messstelle, „-3“ schon einem anderen Gerät.
	if s := strings.Join(keys, " "); s != "Wagen-4-BH Wagen-4-KM Wagen-BH Wagen-3-KM" {
		t.Error(s)
	}
	if !got[0].Proposed || got[3].Proposed {
		t.Errorf("Vorschlag: %+v", got)
	}
}

func TestMergeDaily(t *testing.T) {
	a := DailyMeter{InfraID: "a", Size: SizeKm, FieldID: "f", Key: "A-NEU"}
	b := DailyMeter{InfraID: "b", Size: SizeKm, FieldID: "f", Key: "B-KM"}
	old := []dailyLine{{"a", SizeKm, "f", "A-KM", 5, false}, {"weg", SizeKm, "w", "WEG-KM", 9, true}, {"alt", SizeKm, "g", "ALT-KM", 3, false}}
	lines, n, _ := mergeDaily(old, []DailyMeter{a, b}, map[string]float64{"a|km|f": 5, "alt|km|g": 3})
	if n != 0 || len(lines) != 3 || lines[0].key != "A-KM" {
		t.Errorf("unverändert: %d %+v", n, lines)
	}
	lines, n, _ = mergeDaily(old, []DailyMeter{a, b}, map[string]float64{"a|km|f": 6, "b|km|f": 7, "alt|km|g": 4})
	if n != 3 || len(lines) != 4 || lines[0] != (dailyLine{"a", SizeKm, "f", "A-KM", 6, false}) || lines[2].key != "WEG-KM" || lines[3].value != 4 {
		t.Errorf("geändert: %d %+v", n, lines)
	}
	if lines, n, _ = mergeDaily(old, []DailyMeter{a}, nil); n != 2 || len(lines) != 1 || lines[0].key != "WEG-KM" {
		t.Errorf("Wert weg: %d %+v", n, lines)
	}
	b.Key = "a-km"
	if lines, n, sk := mergeDaily(old[:2], []DailyMeter{a, b}, map[string]float64{"a|km|f": 5, "b|km|f": 7}); n != 0 || len(sk) != 1 || len(lines) != 2 {
		t.Errorf("Kennung doppelt: %d %v %+v", n, sk, lines)
	}
	a.FieldID = "neu" // anderes Feld: erst mit einem Wert an diesem Tag löst es das alte ab
	if lines, n, _ = mergeDaily(old[:1], []DailyMeter{a}, map[string]float64{"a|km|f": 5}); n != 0 || len(lines) != 1 || lines[0].field != "f" {
		t.Errorf("Feld ohne Wert: %d %+v", n, lines)
	}
	if lines, n, _ = mergeDaily(old[:1], []DailyMeter{a}, map[string]float64{"a|km|f": 5, "a|km|neu": 1}); n != 1 || lines[0] != (dailyLine{"a", SizeKm, "neu", "A-KM", 1, false}) {
		t.Errorf("Feld mit Wert: %d %+v", n, lines)
	}
}

// Ortstage mit 23 und 25 Stunden.
func TestExportDaySummerTime(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for day, hours := range map[string]float64{"2026-03-29": 23, "2026-10-25": 25, "2026-06-01": 24} {
		at, _ := time.ParseInLocation(dayLayout+" 15:04", day+" 23:30", loc)
		d := exportDayOf(at, loc, 0)
		if d.date != day || d.end.Sub(d.start).Hours() != hours {
			t.Errorf("%s: %+v", day, d)
		}
	}
}

func TestCheckDailyRetention(t *testing.T) {
	for n, ok := range map[int]bool{31: false, 32: true, 90: true, 3651: false} {
		if (CheckDailyRetention(n) == nil) != ok {
			t.Errorf("%d Tage", n)
		}
	}
}
