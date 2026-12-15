# Entwurf: Protokollierung und Formular-Designer (15.12.2026)

Stand: zur Bestätigung. Bestätigt am 15.12.2026 sind: Weg C **und** A, zuerst Wartungs- und Zeitprotokoll, ein
fester Menüband-Reiter „Protokollierung“ mit den genannten Knöpfen, und: die eigene Arbeit darf niemand selbst
freigeben.

## Zweck

Protokolle sollen im PDH an einer Stelle entstehen, geprüft, freigegeben, gedruckt und verschickt werden – von
Hand oder von selbst. Heute gibt es nur das Wartungsprotokoll: Es entsteht beim Abschluss als PDF, hängt am
Auftrag und an der Anlage, ohne Freigabe und ohne Liste. Für Zeiten gibt es nur die Liste mit CSV-Export.

## Ziele

- Ein Protokoll ist ein eigener Eintrag mit Nummer, Art und Stand: **Entwurf → Freigegeben → Versendet**.
- Zwei Arten: Wartungsprotokoll (ein Auftrag) und Zeitprotokoll (Zeitraum mit Person, Gruppe oder Abteilung).
- Reiter „Protokollierung“: Erstellen, Auswählen, Drucken, Freigeben, Senden, Automatik, Zeitplan, Trigger.
- Das Aussehen liegt als Vorlage (Daten) vor, nicht fest im Programm; Stufe 2 bearbeitet genau diese Vorlagen.

## Nicht-Ziele

- Keine weiteren Protokollarten (Labor, Inventur, Störung) in diesem Paket.
- Keine gezeichnete oder qualifizierte elektronische Unterschrift; freigegeben heißt Name, Datum, Uhrzeit.
- Kein freies Zeichnen an beliebiger Stelle wie beim Etikett.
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
| Erstellen | Art wählen. Wartung: abgeschlossenen Auftrag. Zeit: Zeitraum und Person, Gruppe oder Abteilung. Ergibt einen Entwurf. |
| Auswählen | Liste aller sichtbaren Protokolle mit Filtern (Art, Stand, Zeitraum, Anlage, Person); Mehrfachauswahl. |
| Drucken | PDF; ein Entwurf trägt quer „Entwurf“. |
| Freigeben | Name und Datum auf das PDF, danach unveränderlich. |
| Senden | PDF als Mail-Anhang an gewählte Benutzer oder Adressen; wer, wann, an wen bleibt am Protokoll stehen. |
| Automatik | Je Art: ein- oder ausschalten, was von selbst entsteht; Standardempfänger. |
| Zeitplan | Regeln: täglich, wöchentlich oder monatlich zu einer Uhrzeit; Zeitraum ist der Vortag, die Vorwoche oder der Vormonat. |
| Trigger | Regeln: Ereignis → Aktion. Ereignisse: „Wartung abgeschlossen“, „Protokoll freigegeben“. Aktionen: erzeugen, senden. |

### Stand und Fassungen

- **Entwurf:** kann neu erzeugt (Daten neu gelesen) und gelöscht werden.
- **Freigegeben:** Das PDF wird gespeichert und nie mehr verändert. Muss etwas berichtigt werden, entsteht eine
  neue Fassung als Entwurf; die alte bleibt und trägt den Vermerk „ersetzt durch …“.
- **Versendet:** freigegeben und mindestens einmal verschickt.
- **Verschickt werden nur freigegebene Protokolle**, auch durch Trigger und Zeitplan. „Bei Abschluss sofort
  versenden“ gibt es damit nicht.

### Wer darf freigeben

Mit `protocols.release`, aber **nie die eigene Arbeit**: beim Wartungsprotokoll nicht, wer den Auftrag
abgeschlossen hat oder als Beteiligte(r) eingetragen ist; beim Zeitprotokoll nicht, wessen Zeiten darin stehen.
Das gilt auch für Administratoren. Wer ein Protokoll nur erstellt hat, darf es freigeben.

### Die beiden Arten

**Wartung:** Inhalt wie heute. Bei eingeschalteter Automatik (Vorgabe: ein) entsteht beim Abschluss wie bisher
das PDF am Auftrag und an der Anlage, jetzt zugleich als Protokoll-Entwurf. Mit der Freigabe ersetzt das
freigegebene PDF diese beiden Anhänge. Die heutige Benachrichtigung bleibt. Bestehende alte Protokolle bleiben
als Anhänge; sie werden nicht zu Einträgen.

**Zeit:** Kopf, Zeitraum, je Person die Buchungen (Datum, Beginn, Ende, Dauer, Art, Vorgang, Anlage), Summen
je Tag und Person, Unterschriftszeile. Unbestätigte Buchungen stehen gekennzeichnet darin und zählen wie in
der Liste nicht in die Summen. Läuft noch eine Buchung im Zeitraum, ist die Freigabe gesperrt. Ein
Zeitprotokoll zeigt nur Zeiten, die die erstellende Person sehen darf; bei Zeitplan-Regeln die Person, die die
Regel angelegt hat (verliert sie das Recht oder wird sie deaktiviert, ruht die Regel und sagt das).

### Sichtbarkeit und Rechte

Neu: `protocols.view`, `protocols.create`, `protocols.release`, `protocols.send`, `protocols.admin`
(löschen, Automatik, Zeitplan, Trigger). Mit Abteilungsebene: Wartung nach der Anlage, Zeit nach den
Abteilungen der enthaltenen Personen (nötig in allen). Vergabe bei der Einführung: ansehen und erstellen an
Rollen mit `maintenance.edit`; freigeben und senden an Admin und Manager; `protocols.admin` an Admin.
Zusätzlich gelten die heutigen Sichtregeln: Wartung nur, wer den Auftrag sehen darf; Zeit nur, wer die Zeiten
in der Zeiterfassung sehen darf. Die eigenen Zeiten sieht jede Person mit `protocols.view`.

### Vorlage als Daten

Eine Vorlage ist eine geordnete Liste von **Blöcken**: Kopf (Logo, Firmenstammdaten, Titel), Eckdaten
(wählbare Felder), Tabelle (Quelle, wählbare Spalten), Summen, Text, Fotos, Unterschrift, Fuß. Je Art eine
mitgelieferte Vorlage, die für die Wartung aussieht wie heute. Am freigegebenen Protokoll hängt das fertige
PDF, spätere Änderungen an der Vorlage wirken nicht zurück.

## Stufe 2: Formular-Designer

Beginnt, sobald der Etiketten-Designer auf `main` ist, und übernimmt dessen Werkbank (Vorlagenliste mit
Kopieren, Umbenennen, Standard; Felder mit Haken; Vorschau). Bearbeitet werden die Blöcke: Reihenfolge per
Ziehen (auch mit dem Finger), Blöcke ein- und ausblenden, Felder und Spalten wählen, eigene Texte,
Überschriften, Unterschriftszeilen. Seitenumbruch, Kopf und Fuß auf jeder Seite macht das Programm. Die
mitgelieferte Vorlage ist nicht änderbar, nur kopierbar. Recht: `protocols.admin`.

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
