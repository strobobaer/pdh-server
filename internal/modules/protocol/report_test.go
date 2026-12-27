package protocol

import (
	"testing"
	"time"
)

func TestReportKinds(t *testing.T) {
	for kind, prefix := range map[Kind]string{KindWeek: "WB", KindPlanning: "VP"} {
		if !kind.Valid() || !kind.Report() || kind.Prefix() != prefix || kind.Label() == string(kind) {
			t.Errorf("art %q: valid=%v report=%v prefix=%q label=%q", kind, kind.Valid(), kind.Report(), kind.Prefix(), kind.Label())
		}
		if b := Builtin(kind); b.Kind != kind || len(b.Body) == 0 {
			t.Errorf("art %q: keine eigene Vorlage (%q)", kind, b.Key)
		}
		if _, err := Render(Builtin(kind), Data{}, Stamp{Draft: true}); err != nil {
			t.Errorf("art %q: %v", kind, err)
		}
	}
	if KindTime.Report() || KindMaintenance.Report() {
		t.Error("Zeit und Wartung sind keine Berichte")
	}
	if len(Kinds) != 5 {
		t.Errorf("Kinds = %v", Kinds)
	}
}

// Meilensteine Stufe 3: die Projektart hat Nummernkreis und eigene Vorlage; abgewählte Abschnitte entfallen.
func TestProjectKind(t *testing.T) {
	if !KindProject.Valid() || KindProject.Report() || KindProject.Prefix() != "PP" || KindProject.Label() != "Projektprotokoll" {
		t.Errorf("art: valid=%v report=%v prefix=%q label=%q", KindProject.Valid(), KindProject.Report(), KindProject.Prefix(), KindProject.Label())
	}
	b := Builtin(KindProject)
	if b.Kind != KindProject {
		t.Fatalf("keine eigene Vorlage (%q)", b.Key)
	}
	if _, err := Render(b, Data{Fields: map[string]string{"has_milestones": "1", "participants": "A"}}, Stamp{Draft: true}); err != nil {
		t.Fatal(err)
	}
}

func TestPeriodAhead(t *testing.T) {
	// Donnerstag, 24.12.2026
	slot := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	for period, want := range map[string][2]string{
		PeriodNextWeek:   {"2026-12-28", "2027-01-03"},
		PeriodNext2Weeks: {"2026-12-28", "2027-01-10"},
		PeriodNextMonth:  {"2027-01-01", "2027-01-31"},
	} {
		from, to := Period(period, slot)
		if from.Format("2006-01-02") != want[0] || to.Format("2006-01-02") != want[1] {
			t.Errorf("%s: %s bis %s, erwartet %v", period, from.Format("2006-01-02"), to.Format("2006-01-02"), want)
		}
	}
}
