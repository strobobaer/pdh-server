# Messwerte ohne Handeingabe – Entwurf

Stand 16.12.2026. Status: **vom Anwender bestätigt** („Passt, alle sechs Empfehlungen, Messwert-Import
Teil 1 bauen zu 2. rückwärtslauf auch erlauben, 5. vorerst von hand evtl später als import“).
Teilpaket 1 ist mit 0.82.212 gebaut. Baut auf den Anlagenwerten auf (seit 0.82.205,
`2026-12-16-anlagenwerte-wartung-design.md`).

## 1. Ziel und Bestand

Betriebsstunden, Laufmeter, Drücke, Kilometer und Tankungen sollen von selbst oder aus einer
Datei an der Anlage landen. **Vorhanden und wird weiter benutzt:**

- **Messgrößen und Verlauf** (Reiter „Messwerte“): Zählertausch, Grenzen, größter Anstieg je Tag,
  automatisches Ticket, Zählerpläne, fällige Aufträge. Die Quelle „Import“ ist schon vorgesehen.
- **Zuordnungen** unter Import/Export (MQTT, OPC UA, Modbus, SQL, Web, Excel/CSV, berechnete
  Werte): Jede hat eine Anlage, den letzten Wert und dessen Zeit. MQTT empfängt laufend, die
  anderen über „Abfragen“ mit Intervall.
- **Fuhrpark:** Gerätetyp Fahrzeug mit Feldsatz (Kennzeichen, Antrieb, Tankinhalt …) und die
  Messgrößen-Art **Verbrauch**. Eine Tankung lässt sich heute also schon von Hand eintragen.
  **Es fehlen** Kilometerstand und Tankmenge als fertige Messgrößen, ein gemeinsames Erfassen
  und der Durchschnittsverbrauch.

Influx gibt es im PDH noch nicht als Konnektor. Es ist nicht Teil dieses Pakets; ein späterer
Konnektor liefert Zuordnungen und funktioniert dann ohne Änderung mit.

Es entsteht **keine** zweite Anbindung und kein zweiter Werte-Speicher: Eine Messgröße bekommt
nur eine **Quelle** = eine vorhandene Zuordnung. Energie-Messstellen bleiben unverändert.

## 2. So geht's

**Automatisch übernehmen**

1. Unter Import/Export die Zuordnung zur Anlage anlegen und prüfen, dass Werte ankommen.
2. An der Anlage Reiter „Messwerte“ öffnen und bei der Messgröße „Quelle“ wählen.
3. Zuordnung wählen (nur solche dieser Anlage und ihrer Unteranlagen).
4. Bei Bedarf **Faktor** (z. B. Sekunden in Stunden) und **Versatz** (Abgleich mit der Anzeige am
   Gerät) eintragen. Die Vorschau zeigt: „Quelle 7 200 → 2,0 h“.
5. Übernahme wählen: stündlich, **täglich (Vorgabe)**, wöchentlich oder monatlich. Speichern.

**Aus einer Datei**

1. „Messwerte aus Datei“ öffnen (CSV oder Excel; eine Vorlage lässt sich herunterladen).
2. Spalten: Anlage (Pfad, Seriennummer oder Kennzeichen), Messgröße, Datum/Zeit, Wert, Vermerk.
3. Die Vorschau zeigt je Zeile: neu, schon vorhanden, fehlerhaft (mit Grund).
4. „Übernehmen“. Nicht eindeutige Anlagen werden nie geraten.

## 3. Wann ein Wert übernommen wird

- Nicht im Takt des Messpunkts, sondern im gewählten Abstand, immer der jüngste Wert.
- **Zählerstand:** nur wenn er sich geändert hat. **Messwert:** einmal je Abstand.
  **Zustand/Text:** nur bei Änderung.
- Wird eine Grenze neu verletzt, wird sofort übernommen (höchstens einmal am Tag), damit Ticket
  und Markierung nicht bis morgen warten. Das ersetzt keine Störmeldeanlage.
- Kommen keine neuen Daten, wird nichts wiederholt. An der Messgröße steht „Keine Daten seit …“.
- Ticket oder Kommentar entsteht bei Werten aus der Quelle nur beim Übergang von „in Ordnung“ nach
  „außerhalb“, höchstens einmal am Tag.
- Ruht die Anlage der Zuordnung (Unteranlage), liefert sie auch nicht an die übergeordnete.
- Am Spiegel und in der Wartungssperre läuft nichts. Anlagen im Bau und inaktive Anlagen ruhen.
- Automatisch versorgte Größen fragt der Wartungsauftrag nicht mehr ab (nur wenn ein
  Checklisten-Punkt gezielt darauf zeigt). Ist die Quelle länger still, wird wieder gefragt.

## 4. Wenn ein Wert nicht passt

Das PDH korrigiert nie selbst. Passt ein Wert nicht, steht er als **Prüffall** an der Messgröße,
und die verantwortliche Person wird einmal benachrichtigt.

| Fall | Verhalten |
|---|---|
| Zähler läuft rückwärts (ohne den Haken unten) | nicht speichern. Wahl: **„Zähler getauscht oder zurückgesetzt“** (mit Grund) oder „Verwerfen“ |
| Anstieg über dem Höchstwert je Tag | nicht speichern. „Trotzdem übernehmen“ oder „Verwerfen“ |
| Keine Zahl, mehrdeutig, negativ | nicht speichern, Grund anzeigen |
| Außerhalb von Min/Max | **speichern**, rot, Ticket wie bisher |

Bis zur Entscheidung wird für diese Größe nicht weiter übernommen; so entsteht nur ein Prüffall.
Nach einem Zählertausch bleibt der gelaufene Anteil in den Zählerplänen erhalten (wie heute).
Falsche übernommene Werte setzt man wie gewohnt „Ungültig“.

**Haken „Zähler darf rückwärts laufen“** (je Messgröße, je Anlage änderbar, Vorgabe aus):

- Ein kleinerer Stand wird ohne Tausch und ohne Rückfrage angenommen – Handeingabe,
  Wartungsabschluss, App, Schnittstelle und Quelle; auch ein rückdatierter Stand, der größer als ein
  später erfasster ist. Negative Stände bleiben ungültig, „Anstieg je Tag“ gilt weiter.
- Zuwachs ist **netto** (letzter minus früherer Stand, Tausch ausgenommen): Zählerzyklus und Plan
  „alle N“ rechnen so. Plan „ab Wert“ wird wieder scharf, sobald der Stand darunter fällt; je Plan
  bleibt höchstens ein offener Auftrag.
- Ein echter Tausch wird beim Eintragen angehakt (mit Grund); sein Anteil in den Plänen bleibt.
- Ein offener Prüffall „rückwärts“ erledigt sich, wenn der Haken gesetzt wird.

Ohne Haken fragt das PDH nach wie oben und bucht nie selbst einen Tausch.

In der Datei gelten dieselben Regeln je Zeile; die Zeilen werden nach Datum einsortiert, damit
auch Nachträge gehen. Für Werte, die älter als sieben Tage sind, entsteht kein Ticket. Schon
vorhandene Zeilen (Anlage, Größe, Zeit, Wert) werden übersprungen.

## 5. Rechte

| Tätigkeit | Recht (an der Anlage) |
|---|---|
| Quelle einrichten, ändern, entfernen | `infrastructure.edit` und `import.read` |
| Prüffall entscheiden | `infrastructure.readings` oder `infrastructure.edit` |
| Datei einlesen | `infrastructure.readings` oder `infrastructure.edit`, je Zeile geprüft |
| Ansehen | wer die Anlage sieht |

Kein neues Recht. Automatisch übernommene Werte haben als Quelle „Import“ und keine Person; wer
die Quelle eingerichtet hat, steht in der Historie der Anlage.

## 6. Nicht dabei

- Keine Trendaufzeichnung im Sekundentakt (dafür Energie oder Grafana).
- Kein Schreiben zurück an Maschine oder Fremdsystem.
- Keine Umrechnung mehrerer Quellen (dafür gibt es „Berechnete Werte“ als Quelle).
- Keine direkte Anbindung von Tankkarten-Anbietern, Zapfsäulen oder GPS (nur deren Datei).
- Kein Tankkosten-Controlling (Preise, Belege, Abrechnung).

## 7. Teilpakete

1. **Quelle an der Messgröße:** Einrichten, zeitliche Übernahme, Prüffälle, Handbuch.
2. **Datei:** Vorlage, Vorschau, Übernehmen; an der Anlage und für viele Anlagen.
3. **Fuhrpark:** mitgelieferte Messgrößen Kilometerstand, Betriebsstunden und Tankmenge im
   Feldsatz Fahrzeug; Knopf „Tanken“ (Liter und Stand in einem Schritt, auch am Handy);
   Verbrauch l/100 km bzw. l/h seit der letzten Tankung.

Jedes Paket ist einzeln nutzbar. Migrationsnummern und Versionen werden beim Bau vergeben.

## 8. Fragen an den Anwender (entschieden: alle Empfehlungen, Abweichungen bei 2 und 5)

1. **Wie oft als Vorgabe?** Empfehlung: täglich, je Quelle änderbar.
2. **Rückwärts laufender Zähler:** selbst als Tausch buchen oder nachfragen? Empfehlung: immer
   nachfragen; ein Messfehler sähe sonst wie ein Tausch aus.
   **Antwort:** Rückwärtslauf auch erlauben – als Haken je Messgröße (Abschnitt 4).
3. **Automatisch versorgte Werte in der Wartung:** ausblenden oder trotzdem ablesen lassen?
   Empfehlung: ausblenden, solange die Quelle liefert.
4. **Reihenfolge:** Empfehlung 1 → 2 → 3. Wenn die Tankungen dringender sind als die
   Maschinendaten: 2 → 3 → 1.
5. **Woher kommen Tankungen und Kilometer?** Empfehlung: „Tanken“ von Hand am Handy, dazu die
   Datei für Listen aus Tankautomat oder Tankkarte. Bitte eine Beispieldatei schicken.
   **Antwort:** vorerst von Hand, eventuell später als Import.
6. **Durchschnittsverbrauch** mit anzeigen? Empfehlung: ja, nur als Anzeige in Teilpaket 3,
   unter der Annahme „jedes Mal vollgetankt“, ohne Alarm.
