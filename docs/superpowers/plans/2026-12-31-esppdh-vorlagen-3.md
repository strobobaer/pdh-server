# Bauplan: ESPPDH-Vorlagen, Etappe 3 (0.82.529)

Entwurf: `specs/2026-12-28-esppdh-vorlagen-design.md`, Etappe 3. Abstandssensor, Kalibrierung, Vorlage „Plattenstärke“.

**Die Bedingung aus Abschnitt 9 („vor Etappe 3 an echten Platten messen“) ist nicht erfüllt.** Der Anwender hat am
31.12.2026 entschieden, trotzdem jetzt zu bauen. Vorlage und Handbuch sagen deshalb deutlich, dass die Genauigkeit nicht an
echten Platten geprüft ist, nennen die Angaben des Herstellers mit Quelle und versprechen nichts darüber hinaus.

## Welcher Sensor

- **Nicht** der günstige Laufzeit-Sensor VL53L0X: Nach dem Datenblatt streut er innen um 3–7 % des Abstands, dazu wandert der
  Nullpunkt typisch um ±10 mm über Spannung und Temperatur. Für Platten unbrauchbar, deshalb gibt es ihn im PDH nicht.
- **Laser-Abstandssensor mit Stromausgang 4–20 mA** über den Wandler ADS1115 aus Etappe 2. Belegtes Beispiel:
  SICK OD Mini Prime. Andere Sensoren gehen, wenn ihr aktiver Ausgang 4–20 mA liefert und mindestens 250 Ω treibt (Messwiderstand und Sicherung).

## Umfang

| Teil | Inhalt |
|---|---|
| Baustein `abstand` | ein oder zwei Sensoren an einem ADS1115; Werte `oben`, `unten` (nur bei zwei), `summe` (mm) |
| Vorlage `plattenstaerke` | Stärke = Grundmaß − Summe der Abstände + Korrektur, gerechnet im PDH als berechneter Wert |
| Kalibrierung | Karte am Gerät: bekanntes Maß auflegen, Sollmaß eintragen; Tabelle `esppdh_calibrations` (Migration 700), nur anhängen |

## Schritte (Tests zuerst)

1. `esppdh`: Baustein, Erzeuger, Themen, Vorlage mit abgeleitetem Hauptwert (`Derived`), Mustergeräte.
2. Erzeugte Konfiguration mit ESPHome 2026.10.2 (`config`, `compile`).
3. Migration 700, zweimal gegen eine frische postgres:18.
4. Web: berechneter Wert und Messstelle beim Anlegen, Ampel aus der Stärke, Kalibrieren (`esppdh.edit` am Gerät, dazu das
   Recht für Zuordnungen, wenn sich die Formel ändert), Karte, Anschlussbild.
5. Handbuch, Änderungsprotokoll, Entwurf, AGENTS.md; Prüfung im Browser.

## Festlegungen

- **Nicht gleichzeitig, aber abwechselnd:** Der ADS1115 hat nur einen Wandler. Eine Messrunde liest deshalb mehrmals oben – unten – unten – oben
  mit 860 Messungen je Sekunde, zusammen etwa 0,12 s, und mittelt je Seite. Eine gleichmäßige Bewegung der Platte hebt sich dadurch auf,
  schnelles Flattern nicht; Vorlage und Handbuch sagen das. Gerechnet wird im PDH, das Kalibrieren braucht deshalb keine neue Firmware.
- **Kein falsches Maß ohne Platte:** Gültig ist nur, wenn jede einzelne Messung zwischen 4,05 und 19,95 mA liegt. Die Enden (je 0,3 % des Bereichs)
  zählen nicht, damit ein Sensor, der bei 20 mA stehen bleibt, samt Messfehler nie als Maß gilt. Der OD Mini Prime gibt ohne Messung ab
  Werk 24 mA aus (`ALrM = cLMP`, `LiMt = 24.0`); stünde er auf `hold`, bliebe das alte Maß stehen – die Anleitung verlangt `cLMP`.
- **Messwiderstand höchstens 130 Ω** (Vorgabe 100): Bei 24 mA liegen dann 3,1 V am Wandler. Die 150 Ω aus Etappe 2 wären mit
  3,6 V schon die Grenze des Eingangs. Schutzbeschaltung wie in Etappe 2.
- Ohne Kalibrierung zeigt die Ampel „nicht kalibriert“, nie „in Toleranz“, und meldet nichts. Dasselbe gilt, wenn der Baustein oder
  das Grundmaß nach dem Kalibrieren geändert wurde.
- **Kalibriert wird nur mit passender Firmware:** Das Gerät meldet seinen Bau, der Bau kennt seine Angaben (`esppdh_builds.blocks`); die Kalibrierung merkt
  sich den Bau. Gerechnet wird mit dem frischen Wert, aber nur, wenn er höchstens 0,1 mm von dem abweicht, den die Person gesehen hat. Rückfrage
  und Firmware gelten nur für den Stand, der unter der Zeilensperre noch gilt (`esppdhLockSame`).
- **Ungültige Kalibrierung verschiebt nichts** (`corr`); der berechnete Wert steht so lange still (`esppdhCalcGuard`, bei jedem Lauf neu geprüft), damit in der
  Messstelle nie ein ungeprüftes Maß steht. Die Formel behält die Korrektur (`storedCorr`), damit eine Änderung von Hand erkennbar bleibt.
- Grundmaß am Gerät änderbar, ohne neue Firmware; die Kalibrierung gilt danach nicht mehr.
- Kalibriert wird mit einem Punkt (Verschiebung). Eine zweite Platte anderer Stärke prüft die Steigung; das PDH rechnet sie nicht ein.
- Jede Kalibrierung ist eine neue Zeile (Sollmaß, Anzeige, Korrektur, Person, Zeit, Einstellungen). Eine von Hand geänderte
  Formel überschreibt das PDH nie, dann lässt sich nicht kalibrieren.

## Quellen (gelesen am 31.12.2026)

| Angabe | Quelle |
|---|---|
| VL53L0X: Genauigkeit 3–7 % innen, Nullpunkt typisch ±10 mm | Datenblatt ST DS11555 Rev 6, Tabellen 13 und „Ranging offset error“, <https://www.st.com/resource/en/datasheet/vl53l0x.pdf> |
| OD1-B035H15I25: 20–50 mm, Wiederholgenauigkeit 6 µm, Linearität ±30 µm (beides mit Mittelung 512, weiße Keramik, gleichbleibende Umgebung), Drift ±0,08 % des Messbereichs je K, 12–24 V, 1,92 W, Warmlauf 5 min, Ausgang 4–20 mA an höchstens 300 Ω, Laserklasse 1, Belegung brn L+, blu 0 V, blk Ausgang | Datenblatt SICK 6050504, <https://www.sick.com/media/pdf/8/48/948/dataSheet_OD1-B035H15I25_6050504_en.pdf> |
| OD1-B100H50I25: 50–150 mm, 20 µm, ±100 µm | Datenblatt SICK 6050512, <https://www.sick.com/media/pdf/2/52/952/dataSheet_OD1-B100H50I25_6050512_en.pdf> |
| Verhalten ohne Messung (`ALrM`, `LiMt`), Mittelung ab Werk 64, Anlernen von 4 und 20 mA, „keine Sicherheitskomponente“, Montage nur durch Fachpersonal | Betriebsanleitung SICK IM0109001, <https://cdn.sick.com/media/docs/1/01/001/operating_instructions_od_mini_prime_en_ko_im0109001.pdf> |
| ADS1115: Verstärkungsfehler höchstens 0,15 % (bei ±2,048 V, 25 °C) | Datenblatt TI SBAS444, <https://www.ti.com/lit/ds/symlink/ads1115.pdf> |
| `on_value`, `component.update`, `platform: template` | <https://esphome.io/components/sensor/>, Quelltext ESPHome 2026.10.2 |

Berechnet und nicht aus einer Quelle: größter Messwiderstand, Sicherungen, Anteil von Wandler und Messwiderstand am Fehler
(0,15 % + 0,1 % von 20 mA = 0,05 mA, bei 30 mm Messbereich etwa 0,09 mm je Sensor), Anteil der Dioden 1N5711 (0,2 µA · 4,7 kΩ / 100 Ω =
0,01 mA, etwa 0,02 mm bei 25 °C). Quellen zu Dioden und Sicherung stehen im Plan zu Etappe 2. Dass der Ausgang gegen 0 V treibt, folgt aus
der Belegung; das Anschlussbild verlangt deshalb eine Messung vor dem Anschließen des Wandlers.
