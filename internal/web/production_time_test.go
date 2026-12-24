package web

import "testing"

// Produktionszeit: Ausnahme vor Feiertag/Betriebsruhe vor Wochenzeiten vor Vorgabe (07:00–14:30, Pause 12:00–12:30).
func TestProductionCalendar(t *testing.T) {
	minutes := func(p *workPlan, day, until int) float64 {
		return plannedWorkMinutes(p.intervals(wtAt(2026, 12, day, 0, 0), wtAt(2026, 12, until, 0, 0), workLocation))
	}
	free := map[string]string{"2026-12-25": "1. Weihnachtstag"}
	def := (&workPlan{}).withCalendar(free, builtinProdDefault)
	// Mo 21.12. bis So 27.12.: vier Arbeitstage zu 7 Stunden (Fr ist Feiertag)
	if m := minutes(def, 21, 28); !near(m, 4*420) {
		t.Errorf("Vorgabe mit Feiertag: %v Minuten, erwartet %v", m, 4*420)
	}
	if def.Defined {
		t.Error("die Vorgabe darf nicht als eigene Arbeitszeit gelten")
	}
	own := &workPlan{Defined: true, Shifts: []workShift{shift(6, "06:00", "10:00"), shift(5, "06:00", "14:00")}}
	c := own.withCalendar(free, builtinProdDefault)
	if m := minutes(c, 25, 26); m != 0 {
		t.Errorf("Feiertag schlägt die Wochenzeiten: %v", m)
	}
	if m := minutes(c, 26, 27); !near(m, 240) {
		t.Errorf("eingetragener Samstag zählt: %v", m)
	}
	c.Exceptions = []workException{{Day: "2026-12-25", Shifts: []workShift{shift(0, "08:00", "10:00")}}}
	if m := minutes(c, 25, 26); !near(m, 120) {
		t.Errorf("Ausnahme am Feiertag: %v", m)
	}
	// Nachtschicht vor dem Feiertag endet um Mitternacht
	night := (&workPlan{Defined: true, Shifts: []workShift{shift(4, "22:00", "06:00")}}).withCalendar(free, builtinProdDefault)
	if m := minutes(night, 24, 26); !near(m, 120) {
		t.Errorf("Nachtschicht: %v Minuten, erwartet 120", m)
	}
	// eigene, aber leere Zeiten: nie Arbeit, keine Vorgabe
	if m := minutes((&workPlan{Defined: true}).withCalendar(nil, builtinProdDefault), 21, 28); m != 0 {
		t.Errorf("leere Zeiten: %v", m)
	}
	if len(own.Free) != 0 {
		t.Error("withCalendar darf den geladenen Plan nicht ändern")
	}
}

func TestParseProdDefault(t *testing.T) {
	if d, err := parseProdDefault("07:00", "14:30", "12:00", "12:30"); err != nil || d != builtinProdDefault {
		t.Errorf("Vorgabe: %+v %v", d, err)
	}
	if d, err := parseProdDefault("06:00", "14:00", "", ""); err != nil || d.BreakStart != d.BreakEnd {
		t.Errorf("ohne Pause: %+v %v", d, err)
	}
	for _, c := range [][4]string{{"", "14:00", "", ""}, {"07:00", "07:00", "", ""}, {"07:00", "14:00", "15:00", "15:30"}, {"07:00", "14:00", "12:00", ""}} {
		if _, err := parseProdDefault(c[0], c[1], c[2], c[3]); err == nil {
			t.Errorf("%v angenommen", c)
		}
	}
}
