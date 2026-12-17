package readings

import (
	"math"
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }

func TestRate(t *testing.T) {
	cases := []struct {
		name      string
		liters    float64
		prev, cur *float64
		want      float64
		ok        bool
	}{
		{"normal", 60, f(1000), f(1500), 0.12, true},
		{"kein Vorstand", 60, nil, f(1500), 0, false},
		{"kein Stand", 60, f(1000), nil, 0, false},
		{"gleicher Stand", 60, f(1000), f(1000), 0, false},
		{"Zähler zurück", 60, f(1500), f(1000), 0, false},
		{"keine Liter", 0, f(1000), f(1500), 0, false},
	}
	for _, c := range cases {
		got, ok := Rate(c.liters, c.prev, c.cur)
		if ok != c.ok || (ok && math.Abs(got-c.want) > 1e-9) {
			t.Errorf("%s: %v %v, erwartet %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestFuelRates(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	pts := []FuelPoint{
		{Key: "c", At: t0.AddDate(0, 0, 14), Liters: 30, Km: f(2000), Hours: f(130)},
		{Key: "a", At: t0, Liters: 50, Km: f(1000), Hours: f(100)},
		{Key: "b", At: t0.AddDate(0, 0, 7), Liters: 60, Km: f(1500)}, // ohne Betriebsstunden
	}
	got := FuelRates(pts) // Reihenfolge der Eingabe egal
	if _, ok := got["a"]; ok {
		t.Error("die erste Tankung hat keinen Verbrauch")
	}
	b := got["b"]
	if !b.HasKm || math.Abs(b.Per100Km-12) > 1e-9 || b.HasHours {
		t.Errorf("b: %+v", b)
	}
	// c: vorige Tankung (b) hat keine Betriebsstunden → keine l/h; Kilometer 500 → 30 l / 500 km = 6 l/100 km
	c := got["c"]
	if !c.HasKm || math.Abs(c.Per100Km-6) > 1e-9 || c.HasHours {
		t.Errorf("c: %+v", c)
	}
	if got["b"].Text() != "12 l/100 km" {
		t.Errorf("Text: %q", got["b"].Text())
	}
}

func TestFuelRatesHours(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	got := FuelRates([]FuelPoint{
		{Key: "a", At: t0, Liters: 20, Hours: f(100)},
		{Key: "b", At: t0.Add(24 * time.Hour), Liters: 30, Hours: f(110)},
	})
	b := got["b"]
	if !b.HasHours || math.Abs(b.PerHour-3) > 1e-9 || b.HasKm || b.Text() != "3 l/h" {
		t.Errorf("l/h: %+v %q", b, b.Text())
	}
	// Beides: Text mit Trennzeichen
	r := FuelRate{Per100Km: 8.44, HasKm: true, PerHour: 3.25, HasHours: true}
	if r.Text() != "8,4 l/100 km · 3,3 l/h" && r.Text() != "8,4 l/100 km · 3,2 l/h" {
		t.Errorf("beide: %q", r.Text())
	}
}

func TestFuelOf(t *testing.T) {
	cfgs := []Config{
		{Name: "tankmenge", FieldType: "number", Active: true},
		{Name: "Kilometerstand", FieldType: "number", Active: true},
		{Name: "Betriebsstunden", FieldType: "number", Active: false}, // abgeschaltet
		{Name: "Druck", FieldType: "number", Active: true},
	}
	s := FuelOf(cfgs)
	if !s.Tankable() || s.Km == nil || s.Hours != nil {
		t.Errorf("FuelOf: %+v", s)
	}
	if FuelOf(nil).Tankable() {
		t.Error("ohne Messgrößen nicht tankbar")
	}
}
