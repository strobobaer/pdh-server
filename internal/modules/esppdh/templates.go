package esppdh

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Vorlagen für Messaufgaben: „Ich will … messen“ statt „Ich brauche Baustein X an Pin Y“. Die
// mitgelieferten Vorlagen liegen als Dateien unter templates/ im Programm, je mit Schlüssel und
// Fassung. Beim Laden prüft templatesLoad jede gegen Bausteine, Platinen und Werte; eine fehlerhafte
// Datei fällt schon im Test auf (TestTemplatesValid). Kennwörter stehen nie in einer Vorlage.
//
// Wer Bausteine, Pins, Werte oder Angaben einer Vorlage ändert, erhöht ihre Fassung (version).
// Vorhandene Geräte bleiben, wie sie sind; ihre Seite zeigt dann „neuere Fassung vorhanden“.

//go:embed templates/*.json
var templateFiles embed.FS

// Art der Messstelle, die eine Vorlage zu einem Wert anlegt. MeterCounter: Rohstand und darüber
// eine berechnete Messstelle, die nur Zuwächse zählt – der Zähler des Geräts beginnt nach einem
// Neustart bei 0.
const (
	MeterNone    = ""
	MeterInstant = "instant"
	MeterCounter = "counter"
)

// Template ist eine Vorlage.
type Template struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Order   int    `json:"order"`

	Name     string   `json:"name"`
	Icon     string   `json:"icon"`
	Measures string   `json:"measures"` // was gemessen wird
	Needs    string   `json:"needs"`    // was man dafür braucht
	Danger   []string `json:"danger"`   // Hinweis vor dem Anschlussbild, zu bestätigen

	Kind       string                       `json:"kind"`       // Baustein
	Fixed      map[string]string            `json:"fixed"`      // feste Felder des Bausteins
	Pins       map[string]map[string]string `json:"pins"`       // Platine → Pins
	Unsuitable map[string]string            `json:"unsuitable"` // Platine → Grund
	Questions  []Question                   `json:"questions"`  // Schritt „Angaben“

	Values []TemplateValue `json:"values"` // Werte, die zugeordnet werden
	Main   string          `json:"main"`   // Hauptwert (Ampel, Widget)
	Hourly bool            `json:"hourly"` // die Grenzen gelten der Menge je Stunde, nicht dem Wert

	Derived *Derived `json:"derived"` // nil = der Hauptwert gilt, wie das Gerät ihn sendet

	LimitLabel string `json:"limit_label"`
	LimitUnit  string `json:"limit_unit"` // leer = Einheit des Hauptwerts, siehe For
	UnitFrom   string `json:"-"`          // Angabe, die die Einheit des Hauptwerts bestimmt

	// nur eigene Vorlagen (own.go)
	OwnBase            string   `json:"-"` // Name der Grundlage, leer = mitgeliefert
	BaseVersion        int      `json:"-"` // Fassung der Grundlage
	LimitMin, LimitMax string   `json:"-"` // Vorgabe der Grenzen
	Extra              OwnExtra `json:"-"`

	Threshold string `json:"threshold"` // Angabe, ab der StateOn gilt ("" = keine)
	StateOn   string `json:"state_on"`
	StateOff  string `json:"state_off"`

	Parts  []Part   `json:"parts"`  // Einkaufsliste ohne Platine und Netzteil
	Wiring []string `json:"wiring"` // Schritte zum Anschließen
	Check  string   `json:"check"`  // woran man einen plausiblen Wert erkennt
}

// Question ist eine Angabe: entweder ein Feld des Bausteins (Field; Beschriftung, Hilfe und
// Prüfung von dort) oder eine eigene Zahl der Vorlage (Key).
type Question struct {
	Field   string  `json:"field"`
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Help    string  `json:"help"`
	Default string  `json:"default"`
	Unit    string  `json:"unit"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`

	// aus dem Baustein ergänzt
	Type     string   `json:"-"` // number | select
	Options  []string `json:"-"`
	Required bool     `json:"-"`
	OnlyKey  string   `json:"-"` // zählt nur, wenn diese Angabe …
	OnlyVal  string   `json:"-"` // … diesen Wert hat
}

// Name: Name des Formularfelds.
func (q Question) Name() string {
	if q.Field != "" {
		return q.Field
	}
	return q.Key
}

// Derived: Größe, die das PDH aus dem Hauptwert rechnet (berechneter Wert): Angabe Base − Hauptwert + Korrektur. Die
// Korrektur kommt aus der letzten Kalibrierung. Ampel, Grenzen und Messstelle gelten dieser Größe.
type Derived struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Unit     string `json:"unit"`
	Base     string `json:"base"` // eigene Angabe der Vorlage
	Decimals int    `json:"decimals"`
	Input    string `json:"input"`    // Kurzname des Hauptwerts in der Formel
	Accuracy string `json:"accuracy"` // was über die Genauigkeit bekannt ist, samt Quelle

	// Calc: eigene Formel über Input (eigene Vorlagen, own.go) – ohne Angabe, Korrektur und Kalibrierung
	Calc string `json:"-"`
	// CalcUnit: feste Einheit, in der die Formel den Hauptwert erwartet (Feld des Bausteins und Wert, leer = keine)
	CalcUnitField, CalcUnit string `json:"-"`
}

// UnitMoved: Am Baustein steht eine andere Einheit als die, für die die eigene Formel gemacht ist.
func (d Derived) UnitMoved(block map[string]string) bool {
	return d.CalcUnitField != "" && strings.TrimSpace(block[d.CalcUnitField]) != d.CalcUnit
}

// Calibrates: ob die Vorlage eine Kalibrierung kennt.
func (t Template) Calibrates() bool { return t.Derived != nil && t.Derived.Calc == "" }

// With: Angaben samt den fest vorgegebenen Feldern; eine nicht leere Angabe geht vor.
func (t Template) With(answers map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range t.Fixed {
		out[k] = v
	}
	for k, v := range answers {
		if _, fixed := out[k]; v != "" || !fixed {
			out[k] = v
		}
	}
	return out
}

// round rundet auf die Stellen des berechneten Werts.
func (d Derived) round(x float64) float64 {
	p := math.Pow10(d.Decimals)
	return math.Round(x*p) / p
}

// Value: Größe zum Hauptwert raw; NaN = eine eigene Formel hat dafür kein Ergebnis.
func (d Derived) Value(base, corr, raw float64) float64 {
	if d.Calc != "" {
		return d.calcValue(raw)
	}
	return d.round(base + corr - raw)
}

// Formula: dieselbe Rechnung als Formel eines berechneten Werts. Die Konstante hat höchstens vier Stellen.
func (d Derived) Formula(base, corr float64) string {
	if d.Calc != "" {
		return d.Calc
	}
	return ExactNumber(math.Round((base+corr)*1e4)/1e4) + " - " + d.Input
}

// TemplateValue: ein Wert des Bausteins, den die Vorlage zuordnet, und die Art der Messstelle dazu.
type TemplateValue struct {
	Key   string `json:"key"`
	Meter string `json:"meter"`

	Label string `json:"-"` // aus dem Baustein
	Unit  string `json:"-"`
}

// Part ist eine Zeile der Einkaufsliste.
type Part struct {
	Qty  string `json:"qty"`
	Name string `json:"name"`
	Note string `json:"note"`
	// When: nur bei diesen Antworten nötig (Feld → Wert); leer = immer
	When map[string]string `json:"when"`
	// Per: Qty gilt je Stück dieser Angabe (Feld mit ganzen Zahlen zur Auswahl, z. B. sensors); BuyParts nennt die Gesamtmenge
	Per string `json:"per"`
}

// For: die Vorlage zu den Feldern params eines Geräts – Werte, die es mit diesen Feldern nicht gibt (Luftdruck
// ohne BME280), fallen weg, die Einheiten stimmen. Wer Werte oder Einheiten eines Geräts zeigt, nimmt diese Fassung.
func (t Template) For(params map[string]string) Template {
	units := map[string]blockValue{}
	for _, v := range valuesOf(t.Kind, t.With(params)) {
		units[v.key] = v
	}
	var list []TemplateValue
	for _, v := range t.Values {
		bv, ok := units[v.Key]
		if !ok {
			continue
		}
		v.Unit = bv.unit
		if v.Key == t.Main && bv.unitField != "" && t.Derived == nil {
			t.LimitUnit = bv.unit
		}
		list = append(list, v)
	}
	t.Values = list
	return t
}

// BuyParts: Einkaufsliste zu den Antworten params, immer mit Gesamtmengen. Eine noch offene Frage lässt das Teil stehen, für
// die Menge gilt dann ihre Vorgabe.
func (t Template) BuyParts(params map[string]string) []Part {
	var out []Part
	params = t.With(params)
next:
	for _, p := range t.Parts {
		for k, want := range p.When {
			if got := params[k]; got != "" && got != want {
				continue next
			}
		}
		if p.Per != "" {
			per := params[p.Per]
			if per == "" {
				per = t.question(p.Per).Default
			}
			qty, err1 := strconv.Atoi(p.Qty)
			n, err2 := strconv.Atoi(strings.TrimSpace(per))
			if err1 == nil && err2 == nil { // sonst (von Hand geänderter Wert) bleibt die Menge je Stück mit Zusatz stehen
				p.Qty = strconv.Itoa(qty * n)
			} else {
				p.Note = strings.TrimSuffix("je Stück zu „"+t.question(p.Per).Label+"“; "+p.Note, "; ")
			}
		}
		out = append(out, p)
	}
	return out
}

var templatesOnce = sync.OnceValues(func() ([]Template, error) {
	entries, err := templateFiles.ReadDir("templates")
	if err != nil {
		return nil, err
	}
	var out []Template
	for _, e := range entries {
		raw, err := templateFiles.ReadFile("templates/" + e.Name())
		if err != nil {
			return nil, err
		}
		t, err := parseTemplate(raw)
		if err != nil {
			return nil, fmt.Errorf("Vorlage %s: %w", e.Name(), err)
		}
		if t.Key+".json" != e.Name() {
			return nil, fmt.Errorf("Vorlage %s: Schlüssel %q passt nicht zum Dateinamen", e.Name(), t.Key)
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b Template) int { return a.Order - b.Order })
	return out, nil
})

// Templates: die mitgelieferten Vorlagen in fester Reihenfolge. Nur lesen.
func Templates() ([]Template, error) { return templatesOnce() }

// TemplateByKey: Vorlage zum Schlüssel.
func TemplateByKey(key string) (Template, bool) {
	list, _ := Templates()
	for _, t := range list {
		if t.Key == key {
			return t, true
		}
	}
	return Template{}, false
}

// parseTemplate liest und prüft eine Vorlage.
func parseTemplate(raw []byte) (Template, error) {
	var t Template
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return t, err
	}
	err := t.check()
	return t, err
}

// check prüft die Vorlage gegen Bausteine, Platinen und Werte und ergänzt, was aus dem Baustein kommt.
func (t *Template) check() error {
	def, ok := blockDef(t.Kind)
	switch {
	case t.Key == "" || t.Version < 1 || t.Name == "" || t.Measures == "" || t.Needs == "" || t.Check == "":
		return fmt.Errorf("Schlüssel, Fassung, Name oder Beschreibung fehlt")
	case !ok:
		return fmt.Errorf("Baustein %q gibt es nicht", t.Kind)
	case len(t.Danger) == 0:
		return fmt.Errorf("der Hinweis auf elektrische Gefahr fehlt")
	case len(t.Parts) == 0 || len(t.Wiring) == 0:
		return fmt.Errorf("Einkaufsliste oder Anschluss fehlt")
	}
	fields := map[string]Field{}
	for _, f := range def.Fields {
		fields[f.Key] = f
	}
	for k := range t.Fixed {
		if _, ok := fields[k]; !ok {
			return fmt.Errorf("festes Feld %q gibt es am Baustein nicht", k)
		}
	}
	for i := range t.Questions {
		q := &t.Questions[i]
		if q.Field == "" {
			if q.Key == "" || q.Label == "" || q.Max <= q.Min || fields[q.Key].Key != "" {
				return fmt.Errorf("Angabe %d unvollständig", i+1)
			}
			q.Type, q.Required = "number", true
			continue
		}
		f, ok := fields[q.Field]
		if !ok || f.Type == "pin" {
			return fmt.Errorf("Angabe %q ist kein Feld des Bausteins", q.Field)
		}
		q.Label, q.Help, q.Type, q.Options, q.Required = f.Label, f.Help, f.Type, f.Options, f.Required
		q.Min, q.Max, q.OnlyKey, q.OnlyVal = f.min, f.max, f.onlyIfKey, f.onlyIfValue
		if q.Default == "" {
			q.Default = f.Default
		}
	}
	for _, p := range t.Parts {
		if p.Per == "" {
			continue
		}
		if _, err := strconv.Atoi(p.Qty); err != nil || len(fields[p.Per].Options) == 0 {
			return fmt.Errorf("Teil %q: Menge je %q geht nicht", p.Name, p.Per)
		}
		for _, o := range fields[p.Per].Options {
			if n, err := strconv.Atoi(o); err != nil || n < 1 {
				return fmt.Errorf("Teil %q: %q hat keine Anzahl zur Auswahl", p.Name, p.Per)
			}
		}
	}
	units := map[string]blockValue{}
	for _, v := range blockValues[t.Kind] {
		units[v.key] = v
	}
	main := false
	for i := range t.Values {
		v := &t.Values[i]
		bv, ok := units[v.Key]
		if !ok || (v.Meter != MeterNone && v.Meter != MeterInstant && v.Meter != MeterCounter) {
			return fmt.Errorf("Wert %q oder seine Messstelle gibt es nicht", v.Key)
		}
		v.Label, v.Unit = bv.label, bv.unit
		if v.Key == t.Main {
			main = true
			t.UnitFrom = bv.unitField
			if t.Derived != nil && t.Derived.Calc != "" { // die Einheit der Grenzen kommt aus der eigenen Rechnung
				t.UnitFrom = ""
			} else if bv.onlyKey != "" || (t.LimitUnit == "") != (bv.unitField != "") {
				return fmt.Errorf("Hauptwert %q: Einheit der Grenzen passt nicht oder den Wert gibt es nicht immer", v.Key)
			}
		}
		if v.Key == t.Main && t.Hourly && v.Meter != MeterCounter {
			return fmt.Errorf("eine Menge je Stunde braucht eine Zähler-Messstelle")
		}
	}
	if !main {
		return fmt.Errorf("Hauptwert %q ist nicht unter den Werten", t.Main)
	}
	if t.Threshold != "" && (t.StateOn == "" || t.StateOff == "" || !slices.ContainsFunc(t.Questions, func(q Question) bool { return q.Key == t.Threshold })) {
		return fmt.Errorf("Schwelle %q ohne Angabe oder Zustände", t.Threshold)
	}
	if d := t.Derived; d != nil {
		own := d.Calc != "" || slices.ContainsFunc(t.Questions, func(q Question) bool { return q.Key != "" && q.Key == d.Base && q.Min > 0 })
		if d.Key == "" || d.Label == "" || d.Input == "" || (d.Accuracy == "" && d.Calc == "") || d.Unit != t.LimitUnit || d.Decimals < 0 || d.Decimals > 6 || !own || t.Hourly || t.Threshold != "" {
			return fmt.Errorf("abgeleitete Größe unvollständig oder mit Schwelle bzw. Stundenmenge kombiniert")
		}
	}
	for _, b := range boards {
		if b.Key == BoardOther {
			continue
		}
		pins, has := t.Pins[b.Key]
		if why := t.Unsuitable[b.Key]; (why != "") == has {
			return fmt.Errorf("Platine %s: genau eins von Pins und Grund ist nötig", b.Key)
		}
		if !has {
			continue
		}
		for _, f := range def.Fields {
			if f.Type == "pin" && !slices.Contains(b.PinsFor(f), pins[f.Key]) {
				return fmt.Errorf("Platine %s: %s = %q geht nicht", b.Key, f.Key, pins[f.Key])
			}
		}
		for _, answers := range t.choices() {
			blk, msgs := t.Block(b.Key, answers)
			if msgs = append(msgs, ValidateBlocks(b, []Block{blk})...); len(msgs) > 0 {
				return fmt.Errorf("Platine %s: %s", b.Key, strings.Join(msgs, " "))
			}
		}
	}
	return nil
}

// Defaults: die Vorgaben aller Angaben.
func (t Template) Defaults() map[string]string {
	out := map[string]string{}
	for _, q := range t.Questions {
		if q.OnlyKey == "" && q.Default != "" {
			out[q.Name()] = q.Default
		}
	}
	return out
}

// choices: die Vorgaben, dazu je Feld, das nur bei einer bestimmten Wahl zählt, die Vorgaben mit dieser Wahl – sonst fiele eine
// falsche Vorgabe erst beim Anlegen eines Geräts auf. Felder ohne Vorgabe (dort muss die Person etwas eintragen) bleiben weg.
func (t Template) choices() []map[string]string {
	out := []map[string]string{t.Defaults()}
	def, _ := blockDef(t.Kind)
	for _, f := range def.Fields {
		if f.onlyIfKey == "" {
			continue
		}
		v := t.Fixed[f.Key]
		q := t.question(f.Key)
		if v == "" {
			v = q.Default
		}
		if w, fixed := t.Fixed[f.onlyIfKey]; v == "" || (fixed && w != f.onlyIfValue) {
			continue
		}
		a := t.Defaults()
		a[f.onlyIfKey] = f.onlyIfValue
		if q.Field != "" {
			a[f.Key] = v
		}
		out = append(out, a)
	}
	return out
}

// SuggestBoard: vorgeschlagene Platine je nach Anschluss (Anwender 28.12.2026).
func SuggestBoard(wired bool) string {
	if wired {
		return "olimex-poe"
	}
	return "esp32dev"
}

// BoardProblem: warum die Platine für diese Vorlage und diesen Anschluss nicht geht ("" = geht).
func (t Template) BoardProblem(boardKey string, wired bool) string {
	b, ok := BoardByKey(boardKey)
	switch {
	case !ok:
		return "Diese Platine gibt es nicht."
	case b.Key == BoardOther:
		return "Die Pins dieser Platine kennt das PDH nicht – bitte „Neues Gerät“ statt einer Vorlage nehmen."
	case t.Unsuitable[b.Key] != "":
		return t.Unsuitable[b.Key]
	case wired && !b.Ethernet:
		return "Diese Platine hat keinen Netzwerkanschluss (Kabel)."
	}
	return ""
}

// Block: Baustein der Vorlage auf der Platine mit den Angaben answers; Meldungen nur zu eigenen
// Angaben der Vorlage – den Baustein selbst prüft ValidateBlocks.
func (t Template) Block(boardKey string, answers map[string]string) (Block, []string) {
	p := map[string]string{}
	for k, v := range t.Fixed {
		p[k] = v
	}
	for k, v := range t.Pins[boardKey] {
		p[k] = v
	}
	var msgs []string
	all := t.With(answers)
	for _, q := range t.Questions {
		v := strings.TrimSpace(answers[q.Name()])
		if q.Field != "" {
			if v != "" && (q.OnlyKey == "" || all[q.OnlyKey] == q.OnlyVal) {
				p[q.Field] = v
			}
			continue
		}
		if _, err := q.Number(v); err != nil {
			msgs = append(msgs, err.Error())
		}
	}
	if _, hi, ok := t.DerivedRange(all); ok && hi <= 0 {
		msgs = append(msgs, fmt.Sprintf("Mit diesen Angaben lässt sich keine %s messen: „%s“ muss größer sein als der kleinste Abstand aller Sensoren zusammen.", t.Derived.Label, t.question(t.Derived.Base).Label))
	}
	return Block{Kind: t.Kind, Nr: 1, Params: p}, msgs
}

// question: Angabe mit diesem Formularnamen.
func (t Template) question(name string) Question {
	for _, q := range t.Questions {
		if q.Name() == name {
			return q
		}
	}
	return Question{}
}

// Hints: Hinweise zu Angaben, die gehen, aber selten gemeint sind. Bürde: Bemessung siehe Feld „burden“ (blocks.go).
func (t Template) Hints(answers map[string]string) []string {
	answers = t.With(answers)
	if t.Kind == KindDistance && t.Derived != nil {
		lo, hi, ok := t.DerivedRange(answers)
		if !ok {
			return nil
		}
		return []string{fmt.Sprintf("Mit diesen Angaben misst die Anordnung %s von %s bis %s %s.", t.Derived.Label, GermanNumber(max(lo, 0)), GermanNumber(hi), t.Derived.Unit)}
	}
	if t.Kind != KindSCT013 || answers["clamp"] != clampCurrentOut {
		return nil
	}
	b, ok := parseNumber(strings.TrimSpace(answers["burden"]), false)
	switch {
	case !ok || b <= 0:
	case b > 20:
		return []string{fmt.Sprintf("Bürde %s Ω: Die Zange misst damit nur bis etwa %s A. Höhere Ströme zeigt sie zu niedrig an und belastet den Pin. Für 100 A höchstens 20 Ω nehmen.", ExactNumber(b), GermanNumber(math.Round(2000/b)))}
	case b < 5:
		return []string{fmt.Sprintf("Bürde %s Ω: Das Signal ist sehr klein, kleine Ströme misst die Zange damit ungenau. Üblich sind 10 bis 20 Ω.", ExactNumber(b))}
	}
	return nil
}

// DerivedRange: was die Anordnung mit den Angaben messen kann (Abstandssensoren). ok falsch: Angaben fehlen.
func (t Template) DerivedRange(answers map[string]string) (lo, hi float64, ok bool) {
	if !t.Calibrates() || t.Kind != KindDistance {
		return 0, 0, false
	}
	num := func(k string) float64 {
		f, err := ParseLimit(answers[k])
		if err != nil || f == nil {
			ok = false
			return 0
		}
		return *f
	}
	ok = true
	base, a, b, n := num(t.Derived.Base), num("low"), num("high"), 2.0
	if answers["sensors"] == "1" {
		n = 1
	}
	return base - n*max(a, b), base - n*min(a, b), ok
}

// Settings: Einstellungen des Bausteins und das Grundmaß in einheitlicher Schreibweise – ändert sich davon etwas, gilt eine
// Kalibrierung nicht mehr. Pins zählen nicht dazu.
func (t Template) Settings(block, answers map[string]string) map[string]string {
	out := map[string]string{}
	norm := func(v string) string {
		if f, err := ParseLimit(v); err == nil && f != nil {
			return ExactNumber(*f)
		}
		return strings.TrimSpace(v)
	}
	def, _ := blockDef(t.Kind)
	for _, f := range def.Fields {
		if f.Type == "pin" || (f.onlyIfKey != "" && out[f.onlyIfKey] != f.onlyIfValue) {
			continue
		}
		v := strings.TrimSpace(block[f.Key])
		if v == "" {
			v = f.Default
		}
		out[f.Key] = norm(v)
	}
	if t.Calibrates() {
		out["_"+t.Derived.Base] = norm(answers[t.Derived.Base])
	}
	return out
}

// Number liest den Wert einer eigenen Angabe.
func (q Question) Number(v string) (float64, error) {
	f, err := ParseLimit(v)
	if err != nil || f == nil || *f < q.Min || *f > q.Max {
		return 0, fmt.Errorf("„%s“ muss eine Zahl von %s bis %s sein.", q.Label, GermanNumber(q.Min), GermanNumber(q.Max))
	}
	return *f, nil
}

// ParseLimit liest eine Zahl mit Dezimalkomma; leer = nil. Ein Punkt, der ein Tausenderpunkt sein
// kann, ist ein Fehler.
func ParseLimit(v string) (*float64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	v, neg := cutMinus(v)
	if ambiguousDecimal(v) {
		return nil, fmt.Errorf("„%s“ ist nicht eindeutig – bitte ohne Tausenderpunkt, Dezimalstellen mit Komma.", short(v))
	}
	f, ok := parseNumber(v, false)
	if !ok {
		return nil, fmt.Errorf("„%s“ ist keine Zahl.", short(v))
	}
	if neg {
		f = -f
	}
	return &f, nil
}

// GermanNumber: Zahl mit Dezimalkomma, höchstens drei Stellen, ohne Tausenderpunkt.
func GermanNumber(f float64) string {
	s := strconv.FormatFloat(f, 'f', 3, 64)
	return strings.Replace(strings.TrimRight(strings.TrimRight(s, "0"), "."), ".", ",", 1)
}

// ExactNumber: Zahl mit Dezimalkomma, ohne zu runden – für Eingaben, die gespeichert und wieder angezeigt werden.
func ExactNumber(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', -1, 64), ".", ",", 1)
}

// ValueTopic: Thema eines Werts des Bausteins der Vorlage.
func (t Template) ValueTopic(slug, key string) string {
	return fmt.Sprintf("esppdh/%s/%s-1/%s", slug, t.Kind, key)
}
