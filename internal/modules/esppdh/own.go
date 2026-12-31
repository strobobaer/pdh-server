package esppdh

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"pdh/internal/core/formula"
)

// Eigene Vorlagen: Eine eigene Vorlage baut immer auf einer mitgelieferten auf (Grundlage) und ergänzt sie nur. Baustein,
// Pins, feste Schutzwerte, Gefahrenhinweis, Anschluss und Einkaufsliste kommen aus der Grundlage und lassen sich nicht ändern.
// Die freien Texte prüft das PDH nicht: Sie können der Schaltung widersprechen. Deshalb stehen sie immer getrennt (OwnExtra),
// als „vom PDH nicht geprüft“ und mit dem Hinweis, dass die Grundlage gilt. Gespeichert wird nur Own; die fertige Vorlage baut
// Compose jedes Mal neu, damit Änderungen an den Sicherheitshinweisen der Grundlage auch eigene Vorlagen erreichen.

// OwnInput: Name des Hauptwerts in der Rechnung einer eigenen Vorlage.
const OwnInput = "WERT"

// ownOrder: eigene Vorlagen stehen hinter den mitgelieferten.
const ownOrder = 1000

const (
	ownMaxLines = 12
	ownMaxLine  = 400
)

// Own ist, was eine eigene Vorlage selbst festlegt.
type Own struct {
	Base     string               `json:"base"`
	Name     string               `json:"name"`
	Measures string               `json:"measures"`
	Needs    string               `json:"needs"`             // zusätzlich zur Grundlage
	Check    string               `json:"check"`             // zusätzlich zur Grundlage
	Answers  map[string]OwnAnswer `json:"answers,omitempty"` // Angaben der Grundlage mit eigener Vorgabe
	Calc     *OwnCalc             `json:"calc,omitempty"`
	Min      string               `json:"min"` // Vorgabe der Grenzen
	Max      string               `json:"max"`
	Danger   []string             `json:"danger,omitempty"` // zusätzlich zur Grundlage
	Steps    []string             `json:"steps,omitempty"`
	Parts    []OwnPart            `json:"parts,omitempty"`
}

// OwnAnswer: Vorgabe einer Angabe; Fixed = wird beim Anlegen nicht gefragt.
type OwnAnswer struct {
	Value string `json:"value"`
	Fixed bool   `json:"fixed,omitempty"`
}

// OwnCalc: Größe, die das PDH aus dem Hauptwert rechnet.
type OwnCalc struct {
	Label    string `json:"label"`
	Unit     string `json:"unit"`
	Decimals int    `json:"decimals"`
	Formula  string `json:"formula"` // einziger Bezug: WERT
}

// OwnPart: zusätzliche Zeile der Einkaufsliste.
type OwnPart struct {
	Qty  string `json:"qty"`
	Name string `json:"name"`
	Note string `json:"note"`
}

// OwnExtra: freie Texte einer eigenen Vorlage, vom PDH nicht geprüft. Wer sie zeigt, nennt das dabei.
type OwnExtra struct {
	Needs, Check  string
	Danger, Steps []string
	Parts         []OwnPart
}

// Any: ob es etwas zu zeigen gibt.
func (e OwnExtra) Any() bool {
	return e.Needs != "" || e.Check != "" || len(e.Danger)+len(e.Steps)+len(e.Parts) > 0
}

// ownClean: einzeilig, ohne Steuerzeichen.
func ownClean(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// Clean bringt alle Texte auf eine Zeile und lässt leere Zeilen weg.
func (o *Own) Clean() {
	for _, p := range []*string{&o.Base, &o.Name, &o.Measures, &o.Needs, &o.Check, &o.Min, &o.Max} {
		*p = ownClean(*p)
	}
	lines := func(in []string) (out []string) {
		for _, s := range in {
			if s = ownClean(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	o.Danger, o.Steps = lines(o.Danger), lines(o.Steps)
	var parts []OwnPart
	for _, p := range o.Parts {
		if p = (OwnPart{ownClean(p.Qty), ownClean(p.Name), ownClean(p.Note)}); p != (OwnPart{}) {
			parts = append(parts, p)
		}
	}
	o.Parts = parts
	answers := map[string]OwnAnswer{}
	for k, a := range o.Answers {
		answers[k] = OwnAnswer{ownClean(a.Value), a.Fixed}
	}
	o.Answers = answers
	if c := o.Calc; c != nil {
		c.Label, c.Unit, c.Formula = ownClean(c.Label), ownClean(c.Unit), ownClean(c.Formula)
		if c.Label == "" && c.Formula == "" {
			o.Calc = nil
		}
	}
}

// CalcProblem: warum auf dieser Vorlage keine eigene Rechnung geht ("" = geht).
func (t Template) CalcProblem() string {
	switch {
	case t.Derived != nil:
		return "Diese Grundlage rechnet schon selbst."
	case t.Threshold != "":
		return "Bei dieser Grundlage entscheidet eine Schwelle; eine zweite Rechnung geht nicht."
	case t.Hourly || slices.ContainsFunc(t.Values, func(v TemplateValue) bool { return v.Key == t.Main && v.Meter == MeterCounter }):
		return "Diese Grundlage zählt und beginnt nach einem Neustart bei 0; daraus lässt sich keine eigene Größe rechnen."
	}
	return ""
}

// CanFix: ob die Angabe fest vorgegeben werden kann. Eigene Zahlen der Grundlage (Schwelle, Grundmaß) gehören zum Gerät.
func (q Question) CanFix() bool { return q.Field != "" }

// Compose baut die fertige Vorlage unter dem Schlüssel key in der Fassung version. Meldungen (für die Person) sagen, was
// nicht passt; dann ist die Vorlage nicht zu verwenden.
func (o Own) Compose(key string, version int) (Template, []string) {
	o.Clean()
	base, ok := TemplateByKey(o.Base)
	if !ok {
		return Template{}, []string{"Die Grundlage gibt es nicht."}
	}
	var msgs []string
	bad := func(format string, a ...any) { msgs = append(msgs, fmt.Sprintf(format, a...)) }
	length := func(what, s string, min, max int) {
		if n := utf8.RuneCountInString(s); n < min {
			bad("%s: bitte ausfüllen (mindestens %d Zeichen).", what, min)
		} else if n > max {
			bad("%s: höchstens %d Zeichen.", what, max)
		}
	}
	length("Name", o.Name, 3, 60)
	length("Gemessen wird", o.Measures, 5, 300)
	length("Du brauchst", o.Needs, 0, 300)
	length("Probe", o.Check, 0, ownMaxLine)
	for _, x := range []struct {
		what string
		list []string
	}{{"Weitere Gefahrenhinweise", o.Danger}, {"Weitere Schritte", o.Steps}} {
		if len(x.list) > ownMaxLines {
			bad("%s: höchstens %d Zeilen.", x.what, ownMaxLines)
		}
		for _, s := range x.list {
			length(x.what, s, 1, ownMaxLine)
		}
	}
	if len(o.Parts) > ownMaxLines {
		bad("Weitere Teile: höchstens %d Zeilen.", ownMaxLines)
	}
	for _, p := range o.Parts {
		length("Weitere Teile, Menge", p.Qty, 1, 12)
		length("Weitere Teile, Bezeichnung", p.Name, 2, 150)
		length("Weitere Teile, Hinweis", p.Note, 0, 200)
	}

	t := base
	t.Key, t.Version, t.Order, t.BaseVersion, t.OwnBase = key, version, ownOrder, base.Version, base.Name
	t.Name, t.Measures = o.Name, o.Measures
	// freie Texte nie unter die geprüften mischen: Sie könnten der Schutzschaltung widersprechen
	t.Extra = OwnExtra{Needs: o.Needs, Check: o.Check, Danger: o.Danger, Steps: o.Steps, Parts: o.Parts}
	t.Values = slices.Clone(base.Values)

	// Angaben: eigene Vorgaben und fest vorgegebene
	t.Fixed = maps.Clone(base.Fixed)
	if t.Fixed == nil {
		t.Fixed = map[string]string{}
	}
	known := map[string]bool{}
	for _, q := range base.Questions {
		known[q.Name()] = true
		if a, ok := o.Answers[q.Name()]; ok && a.Fixed && q.CanFix() {
			if a.Value == "" && q.Required {
				bad("„%s“ soll fest sein, es fehlt der Wert.", q.Label)
			}
			t.Fixed[q.Field] = a.Value
		}
	}
	t.Questions = nil
	for _, q := range base.Questions {
		a, has := o.Answers[q.Name()]
		if has && a.Fixed {
			if q.CanFix() {
				continue
			}
			bad("„%s“ lässt sich nicht fest vorgeben.", q.Label)
		}
		if v, fixed := t.Fixed[q.OnlyKey]; q.OnlyKey != "" && fixed && v != q.OnlyVal {
			continue // gilt nur bei einer anderen, hier ausgeschlossenen Wahl
		}
		if has && a.Value != "" {
			q.Default = a.Value
		}
		t.Questions = append(t.Questions, q)
	}
	for _, k := range slices.Sorted(maps.Keys(o.Answers)) {
		if !known[k] {
			bad("Die Angabe „%s“ gibt es bei dieser Grundlage nicht.", short(k))
		}
	}

	if c := o.Calc; c != nil {
		length("Rechnung, Name der Größe", c.Label, 2, 60)
		length("Rechnung, Einheit", c.Unit, 0, 20)
		if why := base.CalcProblem(); why != "" {
			bad("Rechnung: %s", why)
		} else if why := ownFormulaProblem(c.Formula); why != "" {
			bad("Rechnung: %s", why)
		} else if c.Decimals < 0 || c.Decimals > 6 {
			bad("Rechnung: 0 bis 6 Nachkommastellen.")
		} else {
			t.Derived = &Derived{Key: "rechnung", Label: c.Label, Unit: c.Unit, Decimals: c.Decimals, Input: OwnInput, Calc: c.Formula}
			t.LimitLabel, t.LimitUnit, t.UnitFrom = c.Label, c.Unit, ""
			if f := base.UnitFrom; f != "" { // sonst rechnete dieselbe Formel mit bar, mbar oder kPa
				if a := o.Answers[f]; !a.Fixed || a.Value == "" {
					bad("Rechnung: Bitte die Angabe „%s“ fest vorgeben. Die Formel stimmt nur für eine Einheit.", base.question(f).Label)
				}
				t.Derived.CalcUnitField, t.Derived.CalcUnit = f, t.Fixed[f]
			}
		}
	}

	lo, err1 := ParseLimit(o.Min)
	hi, err2 := ParseLimit(o.Max)
	switch {
	case err1 != nil:
		bad("Mindestens: %s", err1)
	case err2 != nil:
		bad("Höchstens: %s", err2)
	case lo != nil && hi != nil && *lo >= *hi:
		bad("Grenzen: „Mindestens“ muss kleiner sein als „Höchstens“.")
	}
	t.LimitMin, t.LimitMax = o.Min, o.Max

	if len(msgs) > 0 {
		return t, msgs
	}
	if err := t.check(); err != nil {
		return t, []string{ownCheckText(err)}
	}
	return t, nil
}

// ownCheckText: Meldung aus der gemeinsamen Prüfung für die Person.
func ownCheckText(err error) string {
	s := err.Error()
	if r, n := utf8.DecodeRuneInString(s); n > 0 {
		s = string(unicode.ToUpper(r)) + s[n:]
	}
	return s
}

// ownFormulaProblem: warum die Rechnung nicht geht ("" = geht).
func ownFormulaProblem(src string) string {
	if src == "" {
		return "die Formel fehlt."
	}
	if utf8.RuneCountInString(src) > 500 {
		return "die Formel darf höchstens 500 Zeichen lang sein."
	}
	f, err := formula.Parse(src)
	if err != nil {
		return err.Error()
	}
	refs := f.Refs()
	if len(refs) == 0 {
		return "die Formel muss „" + OwnInput + "“ enthalten – das ist der Messwert des Geräts."
	}
	for _, r := range refs {
		if !strings.EqualFold(r, OwnInput) {
			return "„" + short(r) + "“ gibt es hier nicht, nur „" + OwnInput + "“ (der Messwert des Geräts)."
		}
	}
	return ""
}

// calcValue rechnet die Formel für den Messwert raw; NaN = kein Ergebnis (z. B. Teilen durch 0).
func (d Derived) calcValue(raw float64) float64 {
	f, err := formula.Parse(d.Calc)
	if err != nil {
		return math.NaN()
	}
	v, ok := f.Eval(func(string) (float64, bool) { return raw, true })
	if !ok {
		return math.NaN()
	}
	return formula.Round(v, d.Decimals)
}

// Example: ein Rechenbeispiel zur eigenen Formel, zur Kontrolle auf der Seite der Vorlage und im Assistenten. Der Messwert liegt
// im Bereich des Sensors (Angaben „low“ und „high“ aus answers, sonst die Vorgaben): 10, wenn es ihn dort gibt, sonst die Mitte.
func (t Template) Example(answers map[string]string) string {
	if t.Derived == nil || t.Derived.Calc == "" {
		return ""
	}
	d, raw := *t.Derived, 10.0
	params := t.With(answers)
	num := func(k string) (float64, bool) {
		s := params[k]
		if s == "" {
			s = t.question(k).Default
		}
		v, err := ParseLimit(s)
		if err != nil || v == nil {
			return 0, false
		}
		return *v, true
	}
	if a, ok1 := num("low"); ok1 {
		if b, ok2 := num("high"); ok2 && a != b && (raw < min(a, b) || raw > max(a, b)) {
			raw = (a + b) / 2
		}
	}
	in := OwnInput + " = " + ExactNumber(raw)
	v := d.calcValue(raw)
	if math.IsNaN(v) {
		return in + " ergibt keinen Wert"
	}
	return strings.TrimSpace(in + " ergibt " + ExactNumber(v) + " " + d.Unit)
}
