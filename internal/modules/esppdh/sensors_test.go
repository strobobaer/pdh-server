package esppdh

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// Bausteine der Etappe 2: DS18B20, Raumklima (I²C) und 4–20 mA über ADS1115.

func i2cBlock(kind string, nr int, sda, scl string, more map[string]string) Block {
	p := map[string]string{"sda_pin": sda, "scl_pin": scl}
	if kind == KindMA420 {
		p["high"] = "10"
	}
	maps.Copy(p, more)
	return Block{Kind: kind, Nr: nr, Params: p}
}

func TestSensorBlocksRules(t *testing.T) {
	m := func(kv ...string) map[string]string {
		out := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	ds := func(nr int, pin string) Block { return Block{Kind: KindDS18B20, Nr: nr, Params: m("pin", pin)} }
	klima := func(nr int, more ...string) Block { return i2cBlock(KindClimate, nr, "GPIO21", "GPIO22", m(more...)) }
	ma := func(nr int, more ...string) Block { return i2cBlock(KindMA420, nr, "GPIO21", "GPIO22", m(more...)) }
	for _, c := range []struct {
		name, board string
		blocks      []Block
		want        string // "" = in Ordnung
	}{
		{"Fühler", "esp32dev", []Block{ds(1, "4"), ds(2, "5")}, ""},
		{"zwei Fühler an einem Pin", "esp32dev", []Block{ds(1, "GPIO4"), ds(2, "GPIO4")}, "mehrfach belegt"},
		{"Fühler am Eingang ohne Pull-up", "esp32dev", []Block{ds(1, "GPIO34")}, "nicht nutzbar"},
		{"zwei SHT3x", "esp32dev", []Block{klima(1), klima(2, "address_sht", "0x45")}, ""},
		{"zwei SHT3x, eine Adresse", "esp32dev", []Block{klima(1), klima(2)}, "Adresse 0x44 ist an denselben Pins schon vergeben (Baustein 1)"},
		{"SHT3x und BME280", "esp32dev", []Block{klima(1), klima(2, "sensor", "BME280")}, ""},
		// die Adresse des anderen Typs zählt nicht
		{"fremde Adresse", "esp32dev", []Block{klima(1, "address_bme", "quatsch")}, ""},
		{"falsche Adresse", "esp32dev", []Block{klima(1, "address_sht", "0x76")}, "„0x76“ gibt es nicht"},
		{"SDA gleich SCL", "esp32dev", []Block{i2cBlock(KindClimate, 1, "GPIO21", "GPIO21", nil)}, "nicht derselbe Pin"},
		{"SDA und SCL vertauscht", "esp32dev", []Block{klima(1), i2cBlock(KindMA420, 1, "GPIO22", "GPIO21", nil)}, "mehrfach belegt"},
		{"I²C-Pin doppelt", "esp32dev", []Block{klima(1), ds(1, "GPIO21")}, "mehrfach belegt"},
		{"drei Anschlüsse", "esp32dev", []Block{klima(1), i2cBlock(KindClimate, 2, "GPIO18", "GPIO19", nil), i2cBlock(KindClimate, 3, "GPIO25", "GPIO26", nil)}, "nur 2 I²C-Anschlüsse"},
		{"C3: zwei Anschlüsse", "esp32-c3", []Block{i2cBlock(KindClimate, 1, "GPIO5", "GPIO6", nil), i2cBlock(KindClimate, 2, "GPIO3", "GPIO4", nil)}, "nur einen I²C-Anschluss"},
		{"vier Geber an einem Wandler", "esp32dev", []Block{ma(1), ma(2, "channel", "A1"), ma(3, "channel", "A2"), ma(4, "channel", "A3")}, ""},
		{"ein Eingang doppelt", "esp32dev", []Block{ma(1), ma(2)}, "Eingang A0 des ADS1115 0x48 ist an denselben Pins schon vergeben"},
		{"zweiter Wandler", "esp32dev", []Block{ma(1), ma(2, "address", "0x49")}, ""},
		{"negativer Anfang", "esp32dev", []Block{ma(1, "low", "-1")}, ""},
		{"negativer Anfang, Typenschild", "esp32dev", []Block{ma(1, "low", "−1,5")}, ""},
		{"zwei Minus", "esp32dev", []Block{ma(1, "low", "--1")}, "muss eine Zahl"},
		{"Bereich ohne Breite", "esp32dev", []Block{ma(1, "low", "10")}, "müssen verschieden sein"},
		{"fallender Bereich", "esp32dev", []Block{ma(1, "low", "20", "high", "-5")}, ""},
		{"ohne Ende", "esp32dev", []Block{ma(1, "high", "")}, "„Messwert bei 20 mA“ fehlt"},
		{"negativer Messwiderstand", "esp32dev", []Block{ma(1, "shunt", "-100")}, "von 50 bis 150"},
		{"Messwiderstand zu groß", "esp32dev", []Block{ma(1, "shunt", "165")}, "von 50 bis 150"},
	} {
		b, _ := BoardByKey(c.board)
		got := strings.Join(ValidateBlocks(b, c.blocks), " ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

// Eine Schaltung, die einen Eingang überlastet, gibt es nicht: kein Analog-Pin des ESP für 4–20 mA, und auch beim
// größten Messwiderstand bleibt der Eingang des mit 3,3 V versorgten Wandlers bei 22 mA in seinem Bereich.
func TestMA420NeverOverloadsInput(t *testing.T) {
	def, _ := blockDef(KindMA420)
	for _, f := range def.Fields {
		if f.Analog {
			t.Errorf("Feld %s führt an einen Analog-Pin des ESP", f.Key)
		}
		if f.Key == "shunt" && f.max*0.022 > 3.3001 {
			t.Errorf("Messwiderstand bis %v Ω: %v V bei 22 mA", f.max, f.max*0.022)
		}
	}
	tpl, _ := TemplateByKey("druck")
	wiring := strings.Join(tpl.Wiring, " ")
	for _, need := range []string{"4,7 kΩ", "Diode", "Sicherung 50 mA", "nie an 5 V", "100 Ω"} {
		if !strings.Contains(wiring, need) {
			t.Errorf("Anschluss nennt %q nicht", need)
		}
	}
	if tpl.Fixed["shunt"] != "100" {
		t.Errorf("Messwiderstand %q passt nicht zum Anschluss", tpl.Fixed["shunt"])
	}
	// 30 V am Eingang, Dioden begrenzen auf 3,6 V: höchstens 10 mA in den Wandler
	if i := (30 - 3.6) / 4.7; i >= 10 {
		t.Errorf("%v mA", i)
	}
}

func TestSensorYAML(t *testing.T) {
	var s Sample
	for _, x := range Samples() {
		if x.Name == "esp32dev-klima-ma420-ds18b20" {
			s = x
		}
	}
	cfg, _, err := Generate(s.Device)
	if err != nil {
		t.Fatal(err)
	}
	y := string(cfg)
	for want, n := range map[string]int{
		"platform: gpio\n":                    2,
		"platform: dallas_temp":               2,
		"platform: sht3xd":                    1,
		"platform: bme280_i2c":                1,
		"- id: i2c_":                          2,
		"- id: ads1115_":                      1, // zwei Geber, ein Wandler
		"platform: ads1115":                   2,
		"multiplexer: A1_GND":                 1,
		"- multiply: 10\n":                    1,
		"- multiply: 6.666666667\n":           1,
		"- 4 -> -1\n":                         1,
		"- 20 -> 9\n":                         1,
		"- 20 -> 2.5\n":                       1,
		"return x < 3.6f || x >= 21.0f ? NAN": 2,
	} {
		if got := strings.Count(y, want); got != n {
			t.Errorf("%q: %d mal, erwartet %d", want, got, n)
		}
	}
}

func TestSpanDecimals(t *testing.T) {
	for span, want := range map[float64]int{10: 2, 1: 3, 6: 3, 100: 1, 1000: 0, 25000: 0, -25: 2, 0.25: 4, 0.000001: 6} {
		if got := spanDecimals(span); got != want {
			t.Errorf("%v: %d, erwartet %d", span, got, want)
		}
	}
}

// Einheiten und Werte folgen den Feldern des Geräts.
func TestTemplateFor(t *testing.T) {
	keys := func(x Template) (out []string) {
		for _, v := range x.Values {
			out = append(out, v.Key+" "+v.Unit)
		}
		return
	}
	k, _ := TemplateByKey("raumklima")
	if got := keys(k.For(nil)); !slices.Equal(got, []string{"temperatur °C", "feuchte %"}) {
		t.Errorf("SHT3x: %v", got)
	}
	if got := keys(k.For(map[string]string{"sensor": "BME280"})); !slices.Equal(got, []string{"temperatur °C", "feuchte %", "luftdruck hPa"}) {
		t.Errorf("BME280: %v", got)
	}
	d, _ := TemplateByKey("druck")
	if x := d.For(map[string]string{"unit": "m³"}); x.LimitUnit != "m³" || !slices.Equal(keys(x), []string{"messwert m³"}) {
		t.Errorf("m³: %q %v", x.LimitUnit, keys(x))
	}
	if x := d.For(nil); x.LimitUnit != "bar" {
		t.Errorf("Vorgabe: %q", x.LimitUnit)
	}
	if again, _ := TemplateByKey("raumklima"); len(again.Values) != 3 {
		t.Error("For ändert die Vorlage")
	}
	s, _ := TemplateByKey("stueckzahl")
	if x := s.For(nil); x.LimitUnit != s.LimitUnit || !slices.Equal(keys(x), keys(s)) {
		t.Errorf("feste Einheit geändert: %+v", x)
	}
}

func TestSensorTopics(t *testing.T) {
	d := testDevice("esp32dev", i2cBlock(KindClimate, 1, "GPIO21", "GPIO22", nil), i2cBlock(KindMA420, 1, "GPIO21", "GPIO22", map[string]string{"unit": "mbar"}))
	list, err := Topics(d)
	if err != nil {
		t.Fatal(err)
	}
	units := map[string]string{}
	for _, x := range list {
		units[strings.TrimPrefix(x.Topic, "esppdh/halle1-s0/")] = x.Unit
	}
	if _, ok := units["klima-1/luftdruck"]; ok || units["klima-1/feuchte"] != "%" || units["ma420-1/messwert"] != "mbar" || units["ma420-1/strom"] != "mA" {
		t.Errorf("%v", units)
	}
}
