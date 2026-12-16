# Entwurf: Protokollierung und Formular-Designer (15.12.2026)

Stand: vom Anwender am 15.12.2026 bestätigt („Ja, so passt es, schreib den Bauplan und bau ihn“). Festgelegt sind: Weg C **und** A, zuerst Wartungs- und Zeitprotokoll, ein
fester Menüband-Reiter „Protokollierung“ mit den genannten Knöpfen, und: Admins, Manager, Meister und
Verantwortliche dürfen freigeben, **auch die eigene Arbeit** (das ersetzt die frühere Festlegung „selbst
freigeben nein“). Nachtrag vom selben Tag: dazu ein **Wochenbericht Vorgänge** als Vorlage, und der Designer ist an
**PowerPoint** angelehnt.

## Zweck

Protokolle sollen im PDH an einer Stelle entstehen, geprüft, freigegeben, gedruckt und verschickt werden – von
Hand oder von selbst. Heute gibt es nur das Wartungsprotokoll: Es entsteht beim Abschluss als PDF, hängt am
Auftrag und an der Anlage, ohne Freigabe und ohne Liste. Für Zeiten gibt es nur die Liste mit CSV-Export.

## Ziele

- Ein Protokoll ist ein eigener Eintrag mit Nummer, Art und Stand: **Entwurf → Freigegeben → Versendet**.
- Fünf Arten: Wartungsprotokoll (ein Auftrag), Zeitprotokoll (Zeitraum mit Person, Gruppe oder Abteilung),
  Wochenbericht Vorgänge (Kalenderwoche für Abteilung, Anlage mit Unteranlagen oder alles),
  Vorgangsplanung (ein kommender Zeitraum) und Projektprotokoll mit Meilensteinfestsetzung.
- Reiter „Protokollierung“: Erstellen, Auswählen, Drucken, Freigeben, Senden, Automatik, Zeitplan, Trigger.
- Das Aussehen liegt als Vorlage (Daten) vor, nicht fest im Programm; Stufe 2 bearbeitet genau diese Vorlagen.

## Nicht-Ziele

- Keine weiteren Protokollarten (Labor, Inventur, Störung) in diesem Paket.
- Keine gezeichnete oder qualifizierte elektronische Unterschrift; freigegeben heißt Name, Datum, Uhrzeit.
- Kein Nachbau von PowerPoint: keine Übergänge, Animationen oder Vorführansicht für Protokolle.
- Keine Meldung, wenn Zeitbuchungen nach der Freigabe geändert werden.
- Kein Verschicken am Terminal und unter dem Systembenutzer.

## Ansätze

| Ansatz | Bewertung |
|---|---|
| **A: Protokoll als eigener Eintrag, Vorlagen als Daten** | Gewählt (mit C). |
| B: nur Knöpfe um die vorhandenen PDFs | Verworfen: Eine Freigabe bliebe nirgends festgehalten. |
| **C: freier Designer für Protokolle** | Gewählt als Stufe 2, neben A, auf der Werkbank des Etiketten-Designers. |

## Stufe 1: Protokollierung

### Menüband

Reiter „Protokollierung“ in **jedem Bereich**, rechts neben den Bändern des Bereichs und vor „Ansicht“,
sichtbar mit `protocols.view`. Er führt auf die Liste der Protokolle. Im klassischen Rahmen gibt es den
Menüpunkt „Protokolle“ mit denselben Knöpfen auf der Seite. „Drucken“, „Freigeben“ und „Senden“ sind grau mit
Grund, solange nichts Passendes ausgewählt ist.

| Knopf | Wirkung |
|---|---|
| Erstellen | Art wählen. Wartung: abgeschlossenen Auftrag. Zeit: Zeitraum und Person, Gruppe oder Abteilung. Wochenbericht: Kalenderwoche und Bereich. Ergibt einen Entwurf. |
| Auswählen | Liste aller sichtbaren Protokolle mit Filtern (Art, Stand, Zeitraum, Anlage, Person); Mehrfachauswahl. |
| Drucken | PDF; ein Entwurf trägt quer „Entwurf“. |
| Freigeben | Name und Datum auf das PDF, danach unveränderlich. |
| Senden | PDF als Mail-Anhang an gewählte Benutzer oder Adressen; wer, wann, an wen bleibt am Protokoll stehen. |
| Automatik | Je Art: ein- oder ausschalten, was von selbst entsteht; Standardempfänger. |
| Zeitplan | Regeln: täglich, wöchentlich oder monatlich zu einer Uhrzeit; Zeitraum ist der Vortag, die Vorwoche oder der Vormonat. |
| Trigger | Regeln: Ereignis → Aktion, einschränkbar auf Protokollart, Anlage oder Abteilung. „Wartung abgeschlossen“ → Freigabeberechtigte benachrichtigen. „Protokoll freigegeben“ → an die Empfänger der Regel senden. |

### Stand und Fassungen

- **Entwurf:** kann neu erzeugt (Daten neu gelesen) und gelöscht werden.
- **Freigegeben:** Das PDF wird gespeichert und nie mehr verändert. Muss etwas berichtigt werden, entsteht eine
  neue Fassung als Entwurf; die alte bleibt und trägt den Vermerk „ersetzt durch …“.
- **Versendet:** freigegeben und mindestens einmal verschickt.
- **Verschickt werden nur freigegebene Protokolle**, auch durch Trigger und Zeitplan. „Bei Abschluss sofort
  versenden“ gibt es damit nicht.

### Wer darf freigeben

Freigeben dürfen Admins, Manager, Meister und Verantwortliche (Anwender, 15.12.2026):

- **Über die Rolle** (`protocols.release`, mit Abteilungsebene): Admin, Manager, „Anlagenverantwortliche/r“
  und eine Rolle „Meister“, falls es sie gibt. Mitgeliefert ist keine Rolle „Meister“; wo sie fehlt, wird das
  Recht in der gewünschten Rolle angehakt.
- **Als verantwortliche Person**, auch ohne das Recht: beim Wartungsprotokoll, wer im Auftrag oder Plan als
  verantwortlich eingetragen ist; beim Zeitprotokoll die direkte Vorgesetzte bzw. der direkte Vorgesetzte und
  die Abteilungsleitung der Person; beim Wochenbericht die Abteilungsleitung des Bereichs.

Sie dürfen **auch die eigene Arbeit** freigeben. Damit das nachvollziehbar bleibt, steht dann auf dem
Protokoll „selbst freigegeben“ (eigene Arbeit: siehe Festlegungen unten; beim Zeitprotokoll die eigenen Zeiten;
beim Wochenbericht und bei der Vorgangsplanung das selbst erstellte Protokoll).

### Die fünf Arten

**Wartung:** Inhalt wie heute. Bei eingeschalteter Automatik (Vorgabe: ein) entsteht beim Abschluss wie bisher
das PDF am Auftrag und an der Anlage, jetzt zugleich als Protokoll-Entwurf. Mit der Freigabe ersetzt das
freigegebene PDF diese beiden Anhänge. Die heutige Benachrichtigung bleibt. Bestehende alte Protokolle bleiben
als Anhänge; sie werden nicht zu Einträgen.

**Zeit:** Kopf, Zeitraum, je Person die Buchungen (Datum, Beginn, Ende, Dauer, Art, Vorgang, Anlage), Summen
je Tag und Person, Unterschriftszeile. Unbestätigte Buchungen stehen gekennzeichnet darin und zählen wie in
der Liste nicht in die Summen. Läuft noch eine Buchung im Zeitraum, ist die Freigabe gesperrt. Ein
Zeitprotokoll zeigt nur Zeiten, die die erstellende Person sehen darf; bei Zeitplan-Regeln die Person, die die
Regel angelegt hat (verliert sie das Recht oder wird sie deaktiviert, ruht die Regel und sagt das).

**Wochenbericht Vorgänge:** eine Kalenderwoche (Montag bis Sonntag) für eine Abteilung, eine Anlage mit
Unteranlagen oder das ganze Unternehmen (nur mit Recht überall). Vorgangsarten: Störungen, Tickets, Aufgaben,
Wartung, Rüstzeiten und Stillstände, einzeln abwählbar. Inhalt: Kennzahlen (neu, erledigt, am Wochenende noch
offen, überfällig, Stillstandsdauer), Listen je Vorgangsart nach Anlage geordnet (Nummer, Titel, Stand,
zuständig), Anlagen mit den meisten Störungen. Er enthält nur Vorgänge, die die erstellende Person sehen darf
(bei Zeitplan-Regeln wie beim Zeitprotokoll die Person, die die Regel angelegt hat). Über den Zeitplan
entsteht er montags für die Vorwoche.

**Vorgangsplanung (Blick nach vorn, Anwender 15.12.2026):** die vierte Art. Zeitraum in der Zukunft
(nächste Woche, nächste zwei Wochen, nächster Monat oder frei), Bereich wie beim Wochenbericht. Inhalt: was in
dem Zeitraum ansteht – Wartungsaufträge und geplante Termine aus dem Jahresplan, Aufgaben, Tickets und
Störungen mit Termin, fällige Prüfpflichten – je Tag, mit Anlage, zuständiger Person und geschätzter Dauer;
dazu je Person die verplanten Stunden, was noch **niemandem zugewiesen** ist und was bereits **überfällig** ist
und mitzuplanen wäre. Über den Zeitplan z. B. donnerstags für die nächste Woche. Sichtbarkeit und Freigabe wie
beim Wochenbericht. Das Protokoll ist der Stand beim Erstellen; spätere Verschiebungen ändern ein
freigegebenes nicht.

**Projektprotokoll mit Meilensteinfestsetzung (Anwender 15.12.2026):** die fünfte Art. Das PDH hat heute
**keine Meilensteine**; sie kommen mit diesem Paket ans Projekt:

- **Meilenstein:** Titel, Termin, verantwortliche Person, Beschreibung, Reihenfolge, Stand offen/erreicht
  (mit Datum). Pflege auf der Projektseite (Recht wie das Bearbeiten des Projekts).
- **Festsetzen:** Mit der Freigabe eines Projektprotokolls werden die dann gültigen Termine als
  **festgesetzter Termin** an den Meilensteinen gespeichert. Spätere Verschiebungen ändern nur den aktuellen
  Termin; das nächste Protokoll zeigt je Meilenstein festgesetzt, aktuell und die Abweichung in Tagen, dazu
  den Grund der Verschiebung (beim Verschieben eines festgesetzten Termins Pflicht).
- **Inhalt des Protokolls:** Projektkopf (Ziel, Leitung, Zeitraum, Stand), Meilensteine, erledigte und offene
  Aufgaben und Vorgänge des Projekts, Zeiten als Summe, Teilnehmende und Beschlüsse als freie Abschnitte.
- **Freigeben:** wie oben; verantwortliche Person ist die Projektleitung.

### Sichtbarkeit und Rechte

Neu: `protocols.view`, `protocols.create`, `protocols.release`, `protocols.send`, `protocols.admin`
(löschen, Automatik, Zeitplan, Trigger). Mit Abteilungsebene: Wartung nach der Anlage, Zeit nach den
Abteilungen der enthaltenen Personen (nötig in allen). Vergabe bei der Einführung: ansehen und erstellen an
Rollen mit `maintenance.edit`; freigeben und senden an Admin und Manager; `protocols.admin` an Admin.
Zusätzlich gelten die heutigen Sichtregeln: Wartung nur, wer den Auftrag sehen darf; Zeit nur, wer die Zeiten
in der Zeiterfassung sehen darf. Die eigenen Zeiten sieht jede Person mit `protocols.view`.

### Vorlage als Daten

Eine Vorlage besteht aus Seiten mit **Elementen** (Position, Größe, Format) samt gemeinsamem Kopf und Fuß:
Text, Datenfeld, Tabelle (Quelle, wählbare Spalten), Kennzahl, Bild, Fotos, Linie, Kasten, Unterschrift. Je
Art eine mitgelieferte Vorlage (Wartung, Zeit, Wochenbericht, Vorgangsplanung, Projekt); die für die Wartung sieht aus wie heute. Am freigegebenen Protokoll hängt das fertige
PDF, spätere Änderungen an der Vorlage wirken nicht zurück.

## Festlegungen nach dem Gegenlesen

**Wer erzeugt was.** „Automatik“ gilt nur für die Wartung (Entwurf beim Abschluss); Zeitprotokoll und
Wochenbericht erzeugt nur der Zeitplan oder die Hand. Die Standardempfänger sind beim Senden vorausgewählt.
Von selbst verschickt wird nur über die Trigger-Regel „Protokoll freigegeben“.

**Sichtbarkeit Zeitprotokoll.** Öffnen, drucken und senden nur, wenn man alle darin enthaltenen Zeiten auch
in der Zeiterfassung sehen dürfte; die eigenen Zeiten im eigenen Protokoll immer. Konnte die erstellende
Person nicht alle Zeiten des Zeitraums sehen, steht „Auszug“ auf dem Protokoll.

**Abteilung bei Zeiten.** Es gilt die Regel der Zeiterfassung: die Abteilung der Anlage der Buchung, ohne
Anlage die der Person. Das gilt für die Auswahl „Abteilung“ und für die Rechte.

**Eigene Arbeit bei der Wartung.** Wer den Auftrag abgeschlossen, darauf Zeit gebucht, Checklistenpunkte
abgehakt oder Maßnahmen geschrieben hat. Wer abgeschlossen hat, wird künftig am Auftrag gespeichert. Auch
früher abgeschlossene Aufträge sind wählbar; lässt sich dort niemand feststellen, steht „Ausführende Person
nicht erfasst“ auf dem Protokoll. Am Leitstand und Terminal zählt die Person mit Karte, nicht der
Systembenutzer.

**Zurückgeholt und erneut abgeschlossen.** Es entsteht eine neue Fassung desselben Protokolls (gleiche
Nummer) als Entwurf. Das freigegebene PDF bleibt am Auftrag und an der Anlage, bis die neue Fassung
freigegeben ist.

**Labor.** Das vorhandene Prüfprotokoll des Labors bleibt, wie es ist, und erscheint noch nicht in der Liste.

## Stufe 2: Formular-Designer

Beginnt, sobald der Etiketten-Designer auf `main` ist, und übernimmt dessen Werkbank (Vorlagenliste mit
Kopieren, Umbenennen, Standard; Felder mit Haken; Vorschau). Die Bedienung ist an PowerPoint angelehnt:

Der Designer öffnet sich **im Mittelfeld** des PDH-Rahmens (Bereichsleiste, Kopfzeile und Fußzeile bleiben;
kein eigenes Fenster, kein Vollbild als Zwang). Alle seine Knöpfe stehen im **Menüband des PDH**, als Reiter
„Start“, „Einfügen“, „Entwurf“, „Anordnen“, „Ansicht“; eine eigene Werkzeugleiste im Mittelfeld gibt es
nicht. Im klassischen Rahmen stehen dieselben Knöpfe als Leiste über der Seite. Auch ein in der Liste
ausgewähltes Protokoll erscheint als Vorschau im Mittelfeld.

```
| Menüband: Start | Einfügen | Entwurf | Anordnen | Ansicht          |
| Seiten   |                                        | Format        |
| [1]      |          Seite A4, wie gedruckt        | Position,     |
| [2]      |   Elemente anklicken, ziehen, an den   | Größe, Schrift|
| [+]      |   Griffen in der Größe ändern          | Farbe, Rahmen |
```

- **Links** die Seiten als Miniaturen (hinzufügen, verdoppeln, Reihenfolge ziehen), **Mitte** die Seite in
  Druckgröße mit Zoom, **rechts** die Eigenschaften des gewählten Elements.
- **Einfügen:** Textfeld, Feld aus den Daten, Tabelle, Bild/Logo, Linie und Kasten, Kennzahl, Unterschrift,
  Seitenzahl, Datum.
- **Anordnen:** ausrichten und verteilen, an Hilfslinien einrasten, nach vorn/hinten, gruppieren; Rückgängig
  und Wiederholen; Kopieren und Einfügen; Pfeiltasten; Bedienung mit Maus und Finger.
- **Entwurf:** fertige Seitenlayouts („Titel und Tabelle“, „Kennzahlen und Liste“), Schrift und Akzentfarbe.
- **Folienmaster-Entsprechung:** Kopf und Fuß werden einmal gestaltet und stehen auf jeder Seite.

Ein Unterschied zu PowerPoint ist nötig: Tabellen haben beliebig viele Zeilen. Eine Tabelle wächst beim Druck
nach unten, schiebt die Elemente darunter weiter und läuft auf Folgeseiten mit wiederholter Kopfzeile. Der
Designer zeigt sie mit Beispielzeilen und kennzeichnet, dass sie wachsen kann.

Die mitgelieferten Vorlagen sind nicht änderbar, nur kopierbar. Recht: `protocols.admin`.

## Regeln

Beide Rahmen, Fiori und Fluent hell und dunkel, 320 bis 1366 px; Handbuchkapitel, Änderungsprotokoll,
Übersetzungen; jede neue Seite im Seitenaufbau-Register; Migrationen ab 330 (beim Merge prüfen). Zeitplan und
Trigger laufen nicht am Spiegel und nicht in der Wartung; eine fehlgeschlagene Regel steht mit Grund in der
Regelliste und versucht es beim nächsten Lauf erneut, ohne ein Protokoll doppelt anzulegen oder doppelt zu
versenden.

**Hinweis Betrieb:** Zeitprotokolle sind personenbezogene Auswertungen. Vor dem Einschalten von Zeitplan-Regeln
kann eine Abstimmung mit dem Betriebsrat nötig sein.

## Dem Bauenden überlassen

Tabellenaufbau, Aufteilung der Dateien, Nummernkreis (Vorschlag `WP-2027-0001`, `ZP-2027-0001`), Gestaltung der
Dialoge, Mail-Text, Mail mit Anhang über die vorhandenen Versandwege.

## Reihenfolge der Lieferung

1. Reiter, Protokoll-Eintrag, Freigeben, Senden, Automatik, Zeitplan, Trigger mit **Wartungs- und Zeitprotokoll**.
   Die Vorlagen liegen von Anfang an als Daten vor (Elemente), damit Stufe 2 sie bearbeiten kann.
2. **Wochenbericht** und **Vorgangsplanung**.
3. **Meilensteine** und **Projektprotokoll**.
4. **Designer** nach PowerPoint-Vorbild (erst wenn der Etiketten-Designer auf main ist).

Jede Stufe wird für sich geprüft, zusammengeführt und auf den Testverbund gebracht.
