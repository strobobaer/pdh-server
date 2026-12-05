package extsync

import (
	"strings"
	"testing"
	"time"
)

// Rückmeldung (0.82.109): Das bedingte Schreiben vergleicht die gelesenen Spalten. Welche
// Spaltentypen sich vergleichen lassen, steht an einer Stelle (comparableColumn) und gilt
// beim Einrichten wie beim Senden.

func compareInfo() *TableInfo {
	return &TableInfo{Schema: "dbo", Name: "M", Columns: []Column{
		{Name: "Nr", Type: "int", IsKey: true},
		{Name: "Wert", Type: "real"},
		{Name: "Uhr", Type: "time", Nullable: true},
		{Name: "Ort", Type: "geography", Nullable: true},
		{Name: "Pfad", Type: "hierarchyid", Nullable: true},
		{Name: "Doku", Type: "xml", Nullable: true},
	}}
}

func TestExpectCondFloat32AndTime(t *testing.T) {
	d := &mssqlDialect{}
	info := compareInfo()
	// real NOT NULL: der Treiber liefert float32; verglichen wird wie ein float64.
	cond, args, err := d.expectCond(info, "Wert", float32(1.5), nil)
	if err != nil || cond != "[Wert] = @p1" || len(args) != 1 || args[0] != float64(1.5) {
		t.Fatalf("float32: %q %v %v", cond, args, err)
	}
	// time: als Zeit des Tages in den eigenen Spaltentyp gewandelt.
	at := time.Date(1, 1, 1, 7, 30, 15, 0, time.UTC)
	cond, args, err = d.expectCond(info, "Uhr", at, nil)
	if err != nil || cond != "[Uhr] = CAST(@p1 AS time(7))" || len(args) != 1 {
		t.Fatalf("time: %q %v %v", cond, args, err)
	}
	// NULL bleibt IS NULL.
	if cond, _, err = d.expectCond(info, "Uhr", nil, nil); err != nil || cond != "[Uhr] IS NULL" {
		t.Fatalf("NULL: %q %v", cond, err)
	}
	// Nicht vergleichbare Typen scheitern mit klarer Meldung, nie mit einem SQL-Fehler.
	for _, n := range []string{"Ort", "Pfad", "Doku"} {
		if _, _, err = d.expectCond(info, n, []byte{1, 2}, nil); err == nil || !strings.Contains(err.Error(), "lässt sich nicht vergleichen") {
			t.Fatalf("%s: %v", n, err)
		}
	}
}

func TestCheckFeedbackRejectsIncomparableColumn(t *testing.T) {
	for _, col := range []string{"Ort", "Pfad", "Doku"} {
		p := feedbackProfile()
		info := feedbackInfo()
		info.Columns = append(info.Columns, compareInfo().Columns[3:]...)
		p.Feedback.Only = RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: col, Op: RuleNotEmpty}}}}}
		errs := CheckFeedback(info, p, nil, true)
		typ := map[string]string{"Ort": "geography", "Pfad": "hierarchyid", "Doku": "xml"}[col]
		want := "Rückmeldung: Die Spalte „" + col + "“ (Typ " + typ + ") lässt sich nicht vergleichen – bitte eine andere Spalte wählen"
		found := false
		for _, e := range errs {
			found = found || e.Message == want
		}
		if !found {
			t.Errorf("%s: erwartet %q, gefunden %+v", col, want, errs)
		}
	}
	// Vergleichbare Typen (real, time) lassen sich einrichten.
	p := feedbackProfile()
	info := feedbackInfo()
	info.Columns = append(info.Columns, compareInfo().Columns[1:3]...) // real und time
	p.Feedback.Only = RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Wert", Op: RuleNotEmpty}, {Column: "Uhr", Op: RuleNotEmpty}}}}}
	for _, e := range CheckFeedback(info, p, nil, true) {
		t.Errorf("unerwartet: %s", e.Message)
	}
}
