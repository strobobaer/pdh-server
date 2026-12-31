package esppdh

// Musterkonfigurationen: je Platinenfamilie ein vollständiges Gerät mit festen Prüfwerten.
// Die Tests vergleichen sie mit den Erwartungsdateien unter testdata/; der Server baut sie
// später zur Probe einer neuen ESPHome-Version (esphome config). Die Kennwörter sind
// Prüfwerte, keine echten Zugangsdaten.

// Sample ist eine Musterkonfiguration.
type Sample struct {
	Name   string
	Device Device
}

// sampleDevice: gültiges WLAN-Gerät ohne TLS mit den angegebenen Bausteinen.
func sampleDevice(board string, blocks ...Block) Device {
	return Device{
		Slug: "halle1-s0", Name: "Presse 3", BoardKey: board,
		SSID: "Werk-Produktion", WLANPassword: "wlan-kennwort-1", APPassword: "notzugang-kennwort-1",
		BrokerHost: "mqtt.werk.example", BrokerPort: 1883,
		MQTTUser: "esppdh-halle1-s0", MQTTPassword: "mqtt-kennwort-1",
		WebServer: true, WebPassword: "web-kennwort-1", OTAPassword: "ota-kennwort-1",
		Blocks: blocks,
	}
}

// Samples liefert die Musterkonfigurationen in fester Reihenfolge.
func Samples() []Sample {
	// esp32dev mit S0-Zähler, TLS
	c1 := sampleDevice("esp32dev", Block{Kind: "s0", Nr: 1, Params: map[string]string{"pin": "GPIO4", "pulses": "1000"}})
	c1.Name = "Presse 3 / Halle 1"
	c1.BrokerTLS, c1.BrokerPort = true, 8883

	// D1 mini mit Stückzähler (fallende Flanke), ohne TLS
	c2 := sampleDevice("d1-mini", Block{Kind: "counter", Nr: 1, Params: map[string]string{"pin": "D5", "edge": "fallend"}})
	c2.Slug, c2.MQTTUser, c2.Name = "linie2-takt", "esppdh-linie2-takt", "Linie 2 Takt"

	// WT32-ETH01 am Kabel mit zwei PZEM-004T an einem Anschluss, TLS
	c3 := sampleDevice("wt32-eth01",
		Block{Kind: "pzem", Nr: 1, Params: map[string]string{"rx_pin": "GPIO5", "tx_pin": "GPIO17"}},
		Block{Kind: "pzem", Nr: 2, Params: map[string]string{"rx_pin": "GPIO5", "tx_pin": "GPIO17", "address": "2"}},
	)
	c3.Slug, c3.MQTTUser, c3.Name = "verteiler-h2", "esppdh-verteiler-h2", "Verteiler Halle 2"
	c3.Wired, c3.SSID, c3.WLANPassword, c3.APPassword = true, "", "", ""
	c3.BrokerTLS, c3.BrokerPort = true, 8883

	// ESP32-S3 mit SCT-013 (Stromausgang, Bürde 20 Ω – passend bis 100 A) und S0-Zähler, verborgenes WLAN
	c4 := sampleDevice("esp32-s3",
		Block{Kind: "sct013", Nr: 1, Params: map[string]string{"pin": "GPIO1", "clamp": "100A/50mA", "burden": "20", "voltage": "230"}},
		Block{Kind: "s0", Nr: 1, Params: map[string]string{"pin": "GPIO4", "pulses": "800"}},
	)
	c4.Slug, c4.MQTTUser, c4.Name = "kompressor", "esppdh-kompressor", "Kompressor"
	c4.WLANHidden = true

	// ESP32-C3 mit Stückzähler, WLAN, ohne TLS
	c5 := sampleDevice("esp32-c3", Block{Kind: "counter", Nr: 1, Params: map[string]string{"pin": "GPIO4", "edge": "steigend"}})
	c5.Slug, c5.MQTTUser, c5.Name = "stanze-c3", "esppdh-stanze-c3", "Stanze C3"

	// ESP32 mit drei I²C-Geräten an einem Anschluss (BME280, zwei Geber an einem ADS1115), einem SHT3x am
	// zweiten Anschluss und zwei Temperaturfühlern
	i2c := func(p map[string]string) map[string]string { p["sda_pin"], p["scl_pin"] = "GPIO21", "GPIO22"; return p }
	c6 := sampleDevice("esp32dev",
		Block{Kind: "klima", Nr: 1, Params: i2c(map[string]string{"sensor": "BME280", "address_bme": "0x77"})},
		Block{Kind: "ma420", Nr: 1, Params: i2c(map[string]string{"unit": "bar", "low": "-1", "high": "9"})},
		Block{Kind: "ma420", Nr: 2, Params: i2c(map[string]string{"unit": "m³", "high": "2,5", "channel": "A1", "shunt": "150"})},
		Block{Kind: "klima", Nr: 2, Params: map[string]string{"sda_pin": "GPIO18", "scl_pin": "GPIO19"}},
		Block{Kind: "ds18b20", Nr: 1, Params: map[string]string{"pin": "GPIO4"}},
		Block{Kind: "ds18b20", Nr: 2, Params: map[string]string{"pin": "GPIO5"}},
	)
	c6.Slug, c6.MQTTUser, c6.Name = "technik-h1", "esppdh-technik-h1", "Technikraum Halle 1"

	// D1 mini mit Raumklima, 4–20 mA und Temperaturfühler
	c7 := sampleDevice("d1-mini",
		Block{Kind: "klima", Nr: 1, Params: map[string]string{"sensor": "BME280", "sda_pin": "D2", "scl_pin": "D1"}},
		Block{Kind: "ma420", Nr: 1, Params: map[string]string{"unit": "%", "high": "100", "sda_pin": "D2", "scl_pin": "D1"}},
		Block{Kind: "ds18b20", Nr: 1, Params: map[string]string{"pin": "D5"}},
	)
	c7.Slug, c7.MQTTUser, c7.Name = "lager-klima", "esppdh-lager-klima", "Lager Klima"

	// ESP32 mit zwei Abstandssensoren und einem Geber am selben Wandler, dazu ein einzelner Sensor am zweiten
	c8 := sampleDevice("esp32dev",
		Block{Kind: "abstand", Nr: 1, Params: i2c(map[string]string{"low": "20", "high": "50"})},
		Block{Kind: "abstand", Nr: 2, Params: i2c(map[string]string{"sensors": "1", "low": "150", "high": "50", "address": "0x49", "shunt": "120"})},
		Block{Kind: "ma420", Nr: 1, Params: i2c(map[string]string{"high": "10", "channel": "A2"})},
	)
	c8.Slug, c8.MQTTUser, c8.Name = "linie1-dicke", "esppdh-linie1-dicke", "Linie 1 Plattenstärke"

	list := []Sample{
		{"esp32dev-s0", c1},
		{"d1-mini-counter", c2},
		{"wt32-eth01-pzem", c3},
		{"esp32-s3-sct013-s0", c4},
		{"esp32-c3-counter", c5},
		{"esp32dev-klima-ma420-ds18b20", c6},
		{"d1-mini-klima-ma420-ds18b20", c7},
		{"esp32dev-abstand", c8},
	}
	return append(list, templateSamples()...)
}

// templateSamples: je Vorlage (templates.go) ein Gerät auf den beiden vorgeschlagenen Platinen,
// genau so, wie der Assistent es mit den Vorgaben anlegt – neue ESPHome-Versionen proben so auch
// die Vorlagen.
func templateSamples() []Sample {
	list, _ := Templates() // Fehler meldet TestTemplatesValid
	var out []Sample
	for _, t := range list {
		for _, wired := range []bool{false, true} {
			board := SuggestBoard(wired)
			blk, _ := t.Block(board, t.Defaults())
			d := sampleDevice(board, blk)
			d.Slug, d.Name = "vorlage-"+t.Key, "Vorlage "+t.Name
			d.MQTTUser = "esppdh-" + d.Slug
			name := "vorlage-" + t.Key + "-wlan"
			if wired {
				name = "vorlage-" + t.Key + "-kabel"
				d.Wired, d.SSID, d.WLANPassword, d.APPassword = true, "", "", ""
				d.BrokerTLS, d.BrokerPort = true, 8883
			}
			out = append(out, Sample{name, d})
		}
	}
	return out
}
