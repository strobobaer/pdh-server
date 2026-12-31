package esppdh

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func ownTank() Own {
	return Own{Base: "druck", Name: " Öltank\n Halle 3 ", Measures: "Der Inhalt des Öltanks in Litern.",
		Answers: map[string]OwnAnswer{"unit": {Value: "m", Fixed: true}, "low": {Value: "0"}, "high": {Value: "2,5"}},
		Calc:    &OwnCalc{Label: "Inhalt", Unit: "l", Decimals: 0, Formula: "WERT * 785,4"},
		Min:     "200", Danger: []string{"", "Öl ist rutschig."}, Steps: []string{"Geber am Boden des Tanks anbringen."},
		Parts: []OwnPart{{"1", "Kugelhahn 1/2 Zoll", ""}, {}}}
}

func TestOwnCompose(t *testing.T) {
	base, _ := TemplateByKey("druck")
	before := len(base.Danger) + len(base.Wiring) + len(base.Parts) + len(base.Fixed)
	x, msgs := ownTank().Compose("eigene-1", 3)
	if len(msgs) > 0 {
		t.Fatal(msgs)
	}
	if x.Key != "eigene-1" || x.Version != 3 || x.Name != "Öltank Halle 3" || x.OwnBase != base.Name || x.BaseVersion != base.Version {
		t.Errorf("Kopf: %+v", x)
	}
	// Sicherheit, Anschluss, Teile und Pins der Grundlage stehen vollständig und zuerst da
	if !reflect.DeepEqual(x.Danger[:len(base.Danger)], base.Danger) || !reflect.DeepEqual(x.Wiring[:len(base.Wiring)], base.Wiring) ||
		!reflect.DeepEqual(x.Parts[:len(base.Parts)], base.Parts) || !reflect.DeepEqual(x.Pins, base.Pins) || x.Fixed["shunt"] != base.Fixed["shunt"] {
		t.Error("Angaben der Grundlage geändert")
	}
	// freie Texte stehen getrennt, nie zwischen den geprüften
	if len(x.Danger) != len(base.Danger) || len(x.Wiring) != len(base.Wiring) || len(x.Parts) != len(base.Parts) || x.Needs != base.Needs || x.Check != base.Check {
		t.Error("eigene Texte stehen unter denen der Grundlage")
	}
	if e := x.Extra; !e.Any() || len(e.Danger) != 1 || len(e.Steps) != 1 || len(e.Parts) != 1 || e.Needs != "" || base.Extra.Any() {
		t.Errorf("eigene Zeilen fehlen oder leere stehen da: %+v", e)
	}
	if x.Derived.UnitMoved(map[string]string{"unit": "m"}) || !x.Derived.UnitMoved(map[string]string{"unit": "bar"}) || (Derived{}).UnitMoved(nil) {
		t.Error("andere Einheit am Baustein nicht erkannt")
	}
	if slices.ContainsFunc(x.Questions, func(q Question) bool { return q.Field == "unit" }) || x.Defaults()["high"] != "2,5" {
		t.Errorf("Angaben: %+v", x.Questions)
	}
	d := x.For(x.Defaults())
	if d.LimitUnit != "l" || d.LimitLabel != "Inhalt" || d.Values[0].Unit != "m" || d.UnitFrom != "" || d.Calibrates() {
		t.Errorf("Einheiten: %q %q %+v", d.LimitUnit, d.LimitLabel, d.Values)
	}
	if v := x.Derived.Value(0, 0, 1.5); v != 1178 || x.Derived.Formula(5, 5) != "WERT * 785,4" || x.Example(nil) != "WERT = 1,25 ergibt 982 l" {
		t.Errorf("Rechnung: %v %s", v, x.Example(nil))
	}
	// Beispielwert aus dem Bereich, auch dem eingegebenen; 10, wenn es ihn gibt
	for _, c := range []struct{ low, high, want string }{{"0", "2", "WERT = 1 "}, {"2", "0", "WERT = 1 "}, {"0", "10", "WERT = 10 "}, {"20", "50", "WERT = 35 "}, {"-1", "x", "WERT = 10 "}} {
		if got := x.Example(map[string]string{"low": c.low, "high": c.high}); !strings.HasPrefix(got, c.want) {
			t.Errorf("Beispiel %s bis %s: %s", c.low, c.high, got)
		}
	}
	blk, msgs := x.Block("esp32dev", x.Defaults())
	if len(msgs) > 0 || blk.Params["unit"] != "m" || blk.Params["shunt"] != base.Fixed["shunt"] {
		t.Errorf("Baustein: %+v %v", blk, msgs)
	}
	// die mitgelieferte Vorlage bleibt unberührt
	if again, _ := TemplateByKey("druck"); len(again.Danger)+len(again.Wiring)+len(again.Parts)+len(again.Fixed) != before || again.Derived != nil {
		t.Error("Grundlage verändert")
	}
}

func TestOwnComposeEveryBase(t *testing.T) {
	list, _ := Templates()
	for _, b := range list {
		x, msgs := Own{Base: b.Key, Name: "Eigene " + b.Name, Measures: b.Measures}.Compose("eigene-1", 1)
		if len(msgs) > 0 {
			t.Errorf("%s: %v", b.Key, msgs)
			continue
		}
		if b.Calibrates() != x.Calibrates() || len(x.Questions) != len(b.Questions) || x.LimitUnit != b.LimitUnit || x.UnitFrom != b.UnitFrom {
			t.Errorf("%s: %+v", b.Key, x)
		}
		// eine Rechnung geht genau dort, wo CalcProblem nichts sagt
		var fixed map[string]OwnAnswer
		if b.UnitFrom != "" {
			fixed = map[string]OwnAnswer{b.UnitFrom: {Value: "mbar", Fixed: true}}
		}
		_, msgs = Own{Base: b.Key, Name: "Eigene", Measures: b.Measures, Answers: fixed, Calc: &OwnCalc{Label: "Größe", Unit: "x", Decimals: 1, Formula: "WERT / 2"}}.Compose("eigene-1", 1)
		if (len(msgs) > 0) != (b.CalcProblem() != "") {
			t.Errorf("%s: Rechnung %v, %q", b.Key, msgs, b.CalcProblem())
		}
	}
	for _, k := range []string{"zaehler", "stueckzahl", "maschine", "plattenstaerke"} {
		if b, _ := TemplateByKey(k); k != "zaehler" && b.CalcProblem() == "" {
			t.Errorf("%s: Rechnung erlaubt", k)
		}
	}
}

// Fest vorgegeben: Fragen, die nur zu einer anderen Wahl gehören, entfallen; die passenden bleiben.
func TestOwnFixedCondition(t *testing.T) {
	has := func(x Template, name string) bool {
		return slices.ContainsFunc(x.Questions, func(q Question) bool { return q.Name() == name })
	}
	o := Own{Base: "maschine", Name: "Pumpe", Measures: "Ob die Pumpe läuft."}
	o.Answers = map[string]OwnAnswer{"clamp": {Value: "30A/1V", Fixed: true}}
	x, msgs := o.Compose("eigene-1", 1)
	if len(msgs) > 0 || has(x, "clamp") || has(x, "burden") {
		t.Errorf("30A/1V: %v %+v", msgs, x.Questions)
	}
	o.Answers = map[string]OwnAnswer{"clamp": {Value: clampCurrentOut, Fixed: true}, "burden": {Value: "20", Fixed: true}}
	x, msgs = o.Compose("eigene-1", 1)
	if len(msgs) > 0 || has(x, "burden") || x.Fixed["burden"] != "20" {
		t.Errorf("100A: %v %+v", msgs, x.Questions)
	}
	o.Answers = map[string]OwnAnswer{"clamp": {Value: clampCurrentOut, Fixed: true}}
	if x, _ = o.Compose("eigene-1", 1); !has(x, "burden") {
		t.Error("Bürde wird nicht mehr gefragt")
	}
}

// Eine Vorgabe, die nur zu einer anderen Wahl gehört, muss schon beim Freigeben stimmen – nicht erst am ersten Gerät.
func TestOwnChecksConditionalDefaults(t *testing.T) {
	o := Own{Base: "maschine", Name: "Pumpe", Measures: "Ob die Pumpe läuft.", Answers: map[string]OwnAnswer{"burden": {Value: "99999"}}}
	if _, msgs := o.Compose("eigene-1", 1); len(msgs) == 0 {
		t.Error("ungültige Bürde freigegeben")
	}
	o.Answers["burden"] = OwnAnswer{Value: "20"}
	if _, msgs := o.Compose("eigene-1", 1); len(msgs) > 0 {
		t.Errorf("gültige Bürde: %v", msgs)
	}
	o.Answers = map[string]OwnAnswer{"burden": {Value: "99999"}, "clamp": {Value: "30A/1V", Fixed: true}} // zählt dann nie
	if _, msgs := o.Compose("eigene-1", 1); len(msgs) > 0 {
		t.Errorf("Bürde ohne Bedeutung: %v", msgs)
	}
}

func TestParseLimitMinus(t *testing.T) {
	for _, s := range []string{"-2,5", "−2,5", "–2,5"} {
		if v, err := ParseLimit(s); err != nil || v == nil || *v != -2.5 {
			t.Errorf("%q: %v %v", s, v, err)
		}
	}
}

func TestOwnRejects(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*Own)
		want string
	}{
		"Grundlage":       {func(o *Own) { o.Base = "gibts-nicht" }, "Grundlage gibt es nicht"},
		"Name":            {func(o *Own) { o.Name = " " }, "Name: bitte ausfüllen"},
		"Name lang":       {func(o *Own) { o.Name = strings.Repeat("ä", 61) }, "höchstens 60"},
		"Beschreibung":    {func(o *Own) { o.Measures = "" }, "Gemessen wird"},
		"feste Vorgabe":   {func(o *Own) { o.Answers["shunt"] = OwnAnswer{"250", true} }, "gibt es bei dieser Grundlage nicht"},
		"Pin":             {func(o *Own) { o.Answers["sda_pin"] = OwnAnswer{"GPIO4", true} }, "gibt es bei dieser Grundlage nicht"},
		"Einheit":         {func(o *Own) { o.Answers["unit"] = OwnAnswer{"Furlong", true} }, "Einheit"},
		"fest leer":       {func(o *Own) { o.Answers["high"] = OwnAnswer{"", true} }, "fehlt der Wert"},
		"Messbereich":     {func(o *Own) { o.Answers["high"] = OwnAnswer{"0", false} }, "Messwert"},
		"Formel":          {func(o *Own) { o.Calc.Formula = "WERT *" }, "Rechnung: Formel, Zeichen"},
		"Formel leer":     {func(o *Own) { o.Calc.Formula = "" }, "Formel fehlt"},
		"Formel ohne":     {func(o *Own) { o.Calc.Formula = "1 + 1" }, "muss „WERT“"},
		"fremder Bezug":   {func(o *Own) { o.Calc.Formula = "WERT + STROM" }, "„STROM“ gibt es hier nicht"},
		"Messstelle":      {func(o *Own) { o.Calc.Formula = "WERT + [HALLE-1]" }, "gibt es hier nicht"},
		"Nachkomma":       {func(o *Own) { o.Calc.Decimals = 9 }, "Nachkommastellen"},
		"Rechnung Name":   {func(o *Own) { o.Calc.Label = "" }, "Name der Größe"},
		"Grenzen":         {func(o *Own) { o.Max = "100" }, "muss kleiner sein"},
		"Grenzen gleich":  {func(o *Own) { o.Max = "200" }, "muss kleiner sein"},
		"Einheit offen":   {func(o *Own) { o.Answers["unit"] = OwnAnswer{"m", false} }, "Einheit“ fest vorgeben"},
		"Einheit fehlt":   {func(o *Own) { delete(o.Answers, "unit") }, "Einheit“ fest vorgeben"},
		"Grenze Text":     {func(o *Own) { o.Max = "viel" }, "Höchstens: "},
		"zu viele Zeilen": {func(o *Own) { o.Danger = slices.Repeat([]string{"x"}, 13) }, "höchstens 12 Zeilen"},
		"Teil":            {func(o *Own) { o.Parts = []OwnPart{{"", "Rohr", ""}} }, "Menge"},
	} {
		o := ownTank()
		c.set(&o)
		if _, msgs := o.Compose("eigene-1", 1); !strings.Contains(strings.Join(msgs, " "), c.want) {
			t.Errorf("%s: %v", name, msgs)
		}
	}
	o := Own{Base: "plattenstaerke", Name: "Blech", Measures: "Stärke des Blechs", Answers: map[string]OwnAnswer{"base": {"80", true}}}
	if _, msgs := o.Compose("eigene-1", 1); !strings.Contains(strings.Join(msgs, " "), "nicht fest vorgeben") {
		t.Errorf("Grundmaß fest: %v", msgs)
	}
	if v := (Derived{Calc: "1 / WERT"}).Value(0, 0, 0); !math.IsNaN(v) {
		t.Errorf("durch 0: %v", v)
	}
}
