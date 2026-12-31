package esppdh

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Themen eines Geräts mit Anzeigename, Einheit und Gruppe – für die Anzeige der letzten
// Werte im PDH (Reiter „ESPPDH“ an der Anlage, Terminal, Geräteseite). Was hier steht, muss
// zur Firmware passen (TestTopicsMatchGeneratedYAML).

// Gruppen der Anzeige (angelehnt an die ESPHome-Dokumentation).
const (
	GroupEnergy        = "Strom & Energie"
	GroupAnalogDigital = "Analog & Digital"
	GroupClimate       = "Temperatur & Klima"
	GroupDevice        = "Gerät"
)

// Geräte-Themen unter esppdh/<kennung>/info/.
const (
	topicUptime   = "laufzeit"
	topicAddress  = "adresse"
	topicFirmware = "firmware"
	nameUptime    = "Laufzeit"
	nameAddress   = "Adresse"
	nameFirmware  = "Firmware"
)

func infoTopic(slug, value string) string { return "esppdh/" + slug + "/info/" + value }

// TopicInfo: ein Zustands-Thema des Geräts. Interval 0 = meldet nur bei Änderung (nie veraltet).
type TopicInfo struct {
	Topic, Name, Unit, Group string
	Interval                 time.Duration
	Handshake                bool // Laufzeit-Zähler des Geräts
}

// blockValue: ein Wert eines Bausteins (Endung des Themas, Anzeigename, Einheit).
type blockValue struct {
	key, label, unit string
	unitField        string // Feld des Bausteins, das die Einheit bestimmt (statt unit)
	onlyKey, onlyVal string // den Wert gibt es nur, wenn dieses Feld diesen Wert hat
}

func value(key, label, unit string) blockValue { return blockValue{key: key, label: label, unit: unit} }

// blockValues: Werte je Bausteinart – dieselben Namen und Themen wie in blockSensors (yaml.go).
var blockValues = map[string][]blockValue{
	KindS0:      {value("leistung", "Leistung", "W"), value("zaehlerstand", "Zählerstand", "kWh")},
	KindSCT013:  {value("strom", "Strom", "A"), value("scheinleistung", "Scheinleistung", "VA")},
	KindPZEM:    {value("spannung", "Spannung", "V"), value("strom", "Strom", "A"), value("leistung", "Leistung", "W"), value("energie", "Energie", "kWh")},
	KindCounter: {value("stueckzahl", "Stückzahl", "Stk")},
	KindDS18B20: {value("temperatur", "Temperatur", "°C")},
	KindClimate: {value("temperatur", "Temperatur", "°C"), value("feuchte", "Luftfeuchte", "%"),
		{key: "luftdruck", label: "Luftdruck", unit: "hPa", onlyKey: "sensor", onlyVal: climateBME280}},
	KindMA420: {{key: "messwert", label: "Messwert", unitField: "unit"}, value("strom", "Strom", "mA")},
	KindDistance: {value("oben", "Abstand oben", "mm"), {key: "unten", label: "Abstand unten", unit: "mm", onlyKey: "sensors", onlyVal: "2"},
		value("summe", "Summe der Abstände", "mm")},
}

// valuesOf: Werte eines Bausteins mit den Feldern params (leer = Vorgabe des Felds), die Einheit eingesetzt.
func valuesOf(kind string, params map[string]string) []blockValue {
	def, _ := blockDef(kind)
	get := func(key string) string {
		if v := strings.TrimSpace(params[key]); v != "" {
			return v
		}
		for _, f := range def.Fields {
			if f.Key == key {
				return f.Default
			}
		}
		return ""
	}
	var out []blockValue
	for _, v := range blockValues[kind] {
		if v.onlyKey != "" && get(v.onlyKey) != v.onlyVal {
			continue
		}
		if v.unitField != "" {
			v.unit = get(v.unitField)
		}
		out = append(out, v)
	}
	return out
}

var blockGroup = map[string]string{
	KindS0: GroupEnergy, KindSCT013: GroupEnergy, KindPZEM: GroupEnergy, KindCounter: GroupAnalogDigital,
	KindDS18B20: GroupClimate, KindClimate: GroupClimate, KindMA420: GroupAnalogDigital, KindDistance: GroupAnalogDigital,
}

// Topics: alle Zustands-Themen des Geräts in der Reihenfolge der Bausteine, danach Laufzeit
// (Handshake) und Adresse. Sind Platine oder Bausteine ungültig, gibt es einen Fehler und nur die
// beiden Geräte-Themen – die hängen nicht an den Bausteinen.
func Topics(d Device) ([]TopicInfo, error) {
	info := []TopicInfo{
		{Topic: infoTopic(d.Slug, topicUptime), Name: nameUptime, Unit: "s", Group: GroupDevice, Interval: 10 * time.Second, Handshake: true},
		{Topic: infoTopic(d.Slug, topicAddress), Name: nameAddress, Group: GroupDevice},
		{Topic: infoTopic(d.Slug, topicFirmware), Name: nameFirmware, Group: GroupDevice},
	}
	b, ok := BoardByKey(d.BoardKey)
	if !ok {
		return info, fmt.Errorf("Platine %q unbekannt", d.BoardKey)
	}
	blocks, msgs := resolveBlocks(b, d.Blocks)
	if len(msgs) > 0 {
		return info, errors.New(strings.Join(msgs, " "))
	}
	var out []TopicInfo
	for _, r := range blocks {
		for _, v := range valuesOf(r.def.Kind, r.p) {
			out = append(out, TopicInfo{
				Topic:    fmt.Sprintf("esppdh/%s/%s-%d/%s", d.Slug, r.def.Kind, r.nr, v.key),
				Name:     fmt.Sprintf("%s %d %s", r.def.Label, r.nr, v.label),
				Unit:     v.unit,
				Group:    blockGroup[r.def.Kind],
				Interval: 10 * time.Second,
			})
		}
	}
	return append(out, info...), nil
}
