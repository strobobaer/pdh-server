package esppdh

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// stateTopics: alle state_topic-Werte im erzeugten YAML mit dem Namen daneben.
func stateTopics(n *yaml.Node, out map[string]string) {
	if n == nil {
		return
	}
	if n.Kind == yaml.MappingNode {
		var name, topic string
		for i := 0; i+1 < len(n.Content); i += 2 {
			switch n.Content[i].Value {
			case "name":
				name = n.Content[i+1].Value
			case "state_topic":
				topic = n.Content[i+1].Value
			}
		}
		if topic != "" {
			out[topic] = name
		}
	}
	for _, c := range n.Content {
		stateTopics(c, out)
	}
}

// Die Themenliste (Reiter, Terminal) und die Firmware dürfen nicht auseinanderlaufen.
func TestTopicsMatchGeneratedYAML(t *testing.T) {
	for _, s := range Samples() {
		cfg, _, err := Generate(s.Device)
		if err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}
		inYAML := map[string]string{}
		stateTopics(parseYAML(t, cfg), inYAML)
		list, err := Topics(s.Device)
		if err != nil {
			t.Fatalf("%s: Topics: %v", s.Name, err)
		}
		got := map[string]string{}
		for _, ti := range list {
			got[ti.Topic] = ti.Name
		}
		for topic, name := range inYAML {
			if n, ok := got[topic]; !ok {
				t.Errorf("%s: Thema %q fehlt in Topics", s.Name, topic)
			} else if n != name {
				t.Errorf("%s: Name zu %q: Topics %q, Firmware %q", s.Name, topic, n, name)
			}
		}
		for topic := range got {
			if _, ok := inYAML[topic]; !ok {
				t.Errorf("%s: Topics nennt %q, die Firmware sendet es nicht", s.Name, topic)
			}
		}
	}
}

// Laufzeit und Adresse hängen nicht an den Bausteinen – auch ein Gerät ohne (gültige) Bausteine
// liefert sie, damit Handshake und Adresse angezeigt werden.
func TestTopicsInfoWithoutBlocks(t *testing.T) {
	d := webDevice("esp32dev")
	d.Blocks = nil
	list, err := Topics(d)
	if err == nil {
		t.Log("ohne Bausteine kein Fehler")
	}
	var hs, addr bool
	for _, ti := range list {
		hs = hs || ti.Handshake
		addr = addr || ti.Topic == "esppdh/halle1-s0/info/adresse"
	}
	if !hs || !addr {
		t.Errorf("ohne Bausteine: %+v – Laufzeit und Adresse fehlen", list)
	}
}

func TestTopicsGroupsAndHandshake(t *testing.T) {
	d := webDevice("esp32dev")
	d.Blocks = append(d.Blocks, Block{Kind: "counter", Nr: 1, Params: map[string]string{"pin": "GPIO5"}})
	list, err := Topics(d)
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{}
	var hs []string
	for _, ti := range list {
		groups[ti.Topic] = ti.Group
		if ti.Handshake {
			hs = append(hs, ti.Topic)
		}
	}
	for topic, want := range map[string]string{
		"esppdh/halle1-s0/s0-1/leistung":        GroupEnergy,
		"esppdh/halle1-s0/counter-1/stueckzahl": GroupAnalogDigital,
		"esppdh/halle1-s0/info/laufzeit":        GroupDevice,
		"esppdh/halle1-s0/info/adresse":         GroupDevice,
	} {
		if groups[topic] != want {
			t.Errorf("Gruppe von %s = %q, erwartet %q", topic, groups[topic], want)
		}
	}
	if !slices.Equal(hs, []string{"esppdh/halle1-s0/info/laufzeit"}) {
		t.Errorf("Handshake-Themen %v, erwartet nur die Laufzeit", hs)
	}
	for _, ti := range list {
		if ti.Topic == "esppdh/halle1-s0/s0-1/leistung" && ti.Unit != "W" {
			t.Errorf("Einheit Leistung %q, erwartet W", ti.Unit)
		}
	}
}

// Ein Wert mit festem Takt (Interval > 0) gilt nach drei Takten ohne Meldung als veraltet – die Firmware muss ihn
// deshalb auch unverändert senden. Beim S0-Zähler meldet pulse_meter sonst nur mit Impulsen und 0 W nur einmal.
func TestTopicsWithIntervalAreSentRegularly(t *testing.T) {
	for _, s := range Samples() {
		cfg, _, err := Generate(s.Device)
		if err != nil {
			t.Fatal(err)
		}
		regular := map[string]bool{}
		var walk func(v any, poll bool)
		walk = func(v any, poll bool) {
			switch x := v.(type) {
			case []any:
				for _, e := range x {
					walk(e, poll)
				}
			case map[string]any:
				if every, ok := x["update_interval"]; ok { // „never“ nur, wenn ein anderer Sensor ihn nach seinem Wert anstößt
					id, _ := x["id"].(string)
					poll = every != "never" || strings.Contains(string(cfg), "- component.update: "+id+"\n") ||
						strings.Contains(string(cfg), "id("+id+").publish_state(")
				}
				switch x["platform"] {
				case "pulse_meter":
					poll = false
				case "copy": // folgt seiner Quelle
					poll = true
				}
				beat := false
				if list, ok := x["filters"].([]any); ok && len(list) > 0 {
					last, _ := list[len(list)-1].(map[string]any)
					beat = last["heartbeat"] == "10s"
				}
				if topic, ok := x["state_topic"].(string); ok && (poll || beat) {
					regular[topic] = true
				}
				for _, e := range x {
					walk(e, poll)
				}
			}
		}
		var doc any
		if err := parseYAML(t, cfg).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		walk(doc, false)
		list, err := Topics(s.Device)
		if err != nil {
			t.Fatal(err)
		}
		for _, ti := range list {
			if ti.Interval > 0 && !regular[ti.Topic] {
				t.Errorf("%s: %s hat einen festen Takt, die Firmware sendet den Wert aber nur bei Änderung", s.Name, ti.Topic)
			}
		}
	}
}
