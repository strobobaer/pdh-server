package esppdh

import (
	"math"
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
	for _, need := range []string{"4,7 kΩ", "Diode", "Sicherung 50 mA", "nie an 5 V", "100 Ω", "cLMP", "Vor dem Anschließen des Wandlers messen"} {
		if !strings.Contains(wiring, need) {
			t.Errorf("Anschluss nennt %q nicht", need)
		}
	}
}

// Unten wird direkt nach oben gelesen, erst danach die Summe gebildet; einen eigenen Takt hat nur der erste Sensor.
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
			"component.update: abstand_1_unten":                            1,
			"component.update: abstand_1_summe":                            1,
			"component.update: abstand_2_summe":                            1,
			"return id(abstand_1_oben).state + id(abstand_1_unten).state;": 1,
			"return id(abstand_2_oben).state;":                             1,
			"return x < 3.9f || x >= 20.1f ? NAN : x;":                     3,
			"- id: ads1115_":         2,
			"- 4 -> 150\n":           1,
			"update_interval: never": 3,
			"state_topic: esppdh/linie1-dicke/abstand-1/unten": 1,
			"state_topic: esppdh/linie1-dicke/abstand-2/unten": 0,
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
	if !strings.Contains(strings.Join(x.Danger, " "), "Laser") {
		t.Error("Laserhinweis fehlt")
	}
}
