package lab

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func f64(v float64) *float64 { return &v }
func bl(v bool) *bool        { return &v }

func TestParseNumber(t *testing.T) {
	ok := map[string]float64{"1,5": 1.5, "1.5": 1.5, "1.234,5": 1234.5, "1,234.5": 1234.5, "-0,25": -0.25, " 7 ": 7, "1 234,5": 1234.5, "1,234": 1.234}
	for in, want := range ok {
		got, err := ParseNumber(in)
		if err != nil || math.Abs(got-want) > 1e-9 {
			t.Errorf("ParseNumber(%q) = %v, %v; erwartet %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "1,2,3", "1.2.3", "NaN", "Inf", "--1"} {
		if _, err := ParseNumber(in); err == nil {
			t.Errorf("ParseNumber(%q) sollte scheitern", in)
		}
	}
}

func TestWithinBoundariesEqual(t *testing.T) {
	if !Within(10, f64(10), f64(12)) || !Within(12, f64(10), f64(12)) {
		t.Error("die Grenzen selbst gehören dazu")
	}
	if Within(9.999, f64(10), f64(12)) || Within(12.001, f64(10), f64(12)) {
		t.Error("außerhalb muss scheitern")
	}
	if !Within(-5, nil, nil) || !Within(5, f64(1), nil) || !Within(5, nil, f64(9)) {
		t.Error("fehlende Grenzen gelten nicht")
	}
}

func TestParsePassFail(t *testing.T) {
	for in, want := range map[string]bool{"i.O.": true, "IO": true, "ok": true, "n.i.O.": false, "NIO": false, "nein": false} {
		if got, err := ParsePassFail(in); err != nil || got != want {
			t.Errorf("ParsePassFail(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParsePassFail("vielleicht"); err == nil {
		t.Error("unbekannter Text muss scheitern")
	}
}

func plan() []Feature {
	return []Feature{
		{Key: "kraft", Name: "Kraft", Kind: KindMeasure, Unit: "N", Decimals: 2},
		{Key: "flaeche", Name: "Fläche", Kind: KindMeasure, Unit: "mm²", Decimals: 2},
		{Key: "festigkeit", Name: "Festigkeit", Kind: KindCalc, Formula: "kraft / flaeche", Decimals: 2, Lower: f64(10), Upper: f64(20)},
	}
}

func TestValidateFeatures(t *testing.T) {
	if err := ValidateFeatures(plan()); err != nil {
		t.Fatalf("gültiger Plan: %v", err)
	}
	bad := plan()
	bad[2].Formula = "kraft / gibtesnicht"
	if err := ValidateFeatures(bad); err == nil {
		t.Error("unbekannter Bezug muss scheitern")
	}
	bad = plan()
	bad[1].Key = "kraft"
	if err := ValidateFeatures(bad); err == nil {
		t.Error("doppeltes Kürzel muss scheitern")
	}
	bad = plan()
	bad[0].Key = "sqrt"
	if err := ValidateFeatures(bad); err == nil {
		t.Error("Funktionsname als Kürzel muss scheitern")
	}
	bad = plan()
	bad[2].Lower, bad[2].Upper = f64(5), f64(1)
	if err := ValidateFeatures(bad); err == nil {
		t.Error("untere über oberer Grenze muss scheitern")
	}
	bad = plan()
	bad[2].Formula = "festigkeit + 1"
	if err := ValidateFeatures(bad); err == nil {
		t.Error("Zirkelbezug muss scheitern")
	}
	if err := ValidateFeatures(nil); err == nil {
		t.Error("leerer Plan muss scheitern")
	}
}

func TestCalculate(t *testing.T) {
	in := map[string]Cell{"kraft": {Num: f64(150)}, "flaeche": {Num: f64(10)}}
	got := Calculate(plan(), in)
	if c := got["festigkeit"]; c.Num == nil || *c.Num != 15 {
		t.Fatalf("Festigkeit = %+v", c)
	}
	// Division durch 0: Fehlertext statt Absturz
	in["flaeche"] = Cell{Num: f64(0)}
	c := Calculate(plan(), in)["festigkeit"]
	if c.Num != nil || !strings.Contains(c.Err, "Division durch 0") || c.Missing {
		t.Errorf("Division durch 0: %+v", c)
	}
	// leer: fehlt, kein Verstoß
	c = Calculate(plan(), map[string]Cell{"kraft": {Num: f64(1)}})["festigkeit"]
	if c.Num != nil || !c.Missing || !strings.Contains(c.Err, "flaeche") {
		t.Errorf("fehlender Wert: %+v", c)
	}
	// Rundung auf die Nachkommastellen
	in = map[string]Cell{"kraft": {Num: f64(10)}, "flaeche": {Num: f64(3)}}
	if c := Calculate(plan(), in)["festigkeit"]; c.Num == nil || *c.Num != 3.33 || c.Raw != "3.33" {
		t.Errorf("Rundung: %+v", c)
	}
	// berechneter Wert aus berechnetem Wert
	fs := append(plan(), Feature{Key: "doppelt", Name: "doppelt", Kind: KindCalc, Formula: "festigkeit * 2", Decimals: 1})
	in = map[string]Cell{"kraft": {Num: f64(150)}, "flaeche": {Num: f64(10)}}
	if c := Calculate(fs, in)["doppelt"]; c.Num == nil || *c.Num != 30 {
		t.Errorf("Kette: %+v", c)
	}
	// i.O. als 1/0
	fs = []Feature{{Key: "p", Name: "p", Kind: KindPassFail}, {Key: "x", Name: "x", Kind: KindCalc, Formula: "p * 5", Decimals: 0}}
	if c := Calculate(fs, map[string]Cell{"p": {OK: bl(true)}})["x"]; c.Num == nil || *c.Num != 5 {
		t.Errorf("passfail in Formel: %+v", c)
	}
}

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("%s = %v, erwartet %v", name, got, want)
	}
}

func TestComputeStats(t *testing.T) {
	// 9, 10, 11: Mittel 10, s = 1; Grenzen 6..14 → Cp = 8/6, Cpk = 4/3
	st := ComputeStats([]float64{9, 10, 11}, f64(6), f64(14))
	approx(t, "mean", st.Mean, 10)
	approx(t, "s", st.S, 1)
	approx(t, "cp", st.Cp, 8.0/6)
	approx(t, "cpk", st.Cpk, 4.0/3)
	if st.Min != 9 || st.Max != 11 || !st.HasS || !st.HasCp || !st.HasCpk {
		t.Errorf("Stats: %+v", st)
	}
	// einseitig: nur obere Grenze
	st = ComputeStats([]float64{9, 10, 11}, nil, f64(13))
	if st.HasCp || !st.HasCpk {
		t.Errorf("einseitig: %+v", st)
	}
	approx(t, "cpk einseitig", st.Cpk, 1)
	// ein Stück: s nicht berechenbar
	st = ComputeStats([]float64{5}, f64(1), f64(9))
	if st.HasS || st.HasCpk || !strings.Contains(st.Note, "nur 1 Stück") {
		t.Errorf("ein Stück: %+v", st)
	}
	// keine Streuung
	st = ComputeStats([]float64{5, 5, 5}, f64(1), f64(9))
	if !st.HasS || st.HasCpk || st.Note == "" {
		t.Errorf("keine Streuung: %+v", st)
	}
	if st := ComputeStats(nil, nil, nil); st.N != 0 || st.Note == "" {
		t.Errorf("leer: %+v", st)
	}
}

func cells(vs ...float64) []Cell {
	out := make([]Cell, len(vs))
	for i := range vs {
		v := vs[i]
		out[i] = Cell{Num: &v}
	}
	return out
}

func TestEvaluateModes(t *testing.T) {
	fs := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: f64(9), Upper: f64(11)}}
	vals := map[string][]Cell{"m": cells(9, 10, 11.5)}
	// jedes Stück: 11,5 ist draußen
	if o := Evaluate(fs, 3, vals, ModeEach, 0); o.Result != "nok" || o.Failed != 1 {
		t.Errorf("each: %+v", o)
	}
	// Mittelwert 10,17 liegt drin
	if o := Evaluate(fs, 3, vals, ModeMean, 0); o.Result != "ok" {
		t.Errorf("mean: %+v", o)
	}
	// Statistik: Mittel 10,1667, s ≈ 1,258 → Cpk ≈ 0,22 < 1,33
	if o := Evaluate(fs, 3, vals, ModeStats, 0); o.Result != "nok" || o.Verdicts[0].Mode != ModeStats {
		t.Errorf("stats: %+v", o)
	}
	// ... aber mit Mindest-Cpk 0,1 i.O.
	if o := Evaluate(fs, 3, vals, ModeStats, 0.1); o.Result != "ok" {
		t.Errorf("stats mit 0,1: %+v", o)
	}
	// Merkmal überschreibt die Auswertungsart des Auftrags
	fs[0].Mode = ModeMean
	if o := Evaluate(fs, 3, vals, ModeEach, 0); o.Result != "ok" || o.Verdicts[0].Mode != ModeMean {
		t.Errorf("Überschreiben: %+v", o)
	}
}

func TestEvaluateStatsOnePiece(t *testing.T) {
	fs := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: f64(9), Upper: f64(11)}}
	o := Evaluate(fs, 1, map[string][]Cell{"m": cells(10)}, ModeStats, 1.33)
	v := o.Verdicts[0]
	if o.Result != "nok" || v.Mode != ModeStats || len(v.Notes) != 1 || !strings.Contains(v.Notes[0], "nicht bewertbar") {
		t.Errorf("ein Stück: %+v", o)
	}
	o = Evaluate(fs, 1, map[string][]Cell{"m": cells(12)}, ModeStats, 1.33)
	if o.Result != "nok" {
		t.Errorf("ein Stück außerhalb: %+v", o)
	}
	// zwei gleiche Werte: Cpk nicht berechenbar, nie i.O.
	o = Evaluate(fs, 2, map[string][]Cell{"m": cells(10, 10)}, ModeStats, 1.33)
	if o.Result != "nok" {
		t.Errorf("zwei gleiche Werte: %+v", o)
	}
	// verschiedene Werte, aber s unterläuft (0 / 1e-200): nicht bewertbar
	lo, up := -1.0, 1.0
	fu := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: &lo, Upper: &up}}
	o = Evaluate(fu, 2, map[string][]Cell{"m": {{Num: f64(0)}, {Num: f64(1e-200)}}}, ModeStats, 1.33)
	if o.Result != "nok" || o.Verdicts[0].Stats.HasCpk {
		t.Errorf("0/1e-200: %+v", o)
	}
	// ein Stück außerhalb im Modus „jedes Stück“ bleibt n.i.O.
	if o := Evaluate(fs, 2, map[string][]Cell{"m": cells(10, 12)}, ModeEach, 0); o.Result != "nok" {
		t.Errorf("jedes Stück: %+v", o)
	}
}

func TestEvaluateMissingAndErrors(t *testing.T) {
	fs := plan()
	// ein Stück fehlt → unvollständig
	vals := map[string][]Cell{"kraft": cells(150, 150), "flaeche": cells(10, 10), "festigkeit": {{Num: f64(15)}, {}}}
	o := Evaluate(fs, 2, vals, ModeEach, 0)
	if o.Result != "" || o.Missing != 1 {
		t.Errorf("unvollständig: %+v", o)
	}
	// Verstoß schlägt auch bei Lücken durch
	vals["festigkeit"] = []Cell{{Num: f64(25)}, {}}
	if o := Evaluate(fs, 2, vals, ModeEach, 0); o.Result != "nok" {
		t.Errorf("Verstoß: %+v", o)
	}
	// Fehler in einer berechneten Zelle zählt als Verstoß
	vals["festigkeit"] = []Cell{{Err: "Division durch 0"}, {Num: f64(15)}}
	if o := Evaluate(fs, 2, vals, ModeEach, 0); o.Result != "nok" {
		t.Errorf("Fehlerzelle: %+v", o)
	}
	// Grenzen gleich: genau die Grenze ist i.O.
	vals["festigkeit"] = cells(10, 20)
	if o := Evaluate(fs, 2, vals, ModeEach, 0); o.Result != "ok" {
		t.Errorf("Grenzen gleich: %+v", o)
	}
}

func TestEvaluatePassFailAndText(t *testing.T) {
	fs := []Feature{{Key: "sicht", Name: "Sicht", Kind: KindPassFail}, {Key: "n", Name: "Notiz", Kind: KindText}}
	vals := map[string][]Cell{"sicht": {{OK: bl(true)}, {OK: bl(false)}}}
	if o := Evaluate(fs, 2, vals, ModeEach, 0); o.Result != "nok" || o.Verdicts[0].Checked != 2 {
		t.Errorf("passfail: %+v", o)
	}
	vals["sicht"] = []Cell{{OK: bl(true)}, {OK: bl(true)}}
	if o := Evaluate(fs, 2, vals, ModeEach, 0); o.Result != "ok" {
		t.Errorf("passfail ok, Text ohne Wert: %+v", o)
	}
}

func TestParseTableCSV(t *testing.T) {
	csv := "Stück;Kraft;Fläche\r\n1;150,5;10,0\r\n2;149,8;10,1\r\n\r\n"
	rows, err := ParseTable("werte.csv", []byte(csv))
	if err != nil || len(rows) != 3 || rows[1][1] != "150,5" || rows[0][0] != "Stück" {
		t.Fatalf("CSV: %v %v", rows, err)
	}
	// Komma-getrennt, englische Zahlen
	rows, err = ParseTable("w.csv", []byte("a,b\n1.5,2.5\n"))
	if err != nil || len(rows) != 2 || rows[1][0] != "1.5" {
		t.Fatalf("Komma-CSV: %v %v", rows, err)
	}
	// Windows-Zeichensatz
	rows, err = ParseTable("w.csv", []byte("St\xfcck;Wert\n1;2\n"))
	if err != nil || rows[0][0] != "Stück" {
		t.Fatalf("cp1252: %v %v", rows, err)
	}
	for _, name := range []string{"x.pdf", "x"} {
		if _, err := ParseTable(name, []byte("a;b\n1;2")); err == nil {
			t.Errorf("%s sollte abgewiesen werden", name)
		}
	}
	if _, err := ParseTable("x.csv", []byte("nur;kopf\n")); err == nil {
		t.Error("ohne Werte muss scheitern")
	}
	if _, err := ParseTable("x.xlsx", []byte("kein excel")); err == nil {
		t.Error("kaputtes Excel muss scheitern")
	}
}

func TestParseTableExcel(t *testing.T) {
	f := excelize.NewFile()
	sh := f.GetSheetName(0)
	_ = f.SetSheetRow(sh, "A1", &[]any{"Stück", "Kraft"})
	_ = f.SetSheetRow(sh, "A2", &[]any{1, 150.5})
	_ = f.SetSheetRow(sh, "A3", &[]any{2, "149,8"})
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	rows, err := ParseTable("w.xlsx", buf.Bytes())
	if err != nil || len(rows) != 3 || rows[1][1] != "150.5" || rows[2][1] != "149,8" {
		t.Fatalf("Excel: %v %v", rows, err)
	}
}

// Korrekturrunde 1: Mischformen, Streuung ohne Rundungsfehler, keine Bewertung bei fehlenden Werten.
func TestParseNumberMixedForms(t *testing.T) {
	for _, in := range []string{"1.5,3", "1,5.3", "1.2,3.4", "1,2.3,4"} {
		if v, err := ParseNumber(in); err == nil {
			t.Errorf("ParseNumber(%q) = %v, sollte scheitern", in, v)
		}
	}
}

func TestComputeStatsRoundingAndOverflow(t *testing.T) {
	// 0,1 dreimal: die Summe ist nicht exakt, es gibt trotzdem keine Streuung
	st := ComputeStats([]float64{0.1, 0.1, 0.1}, f64(0), f64(1))
	if st.HasCpk || st.Note == "" {
		t.Errorf("0,1 x 3: %+v", st)
	}
	// Werte nahe dem Überlauf: nie Inf oder NaN als Kennzahl, nie i.O. durch NaN
	st = ComputeStats([]float64{1e308, 1e308}, f64(0), f64(math.MaxFloat64))
	for name, v := range map[string]float64{"mean": st.Mean, "s": st.S, "cp": st.Cp, "cpk": st.Cpk} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			if (name == "cp" && st.HasCp) || (name == "cpk" && st.HasCpk) || (name == "s" && st.HasS) {
				t.Errorf("%s ist %v, gilt aber als berechnet: %+v", name, v, st)
			}
		}
	}
	fs := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: f64(0), Upper: f64(1e300)}}
	if o := Evaluate(fs, 2, map[string][]Cell{"m": cells(1e308, 1e308)}, ModeStats, 1.33); o.Result == "ok" {
		t.Errorf("Überlauf als i.O. bewertet: %+v", o)
	}
}

func TestEvaluateMeanStatsMissingNoVerdict(t *testing.T) {
	fs := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: f64(9), Upper: f64(11)}}
	for _, mode := range []string{ModeMean, ModeStats} {
		// zwei von drei Werten, einer weit außerhalb: weder i.O. noch n.i.O.
		o := Evaluate(fs, 3, map[string][]Cell{"m": {{Num: f64(50)}, {Num: f64(10)}, {}}}, mode, 1.33)
		if o.Result != "" || o.Missing != 1 || o.Verdicts[0].OK != nil {
			t.Errorf("%s mit Lücke: %+v", mode, o)
		}
	}
	// jedes Stück: ein Verstoß genügt auch mit Lücke
	if o := Evaluate(fs, 3, map[string][]Cell{"m": {{Num: f64(50)}, {}, {}}}, ModeEach, 0); o.Result != "nok" {
		t.Errorf("each mit Verstoß und Lücke: %+v", o)
	}
}

func TestDetectDelimiterQuotesOnlyAtFieldStart(t *testing.T) {
	cases := map[string]rune{
		"Stück;Maß 5\" Zoll;Wert,x\n1;2;3\n": ';',
		"\"A,B\";C;D\n":                    ';',
		"\"A\"\"B,C\";D;E\n":              ';',
		"a,b,c\n":                          ',',
	}
	for in, want := range cases {
		if got := detectDelimiter(in); got != want {
			t.Errorf("%q: %q statt %q", in, got, want)
		}
	}
}

func TestEvaluateR2Statistics(t *testing.T) {
	fs := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: f64(9), Upper: f64(11)}}
	// Statistik, 3 Stücke, erst ein Wert außerhalb: kein vorzeitiges n.i.O. (angeforderter Modus ist nicht „jedes Stück“)
	o := Evaluate(fs, 3, map[string][]Cell{"m": {{Num: f64(50)}, {}, {}}}, ModeStats, 1.33)
	if o.Result != "" || o.Verdicts[0].OK != nil {
		t.Errorf("Statistik mit einem Wert: %+v", o)
	}
	// alle gleich 0,1 × 3: keine Streuung, s genau 0
	st := ComputeStats([]float64{0.1, 0.1, 0.1}, nil, nil)
	if !st.HasS || st.S != 0 || st.Mean != 0.1 {
		t.Errorf("0,1×3: %+v", st)
	}
	// 0 und 1e-13 sind messbar verschieden: Cpk wird berechnet und ist zu klein
	lo, up := 0.0, 1e-13
	st = ComputeStats([]float64{0, 1e-13}, &lo, &up)
	if !st.HasCpk || st.Cpk >= 1.33 {
		t.Errorf("0/1e-13: %+v", st)
	}
	fs2 := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: &lo, Upper: &up}}
	if o := Evaluate(fs2, 2, map[string][]Cell{"m": {{Num: f64(0)}, {Num: f64(1e-13)}}}, ModeStats, 1.33); o.Result != "nok" {
		t.Errorf("0/1e-13 muss n.i.O. sein: %+v", o)
	}
	// Überlauf: der geforderte Cpk ist nicht berechenbar – nie i.O.
	big := 1e308
	nb := -1e308
	fs3 := []Feature{{Key: "m", Name: "Maß", Kind: KindMeasure, Lower: &nb, Upper: &big}}
	if o := Evaluate(fs3, 2, map[string][]Cell{"m": {{Num: f64(-1e308)}, {Num: f64(1e308)}}}, ModeStats, 1.33); o.Result == "ok" {
		t.Errorf("Überlauf darf nicht i.O. sein: %+v", o)
	}
}

func TestParseTableLimitsAndHeaders(t *testing.T) {
	// Trennzeichen außerhalb von Anführungszeichen entscheidet
	rows, err := ParseTable("a.csv", []byte("\"A;B\",C\n1,2\n"))
	if err != nil || len(rows) != 2 || rows[0][0] != "A;B" || rows[0][1] != "C" {
		t.Fatalf("zitiertes Trennzeichen: %v %v", rows, err)
	}
	// doppelte Kopfzeilen sind ein Fehler
	if _, err := ParseTable("a.csv", []byte("Stück;Wert;Wert\n1;2;3\n")); err == nil {
		t.Error("doppelte Kopfzeile angenommen")
	}
	// leere Zeilen zählen nicht zur Grenze
	var sb strings.Builder
	sb.WriteString("Stück;Wert\n")
	for i := 0; i < 50; i++ {
		sb.WriteString("\n")
	}
	sb.WriteString("1;2\n")
	if rows, err := ParseTable("a.csv", []byte(sb.String())); err != nil || len(rows) != 2 {
		t.Errorf("leere Zeilen: %v %v", len(rows), err)
	}
}
