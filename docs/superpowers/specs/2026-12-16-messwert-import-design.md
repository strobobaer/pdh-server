# Messwerte ohne Handeingabe – Entwurf

Stand 16.12.2026. Status: **Entwurf, noch nicht bestätigt.** Baut auf den Anlagenwerten auf
(seit 0.82.205, `2026-12-16-anlagenwerte-wartung-design.md`).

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
- Am Spiegel und in der Wartungssperre läuft nichts. Anlagen im Bau und inaktive Anlagen ruhen.
- Automatisch versorgte Größen fragt der Wartungsauftrag nicht mehr ab (nur wenn ein
  Checklisten-Punkt gezielt darauf zeigt). Ist die Quelle länger still, wird wieder gefragt.

## 4. Wenn ein Wert nicht passt

Das PDH korrigiert nie selbst. Passt ein Wert nicht, steht er als **Prüffall** an der Messgröße,
und die verantwortliche Person wird einmal benachrichtigt.

| Fall | Verhalten |
|---|---|
| Zähler läuft rückwärts | nicht speichern. Wahl: **„Zähler getauscht oder zurückgesetzt“** (mit Grund) oder „Verwerfen“ |
| Anstieg über dem Höchstwert je Tag | nicht speichern. „Trotzdem übernehmen“ oder „Verwerfen“ |
| Keine Zahl, mehrdeutig, negativ | nicht speichern, Grund anzeigen |
| Außerhalb von Min/Max | **speichern**, rot, Ticket wie bisher |

Bis zur Entscheidung wird für diese Größe nicht weiter übernommen; so entsteht nur ein Prüffall.
Nach einem Zählertausch bleibt der gelaufene Anteil in den Zählerplänen erhalten (wie heute).
Falsche übernommene Werte setzt man wie gewohnt „Ungültig“.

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

## 8. Fragen an den Anwender

1. **Wie oft als Vorgabe?** Empfehlung: täglich, je Quelle änderbar.
2. **Rückwärts laufender Zähler:** selbst als Tausch buchen oder nachfragen? Empfehlung: immer
   nachfragen; ein Messfehler sähe sonst wie ein Tausch aus.
3. **Automatisch versorgte Werte in der Wartung:** ausblenden oder trotzdem ablesen lassen?
   Empfehlung: ausblenden, solange die Quelle liefert.
4. **Reihenfolge:** Empfehlung 1 → 2 → 3. Wenn die Tankungen dringender sind als die
   Maschinendaten: 2 → 3 → 1.
5. **Woher kommen Tankungen und Kilometer?** Empfehlung: „Tanken“ von Hand am Handy, dazu die
   Datei für Listen aus Tankautomat oder Tankkarte. Bitte eine Beispieldatei schicken.
6. **Durchschnittsverbrauch** mit anzeigen? Empfehlung: ja, nur als Anzeige in Teilpaket 3,
   unter der Annahme „jedes Mal vollgetankt“, ohne Alarm.
