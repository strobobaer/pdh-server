# ESPPDH-Vorlagen für Messaufgaben (Kurzentwurf, 28.12.2026)

**Status: bestätigt 28.12.2026.** Gebaut: Etappe 1 (0.82.491), Etappe 2 (0.82.528), Etappe 3 (0.82.529), Etappe 4 (0.82.530). Der Text
unten beschreibt den Stand vor dem Bau (`main` 0.82.482). Baut auf `2026-11-18-esppdh-design.md` und
`2026-11-21-esppdh-sensoren-webserver-design.md` auf.

## 1. Was schon da ist

| Vorhanden | Wo im Code |
|---|---|
| Gerät anlegen (Anlage, Platine, WLAN/Kabel), Firmware bauen, per USB und übers Netz aufspielen | `internal/web/esppdh*.go` |
| Sechs Platinen mit Pin-Prüfung, dazu „Andere Platine“ ohne Prüfung | `internal/modules/esppdh/boards.go` |
| **Vier Bausteine:** S0-Zähler, Stromzange SCT-013, Energiemesser PZEM-004T, Stückzähler | `internal/modules/esppdh/blocks.go` |
| Letzte Werte am Gerät, an der Anlage und am Terminal | `esppdh_values.go`, `infra_esppdh.go` |
| Berechnete Werte (Formel mit Fassungen) | `internal/modules/calc`, `calc_values.go` |
| Energie-Messstellen mit Schwellwerten und Meldung | `internal/modules/energie/thresholds.go` |

**Es fehlt:**
- Vorlagen für Anwender. `samples.go` enthält nur Muster für die automatische Probe neuer ESPHome-Versionen.
- Der Weg vom Gerät zum nutzbaren Wert. Für Formel, Messstelle oder Export muss der Anwender jeden
  Wert heute einzeln von Hand zuordnen.
- Weitere Sensoren. Der am 21.11. freigegebene Sensorkatalog (Teil 2) ist im Code nicht vorhanden; Temperatur,
  Druck und Abstand gehen deshalb noch nicht.

**Schon entschieden (21.11.2026):** Vorlagen entstehen in ESPPDH, auch eigene, und der Copilot darf
Sensoren, Rechnung und Anleitung vorschlagen; der Anwender bestätigt. Beispiel: Plattenstärke mit zwei
Abstandssensoren. Vorschlag von damals: Das Gerät misst, das PDH rechnet und bewertet.

## 2. Ziel und Umfang

„Ich will … messen“ statt „Ich brauche Baustein X an Pin Y“. Eine Vorlage bringt mit: Bausteine und
Pins je Platine, Einkaufsliste, Anschlussbild, Zuordnung der Werte, Formel, Grenzwerte und eine
Anleitung zur Inbetriebnahme.

| Vorlage | Sensor | Geht mit |
|---|---|---|
| Strom und Energie eines Verbrauchers | PZEM-004T | heutigen Bausteinen |
| Vorhandener Stromzähler | S0-Ausgang | heutigen Bausteinen |
| Maschine läuft / steht | SCT-013 und Schwelle | heutigen Bausteinen und Formel |
| Stückzahl und Takt | Lichtschranke, Kontakt | heutigem Baustein; Takt braucht eine Ergänzung |
| Temperatur (Lager, Schaltschrank) | DS18B20 | neuem Baustein |
| Raumklima | SHT3x oder BME280 | neuem Baustein |
| Druck, Füllstand | Geber 4–20 mA | neuem Baustein mit Wandler |
| Plattenstärke, Länge | zwei Abstandssensoren | neuem Baustein und Kalibrierung |

**Nicht dabei:** Ausgänge schalten, Sicherheitsfunktionen, Abrechnung (die Geräte sind nicht geeicht), freier
Programmtext auf dem Gerät (`lambda`), Ersatz für ein kalibriertes Messmittel.

## 3. Bedienung (neuer Rahmen)

Auf der Seite ESPPDH im Menüband: **„Aus Vorlage“** neben „Neues Gerät“. Der Assistent hat fünf Schritte:

1. **Aufgabe** wählen (Kacheln mit Skizze, was gemessen wird und was man braucht).
2. **Gerät:** Name, Anlage, Anschluss, Platine. Vorgeschlagen wird je nach Anschluss: **ESP32 DevKit bei WLAN,
   Olimex ESP32-POE bei Kabel**; änderbar. Unpassende Platinen sind grau, mit Grund.
3. **Angaben:** nur, was die Vorlage fragt, z. B. Impulse je kWh, Zangentyp, Sollstärke, Toleranz.
4. **Prüfen:** Übersicht mit Pins, Anschlussbild, Einkaufsliste (druckbar) und allem, was angelegt wird.
5. **Anlegen und in Betrieb nehmen:** bauen, aufspielen, dann eine Checkliste: Gerät meldet sich, Wert
   kommt an, Wert plausibel, falls nötig **Kalibrieren** mit bekanntem Maß (Datum, Person, Abweichung).

**Grenzwerte:** Liegt ein Wert außerhalb, zeigen Gerät, Anlage und Widget das mit der Ampel. Eine **Meldung**
lässt sich je Gerät zuschalten, ab Werk ist sie aus. Ein Ticket entsteht nie von selbst.

Danach ist es ein gewöhnliches Gerät, das man frei ändern kann. Ändert sich die Vorlage, bleibt es, wie
es ist; die Seite zeigt höchstens „neuere Fassung der Vorlage vorhanden“.

## 4. Wo gerechnet wird

(a) Auf dem Gerät: schnell, aber jede Änderung braucht neue Firmware. (b) **Im PDH über „Berechnete
Werte“:** änderbar ohne Flashen, mit Fassungen nachvollziehbar. **Vorschlag: (b)**, wie am 21.11. vorgesehen.
Grenze: Die meisten Werte kommen alle 10 Sekunden. Schnelle Vorgänge (jede einzelne Platte im Takt)
brauchen später eine Auslösung am Gerät.

## 5. Rechte und Sicht

- Gerät aus Vorlage: `esppdh.edit` in der Abteilung der Anlage (`hasPermRec`), wie heute. Zuordnung, Formel
  und Messstelle legt der Assistent nur an, wenn die Person das jeweilige Recht hat; sonst steht dort,
  was fehlt und wer es ergänzen kann.
- Eigene Vorlagen (Etappe 4) nur mit dem neuen Recht `esppdh.templates` („Vorlagen anlegen und freigeben“), eingeordnet
  unter `esppdh.view`; die Migration gibt es den Rollen, die `esppdh.admin` haben. Wer nur Geräte anlegen darf, nutzt die Vorlagen,
  ändert sie aber nicht.
- Werte sehen wie heute mit `esppdh.values` und Sicht auf die Anlage.

## 6. Widget

„Messgeräte“: Geräte mit Zustand, letztem Hauptwert der Vorlage und Ampel (in Toleranz, außerhalb,
meldet sich nicht). Sicht und Abteilungsgrenze wie auf der Seite; ohne `esppdh.values` nur der Zustand.

## 7. Datenmodell (grob)

- Mitgelieferte Vorlagen liegen als geprüfte Dateien im Programm, mit Schlüssel und Fassung.
- `esppdh_devices`: Vorlagenschlüssel, Fassung, die Angaben aus Schritt 3 und „Meldung bei Grenzwert“ (aus).
- `esppdh_calibrations` neu: Gerät, Baustein, Sollmaß, Anzeige, Korrektur, Person, Zeit, Bau der Firmware; nur anhängen.
- Ohne gültige Kalibrierung liefert der berechnete Wert nichts (Wächter `esppdhCalcGuard`).
- `esppdh_templates` erst in Etappe 4: eigene Vorlagen als Daten, geprüft gegen die Bausteinliste.
- Zuordnungen, Formeln und Messstellen liegen in den vorhandenen Tabellen, mit Verweis auf das Gerät.

## 8. Etappen

1. Assistent und die Vorlagen mit heutigen Bausteinen: Energie, Zähler, Maschine läuft / steht, Stückzahl. Dazu
   Zuordnung der Werte, Ampel, zuschaltbare Meldung und Widget.
2. Neue Bausteine: DS18B20, SHT3x/BME280, Analogeingang 4–20 mA; dazu ihre Vorlagen.
3. Abstandssensor, Kalibrierung, Vorlage Plattenstärke.
4. Eigene Vorlagen und Vorschläge des Copiloten.

Jede Etappe wird **an einer echten Platine** geprüft; das ist bisher für keinen Baustein geschehen. Dazu
Mustergeräte in `samples.go`, damit neue ESPHome-Versionen auch die Vorlagen proben.

## 9. Risiken

- **Elektrische Gefahr:** PZEM und Arbeiten im Schaltschrank nur durch Elektrofachkräfte; der Hinweis steht
  vor dem Anschlussbild und ist zu bestätigen.
- **Zähler beginnen nach einem Neustart des Geräts bei 0** (S0, Stückzahl). Die Vorlage muss mit dem Zuwachs
  rechnen, sonst springt die Auswertung. Vor Etappe 1 am Rechenweg prüfen.
- **Scheingenauigkeit:** Günstige Abstandssensoren liegen oft im Millimeterbereich und hängen von Oberfläche und
  Staub ab. Vor Etappe 3 an echten Platten messen; ohne brauchbares Ergebnis keine Vorlage.
  **Geändert am 31.12.2026:** Der Anwender lässt Etappe 3 vor dieser Messung bauen. Die Messung fehlt weiter. Deshalb sagen
  Vorlage und Handbuch, dass die Genauigkeit nicht geprüft ist, und nennen nur Angaben des Herstellers. Günstige
  Laufzeit-Sensoren gibt es nicht; vorgesehen sind Laser-Abstandssensoren mit 4–20 mA (Plan `plans/2026-12-31-esppdh-vorlagen-3.md`).
- **Fremdeinfluss im Netz:** weiter ein eigener Broker-Zugang je Gerät; Vorlagen enthalten nie Kennwörter.

## 10. Antworten des Anwenders (28.12.2026)

1. **Beginn:** mit dem, was heute schon geht: Energie, Zähler, Maschine läuft, Stückzahl (1a → Etappe 1).
2. **Wert außerhalb der Grenzen:** Anzeige; Meldung je Gerät zuschaltbar, kein selbsttätiges Ticket
   (2a → Abschnitt 3).
3. **Eigene Vorlagen:** nur mit dem neuen Recht, zuerst die ESPPDH-Bereichsadministratoren (3a → Abschnitt 5).
4. **Platine:** Vorschlag je nach Anschluss, ESP32 DevKit bei WLAN, Olimex ESP32-POE bei Kabel (4a → Abschnitt 3).
