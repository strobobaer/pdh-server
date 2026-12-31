package esppdh

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTemplatesValid(t *testing.T) {
	list, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, x := range list {
		keys = append(keys, x.Key)
	}
	if got := strings.Join(keys, " "); got != "energie zaehler maschine stueckzahl temperatur raumklima druck plattenstaerke" {
		t.Fatalf("Vorlagen: %s", got)
	}
	for _, x := range list {
		// die vorgeschlagenen Platinen gehen immer
		for _, wired := range []bool{false, true} {
			if why := x.BoardProblem(SuggestBoard(wired), wired); why != "" {
				t.Errorf("%s: Vorschlag (Kabel %v) geht nicht: %s", x.Key, wired, why)
			}
		}
		if x.BoardProblem("esp32dev", true) == "" || x.BoardProblem(BoardOther, false) == "" || x.BoardProblem("gibts-nicht", false) == "" {
			t.Errorf("%s: unpassende Platine angenommen", x.Key)
		}
		if !strings.Contains(strings.Join(x.Danger, " "), "Elektrofachkraft") {
			t.Errorf("%s: Hinweis nennt die Elektrofachkraft nicht", x.Key)
		}
	}
}

// Vorlagen tragen nie Zugangsdaten.
func TestTemplatesNoSecrets(t *testing.T) {
	bad := regexp.MustCompile(`(?i)kennwort|passwor|secret|ssid|token`)
	entries, _ := templateFiles.ReadDir("templates")
	for _, e := range entries {
		raw, _ := templateFiles.ReadFile("templates/" + e.Name())
		if m := bad.Find(raw); m != nil {
			t.Errorf("%s enthält %q", e.Name(), m)
		}
	}
}

func TestTemplateParseRejects(t *testing.T) {
	raw, _ := templateFiles.ReadFile("templates/zaehler.json")
	good := string(raw)
	for name, r := range map[string][2]string{
		"Pin":         {`"olimex-poe": {"pin": "GPIO4"}`, `"olimex-poe": {"pin": "GPIO17"}`},
		"Hinweis":     {`"danger": [`, `"danger": [], "x": [`},
		"Hauptwert":   {`"main": "leistung"`, `"main": "strom"`},
		"Wert":        {`"key": "zaehlerstand"`, `"key": "druck"`},
		"Platine":     {`"d1-mini": {"pin": "D5"},`, ``},
		"Baustein":    {`"kind": "s0"`, `"kind": "gibts-nicht"`},
		"Fassung":     {`"version": 1`, `"version": 0`},
		"Unbekanntes": {`"icon"`, `"kennwort": "x", "icon"`},
	} {
		bad := strings.Replace(good, r[0], r[1], 1)
		if bad == good {
			t.Fatalf("%s: Ersetzung greift nicht", name)
		}
		if _, err := parseTemplate([]byte(bad)); err == nil {
			t.Errorf("%s: fehlerhafte Vorlage angenommen", name)
		}
	}
}

func TestTemplateBlock(t *testing.T) {
	m, _ := TemplateByKey("maschine")
	blk, msgs := m.Block("olimex-poe", map[string]string{"clamp": "100A/50mA", "burden": "20", "threshold": "1,5"})
	b, _ := BoardByKey("olimex-poe")
	if msgs = append(msgs, ValidateBlocks(b, []Block{blk})...); len(msgs) > 0 {
		t.Fatal(msgs)
	}
	if blk.Params["pin"] != "GPIO32" || blk.Params["burden"] != "20" || blk.Params["voltage"] != "230" || blk.Params["threshold"] != "" {
		t.Errorf("Baustein: %v", blk.Params)
	}
	// Bürde zählt nur beim Typ mit Stromausgang
	if blk, _ := m.Block("esp32dev", map[string]string{"clamp": "30A/1V", "burden": "20", "threshold": "1"}); blk.Params["burden"] != "" {
		t.Errorf("Bürde übernommen: %v", blk.Params)
	}
	for _, bad := range []string{"", "0", "abc", "1.000", "5000"} {
		if _, msgs := m.Block("esp32dev", map[string]string{"clamp": "30A/1V", "threshold": bad}); len(msgs) != 1 {
			t.Errorf("Schwelle %q: %v", bad, msgs)
		}
	}
}

// Einkaufsliste je Wandlertyp: der Bürdenwiderstand nur beim Typ mit Stromausgang (oder solange der Typ offen ist).
func TestTemplateBuyParts(t *testing.T) {
	m, _ := TemplateByKey("maschine")
	for clamp, want := range map[string]bool{"30A/1V": false, "5A/1V": false, "100A/50mA": true, "": true} {
		got := slices.ContainsFunc(m.BuyParts(map[string]string{"clamp": clamp}), func(p Part) bool { return strings.HasPrefix(p.Name, "Bürdenwiderstand") })
		if got != want {
			t.Errorf("%q: Bürdenwiderstand in der Liste = %v", clamp, got)
		}
	}
}

func TestParseLimit(t *testing.T) {
	for in, want := range map[string]float64{"22,5": 22.5, "-3": -3, "1000": 1000, "0": 0} {
		if f, err := ParseLimit(in); err != nil || f == nil || *f != want {
			t.Errorf("%q: %v %v", in, f, err)
		}
	}
	if f, err := ParseLimit("  "); f != nil || err != nil {
		t.Errorf("leer: %v %v", f, err)
	}
	for _, in := range []string{"1.000", "abc", "1e9", "--1", "NaN"} {
		if _, err := ParseLimit(in); err == nil {
			t.Errorf("%q angenommen", in)
		}
	}
	if g := GermanNumber(1.5); g != "1,5" {
		t.Errorf("GermanNumber: %s", g)
	}
	if g := GermanNumber(0); g != "0" {
		t.Errorf("GermanNumber(0): %s", g)
	}
}
