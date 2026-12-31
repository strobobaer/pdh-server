# Bauplan: ESPPDH-Vorlagen, Etappe 2 (0.82.528)

Entwurf: `specs/2026-12-28-esppdh-vorlagen-design.md`, Etappe 2. Keine Migration, kein neues Recht: Die drei
Vorlagen laufen über den Assistenten, die Rechte und das Widget „Messgeräte“ aus Etappe 1.

## Umfang

| Baustein | Werte | Vorlage |
|---|---|---|
| `ds18b20` Temperaturfühler DS18B20 | Temperatur (°C) | `temperatur` – Temperatur (Lager, Schaltschrank) |
| `klima` Raumklima-Sensor SHT3x/BME280 (I²C) | Temperatur, Luftfeuchte, beim BME280 auch Luftdruck | `raumklima` |
| `ma420` Analogeingang 4–20 mA über Wandler ADS1115 | Messwert (Einheit wählbar), Strom (mA) | `druck` – Druck oder Füllstand |

## Schritte (Tests zuerst)

1. `esppdh`: Bausteine, Pins, I²C-Anschlüsse je Platine, Erzeuger, Themen, Vorlagen, Mustergeräte samt Erwartungsdateien.
2. Erzeugte Konfigurationen mit ESPHome 2026.10.2 (`config`, `compile`) prüfen.
3. Web: Einheit und Werte einer Vorlage folgen den Angaben, Kacheln, Anschlussbilder, Hinweis bei abweichender Einheit.
4. Handbuch, Änderungsprotokoll, Übersetzungen, AGENTS.md; Prüfung im Browser.

## Festlegungen

- **4–20 mA nie direkt am Pin des ESP.** Der Baustein kennt nur den Weg über den ADS1115; ein Feld für einen Analog-Pin
  gibt es nicht.
- Messwiderstand 100 Ω (Vorgabe), höchstens 150 Ω: 22 mA · 150 Ω = 3,3 V, mehr verträgt der mit 3,3 V versorgte Wandler
  nicht. Dazu ein Schutz für den Fehlerfall (24 V am Eingang, Masse des Messwiderstands lose): 4,7 kΩ in Reihe und zwei
  Schottky-Dioden 1N5711 an 3,3 V und GND. Rechnung bei 30 V: (30 V − 3,6 V) / 4,7 kΩ = 5,6 mA < 10 mA.
- **Dioden mit kleinem Sperrstrom:** Ihr Sperrstrom fließt durch die 4,7 kΩ und verfälscht den Wert. 1N5711: höchstens 0,2 µA bei 50 V und 25 °C,
  also höchstens etwa 1 mV oder 0,01 mA; bei Wärme mehr. Gängige Leistungs-Schottky-Dioden liegen weit darüber und gehen deshalb nicht.
- **Bürde:** Messwiderstand 100 Ω, dazu die Sicherung 50 mA (kalt 15,2 Ω, bei Nennstrom höchstens 7 V Spannungsfall, also
  höchstens 140 Ω bei 50 mA; bei 20 mA weniger). Deshalb verlangt die Vorlage einen Geber, der mindestens 250 Ω treibt und mit 18 V noch arbeitet.
- **Firmware und Einstellungen:** Jeder Bau merkt sich die Angaben der Bausteine (`esppdh_builds.blocks`, Migration 703). Meldet das Gerät einen Bau mit
  anderen Angaben, zeigt die Ampel „Firmware veraltet“ und keinen Wert. Die Messstelle nimmt die Rohwerte des Geräts weiter auf.
  Firmware und Wert müssen aus derselben Verbindung am Broker stammen; berechnete Werte prüft der Wächter des Rechenwerks bei jedem Lauf.
- Unter 3,6 mA (Drahtbruch) und ab 21 mA meldet der Messwert „nan“: Die Ampel zeigt „kein Wert“, nie einen falschen Druck.
- Ein DS18B20 je Pin (ohne Adresse); mehrere Fühler brauchen mehrere Pins.
- I²C-Geräte an denselben Pins teilen sich den Anschluss, brauchen aber verschiedene Adressen. Mehrere 4–20-mA-Eingänge
  dürfen denselben ADS1115 an verschiedenen Kanälen nutzen.
- Vorlage Raumklima: Hauptwert (Ampel, Grenzen) ist die Luftfeuchte.
- Einheit und Werte einer Vorlage folgen den Angaben des Geräts (`Template.For`), zuerst denen des gespeicherten Bausteins.

## Quellen (alle am 31.12.2026 gelesen)

| Angabe | Quelle |
|---|---|
| DS18B20: 3,0–5,5 V, ±0,5 °C von −10 bis +85 °C, Bereich −55 bis +125 °C, Pull-up etwa 5 kΩ (Zeichnung 4,7 kΩ), höchstens 6 V am Pin | Datenblatt Maxim/Dallas, <https://cdn.sparkfun.com/datasheets/Sensors/Temp/DS18B20.pdf> |
| Pull-up 4,7 kΩ zwischen 3,3 V und Datenleitung; Schlüssel `one_wire`, `dallas_temp` | <https://esphome.io/components/one_wire/>, <https://esphome.io/components/sensor/dallas_temp/> |
| SHT3x: 2,15–5,5 V, Pins höchstens VDD + 0,3 V, Pull-ups z. B. 10 kΩ, Adresse 0x44 (ADDR an GND) oder 0x45 (ADDR an VDD), ADDR nicht offen lassen | Datenblatt Sensirion, <https://sensirion.com/file/datasheet_sht3x_digital> |
| Schlüssel `sht3xd` | <https://esphome.io/components/sensor/sht3xd/> |
| BME280: 1,71–3,6 V, Adresse 0x76 (SDO an GND) oder 0x77 (SDO an VDDIO), SDO nicht offen lassen | Datenblatt Bosch, <https://www.bosch-sensortec.com/media/boschsensortec/downloads/datasheets/bst-bme280-ds002.pdf> |
| CSB an 3,3 V; Schlüssel `bme280_i2c` | <https://esphome.io/components/sensor/bme280/> |
| ADS1115: 2,0–5,5 V, Eingang höchstens VDD + 0,3 V, Eingangsstrom dauernd höchstens 10 mA, Schutz mit Widerstand und Schottky-Dioden (§ 9.1.3), Adressen 0x48–0x4B, Pull-ups nötig | Datenblatt TI SBAS444, <https://www.ti.com/lit/ds/symlink/ads1115.pdf> |
| Sicherung 5 × 20 mm 50 mA: Kaltwiderstand 15,2 Ω, Spannungsfall bei Nennstrom höchstens 7000 mV | Datenblatt Littelfuse 217 (02/05/19), <https://www.farnell.com/datasheets/3097901.pdf> |
| 1N5711: Sperrstrom höchstens 0,2 µA (50 V, 25 °C), Durchlassspannung 0,41 V bei 1 mA und 1 V bei 15 mA | Datenblatt ST, <https://www.st.com/resource/en/datasheet/1n5711.pdf>; Avago, <https://www.farnell.com/datasheets/89202.pdf> |
| Schlüssel `ads1115` | <https://esphome.io/components/sensor/ads1115/> |
| `i2c`, Anzahl der Anschlüsse je Chip | <https://esphome.io/components/i2c/> und Quelltext ESPHome 2026.10.2 |
| Ausfallsignal ≤ 3,6 mA und ≥ 21 mA (NAMUR NE 43) | Beckhoff, <https://infosys.beckhoff.com/content/1031/ioanalogmanual/3904850187.html> |
| Olimex ESP32-POE: nicht galvanisch getrennt, nur eine Versorgung und Masse; ESP32-POE-ISO getrennt; SDA GPIO13, SCL GPIO16 (nicht bei WROVER) | Handbuch und Produktseite Olimex, <https://www.olimex.com/Products/IoT/ESP32/ESP32-POE/open-source-hardware> |

Berechnet und nicht aus einer Quelle: Reihenwiderstand, Verlustleistungen, größter Messwiderstand, Bürde, Fehler durch den Sperrstrom, Nachkommastellen.
Eine Probe an echten Sensoren steht aus.
