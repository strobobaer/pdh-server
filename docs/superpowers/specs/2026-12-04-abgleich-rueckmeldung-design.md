# Abgleich: Beenden und Kommentare zurückmelden, Bereiche und Nummern nutzen – Entwurf, 04.12.2026

Wünsche des Anwenders (04.12.2026): „wird ein vorgang beendet so soll das auch ins fremdsystem übertragen werden“,
„es sollen aber auch kommentare übertragen werden“, „da gibt es zum Beispiel die Tabelle fault area diese ist aber mit der
faultsubarea verknüpft“, „Können wir die Zahlen auch im Infrastruktur als feldsätze hinterlegen“. Reihenfolge bestätigt („Ok so machst du es“).

## Befund im Fremdsystem (nur gelesen)
- Beendet wird nur, was eine Behebung braucht: `NeedsResolvement = 1` (138 Zeilen, davon 136 mit `Resolved = 1`, 2 offen mit leerem
  `FaultEnd`). Bei `NeedsResolvement = 0` steht `Resolved` immer auf 0.
- Beim Beenden setzt das Fremdsystem `Resolved = 1`, `ResolvedBy` (Name), `FaultEnd` (Zeitpunkt) und legt fast immer einen Kommentar mit
  `IsResolvingComment = 1` an (137 zu 136).

## Bestand im PDH
Hinaus gehen nur Änderungen an Tickets und Störungen (acht feste Felder) und neue Kommentare. Das Beenden selbst, der Name, Maßnahmen,
Rüstzeiten, Ordnung & Sauberkeit und Stillstände gehen nicht hinaus.

## Teil A (0.82.107): Rückmeldung
**Neuer Schritt „Rückmeldung“ am Profil** (nur wenn „Schreiben erlaubt“ an der Verbindung):
1. **Beenden zurückmelden** (Schalter). Spalten zum Auswählen, jede freiwillig:
   *Erledigt* (Spalte, Wert für erledigt, Wert für offen), *Beendet am*, *Beendet von*.
   Bedingung „Nur wenn …“ mit demselben Editor wie die Regeln (Vorschlag: `NeedsResolvement` ist wahr).
2. **Wann:** Sobald ein verknüpfter Vorgang im PDH von einer Person erledigt wird – Ticket, Störung, Rüstzeit, Ordnung & Sauberkeit, Stillstand,
   auch vom Terminal und aus der App. „Beendet von“ ist der Name der Person, „Beendet am“ der Zeitpunkt der Erledigung.
   *Beendet am* wird nur geschrieben, wenn es im Fremdsystem noch leer ist; ein vorhandenes Ende bleibt.
3. **Wieder geöffnet:** Öffnet jemand den Vorgang im PDH wieder, geht *Erledigt* zurück auf „offen“ und *Beendet von* wird geleert. *Beendet am* wird nur
   geleert, wenn das PDH es selbst geschrieben hat.
4. **Nie hinaus gehen:** was der Abgleich selbst setzt, „Auf alle bisherigen Importe anwenden“, der Nachtlauf ins Archiv, und alles, was vor dem Einschalten erledigt wurde.
5. **Kommentare:** wie heute, dazu **Maßnahmen** (Schalter, Vorgabe an). Neue Angabe an der Kommentartabelle: Spalte **„Lösung“** (hier `IsResolvingComment`).
   Beim Beenden geht der Lösungstext als Kommentar mit „Lösung = ja“ hinaus, alle anderen mit „nein“. Ohne Lösungstext steht „Im PDH erledigt“.
6. **Kein Echo:** Was das PDH geschrieben hat, erkennt der nächste Lauf wieder: kein doppelter Kommentar, keine erneute Änderung, kein Wiederöffnen.
   Holt der Lauf eine Zeile, bevor die Rückmeldung draußen ist, bleibt der Vorgang im PDH erledigt.
7. **Sicherheit wie bisher:** eine Zeile über ihren Schlüssel, nie löschen, Warteliste mit Wiederholung, Meldung am Vorgang nach fünf Fehlversuchen.
   Kommentare höchstens einmal. Der Schreibversuch prüft die neuen Spalten mit und rollt zurück. Ist „Erledigt“ in der Fremdzeile schon gesetzt,
   wird nichts überschrieben (wer zuerst beendet, steht drin).

Recht: `sync.edit` zum Einrichten wie bisher, kein neues Recht. Eine Migration (Angaben am Profil, Auslöser für die übrigen Arten und für Maßnahmen).
Vorlagen und KI-Zugang kennen die neuen Angaben.

## Teil B (0.82.108): Bereiche und Nummern
1. **Nachschlagen über zwei Tabellen:** Eine Nachschlagetabelle bekommt wahlweise eine zweite (`FaultSubAreas.FaultAreaId` → `FaultAreas`).
   Texte lauten dann „Halle 8 - DL2 › Bandsäge“, auch in der Zuordnungsliste (statt fünfmal „Aufgabe“).
2. **Rückfall auf den Bereich:** eigene Liste „Anlage des Bereichs“. Fehlt ein Unterbereich in der Liste „Anlage“, gilt die Anlage seines Bereichs.
3. **Nummern aus dem Feldsatz:** Am Profil ein Feld der Anlage wählen (hier „Unterbereich-Nr.“). Steht eine Nummer nicht in der Liste, sucht der Abgleich die
   Anlage, in deren Feld sie steht (mehrere mit Komma). Nur bei genau einem Treffer.
   Reihenfolge: Zuordnungsliste → Feld an der Anlage → Anlage des Bereichs → Vorgabe. Neue Anlagen brauchen dann nur noch die Nummer im Feldsatz.

## Nicht enthalten
Neue Meldungen im Fremdsystem anlegen; Status-Übersetzung je Art (mit „Beenden zurückmelden“ nicht nötig); zentrale Löschfunktion für Importe
(der Anwender: „es dürfen alle stehen bleiben“).
