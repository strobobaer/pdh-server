package sysload

import (
	"testing"
	"time"
)

func TestDefaultRulesMatchDesign(t *testing.T) {
	want := map[string][3]float64{ // gelb, rot, Minuten
		"disk": {80, 90, 0}, "mem": {85, 95, 10}, "cpu": {80, 95, 15}, "db": {70, 90, 0}, "temp": {75, 85, 5},
	}
	rules := DefaultRules()
	if len(rules) != len(want) {
		t.Fatalf("%d Regeln", len(rules))
	}
	for _, r := range rules {
		w := want[r.Key]
		if r.Warn != w[0] || r.Crit != w[1] || float64(r.Minutes) != w[2] || !r.On || r.Margin <= 0 {
			t.Errorf("%s: %+v", r.Key, r)
		}
	}
}

func TestAlertStep(t *testing.T) {
	r := Rule{Key: "mem", Warn: 85, Crit: 95, Minutes: 10, Margin: 5, On: true}
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	var st AlertState
	run := func(minute int, v float64) AlertEvent {
		var ev AlertEvent
		st, ev = StepAlert(st, r, v, t0.Add(time.Duration(minute)*time.Minute))
		return ev
	}
	events := map[int]AlertEvent{}
	for m := 0; m <= 20; m++ {
		if ev := run(m, 97); ev != AlertNone {
			events[m] = ev
		}
	}
	if len(events) != 1 || events[10] != AlertRaise {
		t.Fatalf("genau eine Meldung nach 10 Minuten: %v", events)
	}
	// knapp unter Rot, aber innerhalb des Abstands: keine Entwarnung
	for m := 21; m <= 40; m++ {
		if ev := run(m, 92); ev != AlertNone {
			t.Fatalf("Minute %d: %v", m, ev)
		}
	}
	events = map[int]AlertEvent{}
	for m := 41; m <= 60; m++ {
		if ev := run(m, 70); ev != AlertNone {
			events[m] = ev
		}
	}
	if len(events) != 1 || events[46] != AlertClear {
		t.Fatalf("Entwarnung nach 5 ruhigen Minuten: %v", events)
	}
}

func TestAlertStepGapAndSpike(t *testing.T) {
	r := Rule{Key: "cpu", Warn: 80, Crit: 95, Minutes: 15, Margin: 5, On: true}
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	st, _ := StepAlert(AlertState{}, r, 99, t0)
	// Messlücke: die Dauer beginnt neu
	st, ev := StepAlert(st, r, 99, t0.Add(time.Hour))
	if ev != AlertNone || !st.RedSince.Equal(t0.Add(time.Hour)) {
		t.Fatalf("Lücke: %v %+v", ev, st)
	}
	st, _ = StepAlert(st, r, 10, t0.Add(61*time.Minute))
	if !st.RedSince.IsZero() {
		t.Fatal("kurze Spitze muss die Dauer zurücksetzen")
	}
	// ohne Mindestdauer sofort
	r.Minutes = 0
	if _, ev := StepAlert(AlertState{}, r, 95, t0); ev != AlertRaise {
		t.Fatal("ohne Mindestdauer sofort melden")
	}
}

func TestRuleLevel(t *testing.T) {
	r := Rule{Warn: 80, Crit: 90, On: true}
	for v, want := range map[float64]string{10: "ok", 80: "warn", 89.9: "warn", 90: "crit"} {
		if got := r.Level(v); got != want {
			t.Errorf("%v: %s", v, got)
		}
	}
}

func TestWeeksToFull(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	series := func(days int, start, perDay float64) []Point {
		var p []Point
		for h := 0; h <= days*24; h++ {
			p = append(p, Point{At: t0.Add(time.Duration(h) * time.Hour), Value: start + perDay*float64(h)/24})
		}
		return p
	}
	// 100 belegt am Ende = 500 + 20*10 = 700, Rest 300 bei 70 je Woche
	w, ok := WeeksToFull(series(20, 500, 10), 1000)
	if !ok || w < 4.2 || w > 4.4 {
		t.Fatalf("%v %v", w, ok)
	}
	if _, ok := WeeksToFull(series(10, 500, 10), 1000); ok {
		t.Fatal("unter 14 Tagen keine Schätzung")
	}
	if _, ok := WeeksToFull(series(20, 500, 0), 1000); ok {
		t.Fatal("ohne Anstieg keine Schätzung")
	}
	if _, ok := WeeksToFull(series(20, 500, -5), 1000); ok {
		t.Fatal("bei Rückgang keine Schätzung")
	}
	// Sägezahn ohne klaren Anstieg
	saw := series(20, 500, 0)
	for i := range saw {
		saw[i].Value += float64(i%48) * 3
	}
	if _, ok := WeeksToFull(saw, 1000); ok {
		t.Fatal("Schwankung ist kein klarer Anstieg")
	}
}
