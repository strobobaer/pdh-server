package web

import (
	"reflect"
	"testing"
	"time"

	"pdh/internal/modules/document"
)

// slideFixture: eine Folie je Art mit allen Feldern, die die Art nutzt (Gleichheitsnachweis D6).
func slideFixtures() []terminalSlide {
	base := terminalSlide{Title: "T", Body: "B", InfraIDs: []string{"11111111-1111-1111-1111-111111111111"}, ShowFaults: true, ShowTickets: true,
		StatsDays: 30, PlanRange: planRangeDays, PlanDays: 5, DepartmentIDs: []string{"22222222-2222-2222-2222-222222222222"},
		ShiftPlanID: "33333333-3333-3333-3333-333333333333", TaskRange: taskRangeWeek, TaskUntil: "2027-01-31", YearMode: yearModeCurrent,
		OnlyActive: true, URL: "/grafana/d/x", ReloadMinutes: 7, DurationSeconds: 20, Active: true, Position: 4}
	var out []terminalSlide
	for k := range slideKindLabels {
		if k == slideKindDokument {
			continue
		}
		s := base
		s.Kind = k
		if k == slideKindMilestones {
			s.ProjectID = "44444444-4444-4444-4444-444444444444"
		}
		out = append(out, s)
	}
	return out
}

// Jede Folienart überlebt den Weg Spalten -> Live-Objekt -> Dokument (JSON) -> Spalten unverändert.
func TestSlideLiveRoundtripAllKinds(t *testing.T) {
	fx := slideFixtures()
	if len(fx) != 16 {
		t.Fatalf("%d Folienarten, want 16", len(fx))
	}
	for _, s := range fx {
		def := document.SlideLiveDefinition(liveOf(s))
		if p := document.Validate(document.KindSlide, def); len(p) > 0 {
			t.Errorf("%s: Definition ungültig: %v", s.Kind, p)
			continue
		}
		raw, err := document.Canonical(def)
		if err != nil {
			t.Fatal(err)
		}
		back, err := document.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		l, ok := back.IsLiveSlide()
		if !ok {
			t.Errorf("%s: kein Live-Objekt nach dem Lesen", s.Kind)
			continue
		}
		got := terminalSlide{ID: s.ID, DurationSeconds: s.DurationSeconds, Active: s.Active, Position: s.Position}
		applyLive(&got, *l)
		if !reflect.DeepEqual(got.InfraIDs, s.InfraIDs) || !reflect.DeepEqual(got.DepartmentIDs, s.DepartmentIDs) {
			t.Errorf("%s: Listen weichen ab: %v/%v", s.Kind, got.InfraIDs, got.DepartmentIDs)
		}
		if liveOf(got).Kind != s.Kind || !reflect.DeepEqual(liveOf(got), liveOf(s)) {
			t.Errorf("%s: Live-Objekt weicht ab:\n got %+v\nwant %+v", s.Kind, liveOf(got), liveOf(s))
		}
	}
}

// Ein Live-Objekt füllt die ganze Folie und steht allein.
func TestSlideLiveDefinitionRules(t *testing.T) {
	def := document.SlideLiveDefinition(liveOf(terminalSlide{Kind: slideKindText, Title: "x"}))
	def.Pages[0].Body[0].W = 100
	if p := document.Validate(document.KindSlide, def); len(p) == 0 {
		t.Error("ein Live-Objekt, das nicht die ganze Folie füllt, wurde nicht abgelehnt")
	}
	def = document.SlideLiveDefinition(liveOf(terminalSlide{Kind: "unbekannt"}))
	if p := document.Validate(document.KindSlide, def); len(p) == 0 {
		t.Error("unbekannte Live-Art wurde nicht abgelehnt")
	}
	free := document.SlideFreeDefinition("Hallo")
	if p := document.Validate(document.KindSlide, free); len(p) > 0 {
		t.Errorf("freie Folie ungültig: %v", p)
	}
	if _, live := free.IsLiveSlide(); live {
		t.Error("freie Folie gilt als Live-Folie")
	}
}

// Der Bildschirm-Renderer ersetzt Platzhalter und kennt keine Daten des Betriebs.
func TestRenderScreenFree(t *testing.T) {
	def := document.SlideFreeDefinition("{company_line}")
	sc := document.RenderScreen(def, map[string]string{"company_line": "Firma · 01.01.2027"})
	if len(sc.Objects) != 1 || sc.Objects[0].Text != "Firma · 01.01.2027" || sc.Objects[0].Type != "text" {
		t.Fatalf("Objekte: %+v", sc.Objects)
	}
	if sc.Ratio < 1.77 || sc.Ratio > 1.78 {
		t.Errorf("Seitenverhältnis %v", sc.Ratio)
	}
	unk := document.RenderScreen(document.SlideFreeDefinition("{kennwort}"), map[string]string{})
	for _, o := range unk.Objects {
		if o.Text == "{kennwort}" {
			t.Error("unbekannter Platzhalter bleibt stehen")
		}
	}
}

func TestShowRuleMatches(t *testing.T) {
	loc := time.UTC
	mon := time.Date(2027, 1, 4, 10, 30, 0, 0, loc) // Montag
	cases := []struct {
		name string
		r    document.ShowRule
		now  time.Time
		want bool
	}{
		{"leer", document.ShowRule{}, mon, true},
		{"Wochentag passt", document.ShowRule{Weekdays: []int{1}}, mon, true},
		{"Wochentag passt nicht", document.ShowRule{Weekdays: []int{2, 3}}, mon, false},
		{"Uhrzeit drin", document.ShowRule{From: "08:00", To: "12:00"}, mon, true},
		{"Uhrzeit draußen", document.ShowRule{From: "12:00", To: "14:00"}, mon, false},
		{"über Mitternacht", document.ShowRule{From: "22:00", To: "06:00"}, mon.Add(-3 * time.Hour), false},
		{"über Mitternacht spät", document.ShowRule{From: "22:00", To: "06:00"}, mon.Add(12 * time.Hour), true},
		// Fenster über Mitternacht: Wochentag des Beginns (Montag 22:00 bis Dienstag 06:00)
		{"Nachtfenster am Dienstag früh gehört zum Montag", document.ShowRule{Weekdays: []int{1}, From: "22:00", To: "06:00"}, mon.Add(15*time.Hour + 30*time.Minute), true},
		{"Nachtfenster am Montag früh gehört zum Sonntag", document.ShowRule{Weekdays: []int{1}, From: "22:00", To: "06:00"}, mon.Add(-7 * time.Hour), false},
		{"Nachtfenster am Montag Abend", document.ShowRule{Weekdays: []int{1}, From: "22:00", To: "06:00"}, mon.Add(12*time.Hour + 30*time.Minute), true},
		{"Von gleich Bis", document.ShowRule{From: "10:00", To: "10:00"}, mon, false},
	}
	for _, c := range cases {
		if got := c.r.Matches(c.now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	from, to := time.Date(2027, 1, 5, 0, 0, 0, 0, loc), time.Date(2027, 1, 9, 0, 0, 0, 0, loc)
	if (document.ShowRule{ValidFrom: &from}).Matches(mon) {
		t.Error("vor Gültig ab angezeigt")
	}
	if (document.ShowRule{ValidTo: &to}).Matches(time.Date(2027, 1, 10, 9, 0, 0, 0, loc)) {
		t.Error("nach Gültig bis angezeigt")
	}
	if !(document.ShowRule{ValidFrom: &from, ValidTo: &to}).Matches(time.Date(2027, 1, 9, 23, 0, 0, 0, loc)) {
		t.Error("am letzten Tag nicht angezeigt")
	}
}
