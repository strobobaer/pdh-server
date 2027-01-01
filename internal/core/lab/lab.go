// Package lab ist der Rechenkern des Labors (Prüfpläne und Prüfaufträge): Zahlen lesen,
// berechnete Merkmale mit dem gemeinsamen Formelkern (internal/core/formula) ausrechnen,
// gegen Grenzen prüfen und je Merkmal auswerten (jedes Stück, Mittelwert oder Statistik mit
// Standardabweichung, Cp und Cpk). Das Paket kennt weder Datenbank noch Oberfläche.
package lab

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"pdh/internal/core/formula"
)

// Arten eines Merkmals.
const (
	KindMeasure  = "measure"  // Messwert (Zahl)
	KindCalc     = "calc"     // berechnet aus anderen Merkmalen
	KindPassFail = "passfail" // i.O./n.i.O.
	KindText     = "text"     // freier Text
)

// Auswertungsarten.
const (
	ModeEach  = "each"  // jedes Stück muss innerhalb der Grenzen liegen
	ModeMean  = "mean"  // der Mittelwert muss innerhalb der Grenzen liegen
	ModeStats = "stats" // Statistik: Cpk muss den Mindestwert erreichen
)

// DefaultMinCpk ist der Mindest-Cpk, wenn nichts anderes eingestellt ist.
const DefaultMinCpk = 1.33

// MaxFeatures: höchstens so viele Merkmale je Plan.
const MaxFeatures = 30

// MaxPieces: höchstens so viele Stücke je Auftrag (wie die Datenbank prüft).
const MaxPieces = 100

// Feature ist ein Prüfmerkmal (im Plan oder als feste Kopie im Auftrag).
type Feature struct {
	ID, Key, Name, Kind, Unit string
	Nominal, Lower, Upper     *float64
	Decimals                  int
	Formula                   string
	GaugeRequired             bool
	Mode                      string // "" = Auswertungsart des Plans bzw. Auftrags
	Source                    string // Zuordnung einer Verbindung, aus der sich der Messwert übernehmen lässt ("" = keine)
}

// Numeric: Merkmal mit Zahlenwert (Messwert oder berechnet).
func (f Feature) Numeric() bool { return f.Kind == KindMeasure || f.Kind == KindCalc }

var (
	thousandsDot   = regexp.MustCompile(`^-?\d{1,3}(\.\d{3})+$`)
	thousandsComma = regexp.MustCompile(`^-?\d{1,3}(,\d{3})+$`)
)

// thousandsRe: der Teil vor dem Dezimalzeichen besteht aus sauberen Dreiergruppen mit diesem Trenner.
func thousandsRe(thou string) *regexp.Regexp {
	if thou == "." {
		return thousandsDot
	}
	return thousandsComma
}

// ParseNumber liest eine Zahl in deutscher oder englischer Schreibweise:
// „1,5“, „1.5“, „1.234,5“, „1,234.5“, „-0,25“. Leerzeichen am Rand und als
// Tausendertrenner werden ignoriert. Ein einzelnes Komma oder ein einzelner Punkt
// ist immer das Dezimalzeichen („1,234“ ist 1,234). NaN und unendlich gelten nicht.
func ParseNumber(s string) (float64, error) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), " ", ""))
	if s == "" {
		return 0, errors.New("leer")
	}
	hasComma, hasDot := strings.Contains(s, ","), strings.Contains(s, ".")
	switch {
	case hasComma && hasDot:
		// das letzte Zeichen von beiden ist das Dezimalzeichen, das andere trennt Tausender
		// nur saubere Tausendergruppen („1.234,5“, „1,234.5“); „1.5,3“ ist keine Zahl
		dec, thou := ",", "."
		if strings.LastIndex(s, ",") < strings.LastIndex(s, ".") {
			dec, thou = ".", ","
		}
		head := s[:strings.LastIndex(s, dec)]
		if strings.Count(s, dec) != 1 || !thousandsRe(thou).MatchString(head) {
			return 0, fmt.Errorf("keine Zahl: %q", s)
		}
		s = strings.ReplaceAll(s, thou, "")
		s = strings.Replace(s, dec, ".", 1)
	case hasComma:
		if strings.Count(s, ",") > 1 {
			return 0, fmt.Errorf("keine Zahl: %q", s)
		}
		s = strings.Replace(s, ",", ".", 1)
	}
	if strings.Count(s, ".") > 1 {
		return 0, fmt.Errorf("keine Zahl: %q", s)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("keine Zahl: %q", s)
	}
	return v, nil
}

// ParsePassFail liest i.O./n.i.O. („i.O.“, „io“, „ok“, „ja“, „1“, „true“ bzw. „n.i.O.“, „nio“,
// „nok“, „nein“, „0“, „false“).
func ParsePassFail(s string) (bool, error) {
	k := strings.ToLower(strings.NewReplacer(".", "", " ", "", "-", "", "_", "").Replace(strings.TrimSpace(s)))
	switch k {
	case "io", "ok", "ja", "1", "true", "bestanden", "pass", "yes":
		return true, nil
	case "nio", "nok", "nein", "0", "false", "durchgefallen", "fail", "no":
		return false, nil
	}
	return false, fmt.Errorf("weder i.O. noch n.i.O.: %q", s)
}

// Within: v liegt innerhalb der Grenzen; die Grenzen selbst gehören dazu, eine fehlende Grenze
// gilt nicht.
func Within(v float64, lower, upper *float64) bool {
	if lower != nil && v < *lower {
		return false
	}
	if upper != nil && v > *upper {
		return false
	}
	return true
}

// ValidateFeatures prüft einen Plan: Kürzel (gültige Namen, eindeutig), Arten, Grenzen
// (untere nicht über der oberen) und die Formeln (Schreibweise, Bezüge, Zirkel).
func ValidateFeatures(fs []Feature) error {
	if len(fs) == 0 {
		return errors.New("Ein Prüfplan braucht mindestens ein Merkmal")
	}
	if len(fs) > MaxFeatures {
		return fmt.Errorf("Höchstens %d Merkmale je Plan", MaxFeatures)
	}
	seen := map[string]bool{}
	known := map[string]bool{}
	formulas := map[string]string{}
	for _, f := range fs {
		if strings.TrimSpace(f.Name) == "" {
			return errors.New("Jedes Merkmal braucht einen Namen")
		}
		if !formula.ValidIdent(f.Key) || formula.IsFunction(f.Key) {
			return fmt.Errorf("Das Kürzel %q von „%s“ ist nicht erlaubt (Buchstaben, Ziffern, Unterstrich; keine Funktion wie sqrt oder min)", f.Key, f.Name)
		}
		if seen[f.Key] {
			return fmt.Errorf("Das Kürzel %q kommt doppelt vor", f.Key)
		}
		seen[f.Key] = true
		switch f.Kind {
		case KindMeasure, KindPassFail, KindText:
			known[f.Key] = true
			if f.Formula != "" {
				return fmt.Errorf("„%s“ hat eine Formel, ist aber kein berechneter Wert", f.Name)
			}
		case KindCalc:
			if strings.TrimSpace(f.Formula) == "" {
				return fmt.Errorf("„%s“ ist ein berechneter Wert und braucht eine Formel", f.Name)
			}
			formulas[f.Key] = f.Formula
		default:
			return fmt.Errorf("Unbekannte Art bei „%s“", f.Name)
		}
		if f.Lower != nil && f.Upper != nil && *f.Lower > *f.Upper {
			return fmt.Errorf("Bei „%s“ liegt die untere Grenze über der oberen", f.Name)
		}
		if f.Kind != KindMeasure && f.Kind != KindCalc && (f.Lower != nil || f.Upper != nil || f.Nominal != nil) {
			return fmt.Errorf("„%s“ hat Sollwert oder Grenzen, ist aber kein Zahlenmerkmal", f.Name)
		}
		if f.Decimals < 0 || f.Decimals > 8 {
			return fmt.Errorf("Nachkommastellen bei „%s“: 0 bis 8", f.Name)
		}
		switch f.Mode {
		case "", ModeEach, ModeMean, ModeStats:
		default:
			return fmt.Errorf("Unbekannte Auswertungsart bei „%s“", f.Name)
		}
	}
	if len(formulas) > 0 {
		if err := formula.Check(formulas, known); err != nil {
			return fmt.Errorf("Formel: %w", err)
		}
	}
	return nil
}

// Cell ist der Wert eines Merkmals an einem Stück.
type Cell struct {
	Num     *float64
	OK      *bool
	Raw     string
	Err     string // Fehlertext (z. B. Division durch 0); der Wert gilt dann als Fehler
	Missing bool   // berechneter Wert, dem Eingaben fehlen (kein Fehler, nur unvollständig)
}

// Has: ein Wert liegt vor.
func (c Cell) Has() bool { return c.Num != nil || c.OK != nil || strings.TrimSpace(c.Raw) != "" }

// Calculate rechnet die berechneten Merkmale eines Stücks. in enthält die Eingaben (Schlüssel =
// Kürzel); das Ergebnis enthält nur die berechneten Merkmale. Teilen durch 0, ein
// unendliches Ergebnis oder eine ungültige Formel liefern einen Fehlertext statt eines Wertes;
// fehlende Eingaben setzen Missing. Es gibt nie einen Absturz.
func Calculate(fs []Feature, in map[string]Cell) map[string]Cell {
	out := map[string]Cell{}
	formulas := map[string]string{}
	byKey := map[string]Feature{}
	for _, f := range fs {
		byKey[f.Key] = f
		if f.Kind == KindCalc {
			formulas[f.Key] = f.Formula
		}
	}
	if len(formulas) == 0 {
		return out
	}
	order, err := formula.Order(formulas)
	if err != nil {
		for k := range formulas {
			out[k] = Cell{Err: "Formel: " + err.Error()}
		}
		return out
	}
	current := func(key string) (Cell, bool) {
		if c, ok := out[key]; ok {
			return c, true
		}
		c, ok := in[key]
		return c, ok
	}
	for _, k := range order {
		f := byKey[k]
		parsed, err := formula.Parse(f.Formula)
		if err != nil {
			out[k] = Cell{Err: err.Error()}
			continue
		}
		v, why := parsed.EvalWhy(func(key string) (float64, bool) {
			c, ok := current(key)
			if !ok || c.Err != "" {
				return 0, false
			}
			switch {
			case c.Num != nil:
				return *c.Num, true
			case c.OK != nil:
				if *c.OK {
					return 1, true
				}
				return 0, true
			}
			return 0, false
		})
		if why != nil {
			switch why.Kind {
			case formula.NoValueRef:
				out[k] = Cell{Missing: true, Err: "Wert für " + why.Ref + " fehlt"}
			case formula.NoValueDivZero:
				out[k] = Cell{Err: "Division durch 0"}
			default:
				out[k] = Cell{Err: "Ergebnis ist keine Zahl"}
			}
			continue
		}
		v = formula.Round(v, f.Decimals)
		out[k] = Cell{Num: &v, Raw: strconv.FormatFloat(v, 'f', f.Decimals, 64)}
	}
	return out
}

// Stats sind die Kennzahlen eines Merkmals über alle Stücke.
type Stats struct {
	N              int
	Mean, Min, Max float64
	S, Cp, Cpk     float64
	HasS, HasCp    bool
	HasCpk         bool
	Note           string // warum S, Cp oder Cpk fehlen
	Overflow       bool   // nicht berechenbar wegen Zahlenbereich (Überlauf, NaN, Inf) – nie als bestanden werten
}

// ComputeStats: Mittelwert, Min, Max, Standardabweichung der Stichprobe (n−1), Cp und Cpk.
// Mit nur einem Stück oder ohne Streuung sind s bzw. Cp/Cpk nicht berechenbar; Note nennt den Grund.
func ComputeStats(vals []float64, lower, upper *float64) Stats {
	st := Stats{N: len(vals)}
	if st.N == 0 {
		st.Note = "keine Werte"
		return st
	}
	st.Min, st.Max = vals[0], vals[0]
	// Welford: stabil auch bei sehr großen oder sehr ähnlichen Werten
	mean, m2 := 0.0, 0.0
	same := true // genau identische Werte: keine Streuung, ohne Rundungsrauschen
	for i, v := range vals {
		d := v - mean
		mean += d / float64(i+1)
		m2 += d * (v - mean)
		st.Min = math.Min(st.Min, v)
		st.Max = math.Max(st.Max, v)
		if v != vals[0] {
			same = false
		}
	}
	if same {
		mean, m2 = vals[0], 0
	}
	st.Mean = mean
	if math.IsNaN(st.Mean) || math.IsInf(st.Mean, 0) {
		st.Note = "Mittelwert nicht berechenbar (Zahlenbereich überschritten)"
		st.Overflow = true
		return st
	}
	if st.N < 2 {
		st.Note = "Standardabweichung nicht berechenbar (nur 1 Stück)"
		return st
	}
	s := math.Sqrt(m2 / float64(st.N-1))
	if math.IsNaN(s) || math.IsInf(s, 0) {
		st.Note = "Standardabweichung nicht berechenbar (Zahlenbereich überschritten)"
		st.Overflow = true
		return st
	}
	if s == 0 && !same { // verschiedene Werte, aber die Streuung geht im Zahlenbereich unter
		st.Note = "Standardabweichung nicht berechenbar (Zahlenbereich unterschritten)"
		st.Overflow = true
		return st
	}
	st.S, st.HasS = s, true
	// nur exakt identische Werte gelten als „keine Streuung“
	if same {
		st.Note = "Cp und Cpk nicht berechenbar (alle Werte gleich)"
		return st
	}
	if lower != nil && upper != nil {
		st.Cp, st.HasCp = (*upper-*lower)/(6*st.S), true
	}
	switch {
	case lower != nil && upper != nil:
		st.Cpk = math.Min((*upper-st.Mean)/(3*st.S), (st.Mean-*lower)/(3*st.S))
		st.HasCpk = true
	case upper != nil:
		st.Cpk, st.HasCpk = (*upper-st.Mean)/(3*st.S), true
	case lower != nil:
		st.Cpk, st.HasCpk = (st.Mean-*lower)/(3*st.S), true
	default:
		st.Note = "Cp und Cpk nicht berechenbar (keine Grenzen)"
	}
	if st.HasCp && (math.IsNaN(st.Cp) || math.IsInf(st.Cp, 0)) {
		st.Cp, st.HasCp = 0, false
	}
	if st.HasCpk && (math.IsNaN(st.Cpk) || math.IsInf(st.Cpk, 0)) {
		st.Cpk, st.HasCpk = 0, false
	}
	if !st.HasCpk && st.Note == "" {
		st.Note = "Cp und Cpk nicht berechenbar (Zahlenbereich überschritten)"
		st.Overflow = true
	}
	return st
}

// Verdict ist die Bewertung eines Merkmals.
type Verdict struct {
	Feature Feature
	Mode    string // tatsächlich angewandte Auswertungsart
	Stats   Stats  // nur bei Zahlenmerkmalen
	Numeric bool
	OK      *bool // nil = nicht zu bewerten (Text) oder unvollständig ohne Verstoß
	Checked int   // bei i.O./n.i.O.-Merkmalen: Stücke mit Wert (für die Spalte „n“)
	Missing int   // Stücke ohne Wert
	Failed  int   // Stücke mit Verstoß oder Fehler
	Notes   []string
}

// Outcome ist das Ergebnis eines Auftrags.
type Outcome struct {
	Verdicts []Verdict
	Result   string // "ok", "nok" oder "" (unvollständig)
	Missing  int
	Failed   int
}

// Evaluate bewertet einen Auftrag: values[Kürzel][Stück−1] mit pieces Stücken. Die Auswertungsart
// kommt vom Merkmal, sonst orderMode. Mit Statistik gilt der Mindest-Cpk minCpk; ist die
// Statistik nicht berechenbar (ein Stück, keine Streuung, keine Grenzen), wird jedes Stück
// geprüft und die Verdict.Notes nennen den Grund. Ein Verstoß ergibt „nok“ auch bei fehlenden
// Werten; sonst ist die Bewertung erst mit allen Werten möglich.
func Evaluate(fs []Feature, pieces int, values map[string][]Cell, orderMode string, minCpk float64) Outcome {
	if minCpk <= 0 {
		minCpk = DefaultMinCpk
	}
	if orderMode == "" {
		orderMode = ModeEach
	}
	var out Outcome
	for _, f := range fs {
		v := Verdict{Feature: f, Numeric: f.Numeric()}
		cells := values[f.Key]
		cell := func(i int) Cell {
			if i < len(cells) {
				return cells[i]
			}
			return Cell{}
		}
		switch f.Kind {
		case KindText:
			out.Verdicts = append(out.Verdicts, v)
			continue
		case KindPassFail:
			bad := false
			for i := 0; i < pieces; i++ {
				c := cell(i)
				switch {
				case c.OK == nil:
					v.Missing++
				case !*c.OK:
					v.Failed++
					bad = true
				}
			}
			v.Checked = pieces - v.Missing
			ok := !bad
			if bad || v.Missing == 0 {
				v.OK = &ok
			}
		default:
			mode := f.Mode
			if mode == "" {
				mode = orderMode
			}
			var nums []float64
			for i := 0; i < pieces; i++ {
				c := cell(i)
				switch {
				case c.Err != "" && !c.Missing:
					v.Failed++
				case c.Num == nil:
					v.Missing++
				default:
					nums = append(nums, *c.Num)
					if !Within(*c.Num, f.Lower, f.Upper) {
						v.Failed++ // nur für „jedes Stück“ maßgebend, unten ggf. neu gesetzt
					}
				}
			}
			v.Stats = ComputeStats(nums, f.Lower, f.Upper)
			errCells := 0
			for i := 0; i < pieces; i++ {
				if c := cell(i); c.Err != "" && !c.Missing {
					errCells++
				}
			}
			v.Mode = mode
			switch {
			case mode == ModeMean && len(nums) > 0:
				v.Failed = errCells
				if math.IsNaN(v.Stats.Mean) || math.IsInf(v.Stats.Mean, 0) || !Within(v.Stats.Mean, f.Lower, f.Upper) {
					v.Failed++
				}
			case mode == ModeStats && len(nums) > 0:
				if v.Stats.HasCpk {
					v.Failed = errCells
					if v.Stats.Cpk < minCpk {
						v.Failed++
					}
				} else {
					// ohne berechenbaren Cpk (ein Stück, alle Werte gleich, keine Grenze, Zahlenbereich): nie i.O.
					v.Failed = errCells + 1
					v.Notes = append(v.Notes, v.Stats.Note+" – nicht bewertbar (zählt als nicht bestanden)")
				}
			default:
				v.Mode = ModeEach
			}
			// Mittelwert und Statistik gelten erst mit allen Werten; nur „jedes Stück“ darf mit
			// Teilwerten vorzeitig n.i.O. sein (ein Stück außerhalb bleibt außerhalb).
			if v.Missing == 0 || (v.Failed > 0 && mode == ModeEach) {
				ok := v.Failed == 0
				v.OK = &ok
			}
			if v.Mode == ModeEach && mode != ModeEach && len(v.Notes) == 0 && len(nums) == 0 {
				v.Notes = append(v.Notes, "keine Werte")
			}
		}
		out.Missing += v.Missing
		if v.OK != nil && !*v.OK {
			out.Failed++
		}
		out.Verdicts = append(out.Verdicts, v)
	}
	switch {
	case out.Failed > 0:
		out.Result = "nok"
	case out.Missing == 0:
		out.Result = "ok"
	}
	return out
}

// LowerText und UpperText: die Grenzen als Text für Kopfzeilen (leer, wenn nicht gesetzt).
func (f Feature) LowerText() string { return limitText(f.Lower) }
func (f Feature) UpperText() string { return limitText(f.Upper) }

func limitText(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}
