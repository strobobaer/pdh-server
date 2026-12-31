package esppdh

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Etappe 3: Abstandssensoren und Plattenstärke.

func distBlock(nr int, more map[string]string) Block {
	p := map[string]string{"sda_pin": "GPIO21", "scl_pin": "GPIO22"}
	for k, v := range more {
		p[k] = v
	}
	return Block{Kind: KindDistance, Nr: nr, Params: p}
}

func TestDistanceBlockRules(t *testing.T) {
	type m = map[string]string
	b, _ := BoardByKey("esp32dev")
	ma := i2cBlock(KindMA420, 1, "GPIO21", "GPIO22", m{"channel": "A1"})
	for _, c := range []struct {
		name   string
		blocks []Block
		want   string
	}{
		{"zwei Sensoren", []Block{distBlock(1, nil)}, ""},
		{"ein Eingang für beide", []Block{distBlock(1, m{"channel_2": "A0"})}, "Eingang A0 des ADS1115 0x48 ist an denselben Pins schon vergeben"},
		{"Eingang unten schon belegt", []Block{distBlock(1, nil), ma}, "Eingang A1 des ADS1115 0x48"},
		{"ein Sensor lässt den zweiten Eingang frei", []Block{distBlock(1, m{"sensors": "1"}), ma}, ""},
		{"zwei Paare an einem Wandler", []Block{distBlock(1, nil), distBlock(2, m{"channel": "A2", "channel_2": "A3"})}, ""},
		{"Bereich ohne Breite", []Block{distBlock(1, m{"high": "20"})}, "„Abstand bei 4 mA“ und „Abstand bei 20 mA“ müssen verschieden sein"},
		{"Messwiderstand zu groß", []Block{distBlock(1, m{"shunt": "150"})}, "von 50 bis 130"},
		{"drei Sensoren", []Block{distBlock(1, m{"sensors": "3"})}, "gibt es nicht"},
	} {
		got := strings.Join(ValidateBlocks(b, c.blocks), " ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

// 24 mA (Sensor ohne Messung) bleiben auch beim größten Messwiderstand unter der Versorgung des Wandlers.
func TestDistanceNeverOverloadsInput(t *testing.T) {
	def, _ := blockDef(KindDistance)
	for _, f := range def.Fields {
		if f.Analog || (f.Key == "shunt" && f.max*0.024 > 3.3) {
			t.Errorf("Feld %s kann den Eingang überlasten", f.Key)
		}
	}
	tpl, _ := TemplateByKey("plattenstaerke")
	wiring := strings.Join(tpl.Wiring, " ")
	for _, need := range []string{"4,7 kΩ", "Diode", "Sicherung 50 mA", "nie an 5 V", "100 Ω", "cLMP", "mindestens 21 mA", "nie den letzten Wert halten", "Vor dem Anschließen des Wandlers messen"} {
		if !strings.Contains(wiring, need) {
			t.Errorf("Anschluss nennt %q nicht", need)
		}
	}
}

// Beide Seiten kommen aus derselben Messung (oben, unten, unten, oben), erst danach entsteht die Summe; einen eigenen Takt hat
// nur „oben“. Geprüft wird jede einzelne Messung: Sonst ergäbe die Kante einer Platte ein Mittel aus „Platte“ und „keine Platte“.
func TestDistanceYAMLChain(t *testing.T) {
	for _, s := range Samples() {
		if s.Name != "esp32dev-abstand" {
			continue
		}
		cfg, _, err := Generate(s.Device)
		if err != nil {
			t.Fatal(err)
		}
		y := string(cfg)
		for want, n := range map[string]int{
			"component.update: abstand_1_unten":         0,
			"id(abstand_1_unten).publish_state(b / n);": 1,
			"a += ma(id(abstand_1_oben_v).sample());\n        b += ma(id(abstand_1_unten_v).sample());\n        b += ma(id(abstand_1_unten_v).sample());\n        a += ma(id(abstand_1_oben_v).sample());": 1,
			"component.update: abstand_1_summe":                            1,
			"component.update: abstand_2_summe":                            1,
			"return id(abstand_1_oben).state + id(abstand_1_unten).state;": 1,
			"return id(abstand_2_oben).state;":                             1,
			"return v >= 0.405000f && v < 1.995000f ? v * 10 : NAN;":       1, // 100 Ω
			"return v >= 0.486000f && v < 2.394000f ? v * 8.333333333 :":   1, // 120 Ω
			"while (millis() - start < 120)":                               2,
			"sample_rate: 860":                                             3,
			"internal: true":                                               3,
			"- id: ads1115_":                                               2,
			"- 4 -> 150\n":                                                 1,
			"update_interval: never":                                       6,
			"state_topic: esppdh/linie1-dicke/abstand-1/unten":             1,
			"state_topic: esppdh/linie1-dicke/abstand-2/unten":             0,
		} {
			if got := strings.Count(y, want); got != n {
				t.Errorf("%q: %d mal, erwartet %d", want, got, n)
			}
		}
		return
	}
	t.Fatal("Mustergerät fehlt")
}

func TestDerived(t *testing.T) {
	x, _ := TemplateByKey("plattenstaerke")
	d := *x.Derived
	if v := d.Value(100, 0.123, 80.9); v != 19.22 {
		t.Errorf("Wert %v", v)
	}
	if f := d.Formula(100, -0.12); f != "99,88 - ABSTAND" {
		t.Errorf("Formel %q", f)
	}
	if f := d.Formula(100, 0.1+0.2); f != "100,3 - ABSTAND" {
		t.Errorf("Formel %q", f)
	}
	a := x.Defaults()
	if lo, hi, ok := x.DerivedRange(a); !ok || lo != 0 || hi != 60 {
		t.Errorf("Bereich %v %v %v", lo, hi, ok)
	}
	a["sensors"] = "1"
	if lo, hi, ok := x.DerivedRange(a); !ok || lo != 50 || hi != 80 {
		t.Errorf("ein Sensor: %v %v %v", lo, hi, ok)
	}
	a["sensors"], a["base"] = "2", "40"
	if _, msgs := x.Block("esp32dev", a); len(msgs) != 1 || !strings.Contains(msgs[0], "Grundmaß") {
		t.Errorf("Grundmaß zu klein: %v", msgs)
	}
	delete(a, "low")
	if _, _, ok := x.DerivedRange(a); ok {
		t.Error("fehlende Angabe übersehen")
	}
	e, _ := TemplateByKey("energie")
	if _, _, ok := e.DerivedRange(nil); ok || e.Derived != nil {
		t.Error("Energie hat keine abgeleitete Größe")
	}
}

// Vorlage: Genauigkeit nicht geprüft, Angaben des Herstellers mit Quelle – und die Zahlen dort stimmen mit der Rechnung.
func TestThicknessTemplateIsHonest(t *testing.T) {
	x, _ := TemplateByKey("plattenstaerke")
	if !strings.Contains(x.Measures, "nicht an echten Platten geprüft") {
		t.Error("Kachel nennt die fehlende Prüfung nicht")
	}
	for _, need := range []string{"nicht an echten Platten geprüft", "Datenblatt SICK", "0,006 mm", "±0,03 mm"} {
		if !strings.Contains(x.Derived.Accuracy, need) {
			t.Errorf("Genauigkeit nennt %q nicht", need)
		}
	}
	// 0,15 % (Wandler) + 0,1 % (Messwiderstand) von 20 mA, 30 mm auf 16 mA
	if e := math.Round(20*0.0025/16*30*100) / 100; strconv.FormatFloat(e, 'f', 2, 64) != "0.09" {
		t.Errorf("Anteil der Elektronik: %v mm", e)
	}
	// Sperrstrom der 1N5711 (0,2 µA, Datenblatt ST) durch 4,7 kΩ an 100 Ω
	if e := math.Round(0.2e-6*4700/100*1000/16*30*100) / 100; e != 0.02 || !strings.Contains(x.Derived.Accuracy, "etwa 0,02 mm") {
		t.Errorf("Anteil der Schutzdioden: %v mm", e)
	}
	for _, key := range []string{"plattenstaerke", "druck"} {
		tpl, _ := TemplateByKey(key)
		if !slices.ContainsFunc(tpl.Parts, func(p Part) bool { return p.Name == "Schottky-Diode 1N5711" }) {
			t.Errorf("%s: Diodentyp fehlt", key)
		}
	}
	// Die Platine mit GPIO16 als SCL gibt es auch ohne diesen Pin
	list, _ := Templates()
	for _, tpl := range list {
		if tpl.Pins["olimex-poe"]["scl_pin"] == "GPIO16" && !strings.Contains(strings.Join(tpl.Wiring, " "), "WROVER") {
			t.Errorf("%s: Hinweis auf WROVER fehlt", tpl.Key)
		}
	}
	// Sicherung 50 mA (bis 7 V bei 50 mA, Littelfuse 217) und Messwiderstand 100 Ω müssen in die Bürde des Ausgangs passen
	for _, p := range x.Parts {
		if strings.HasPrefix(p.Name, "Laser-") && (!strings.Contains(p.Note, "mindestens 250 Ω") || 7/0.05+100 > 250) {
			t.Errorf("Bürde: %+v", p)
		}
	}
	if !strings.Contains(strings.Join(x.Danger, " "), "Laser") {
		t.Error("Laserhinweis fehlt")
	}
}
