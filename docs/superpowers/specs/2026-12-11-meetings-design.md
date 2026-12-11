# Entwurf: Bereich „Meetings“ (Besprechungsplaner mit Protokoll)

Stand 11.12.2026. Noch nicht freigegeben. Gebaut wird erst nach der Bestätigung.

## 1. Ziel

Besprechungen im PDH planen, vorbereiten und protokollieren. Aus dem Protokoll
entstehen Aufgaben und Tickets, die wie üblich abgearbeitet werden. Das nächste
Treffen derselben Reihe zeigt, was daraus geworden ist. Am Ende steht ein PDF.

## 2. Was es schon gibt

- Aufgaben, Tickets, Projekte (ohne Meilensteine), Managementsysteme mit
  gelenkten Dokumenten (QM, UM, AS, EM, IS), Kalender, Microsoft-Anbindung,
  PDF-Erzeugung, Ziehen und Ablegen für Dateien.
- Es gibt noch keine Meilensteine, keinen Notizblock und kein Protokoll.

## 3. Wege

| Weg | Dafür | Dagegen |
|---|---|---|
| **A. Eigenes Modul mit eigenen Tabellen** (Empfehlung) | eigene, strenge Sichtregel; Verlauf je Reihe sauber | mehr Neubau |
| B. In „Projekte“ einbauen | weniger Neubau | Besprechungen ohne Projekt passen nicht; Rechte vermischen sich |
| C. Protokolle als Dokumente der Managementsysteme | Versionen und Freigabe vorhanden | keine Teilnehmer, Punkte, Aufgaben, Reihen |

## 4. Aufbau

- **Reihe** (z. B. „Wöchentliche Instandhaltungsrunde“): Titel, Rhythmus, Ort,
  Verantwortlicher, Mitglieder, Zuordnung zu Projekt oder Managementsystem.
- **Termin**: Datum, Uhrzeit, Teilnehmer (anwesend, entschuldigt, fehlt),
  Tagesordnung, Status Geplant → Läuft → Beendet.
- **Punkt**: Art (Information, Beschluss, Maßnahme), Text, zuständig, fällig.
  Eine Maßnahme wird mit einem Klick zur Aufgabe oder zum Ticket.
- **Fortlaufend**: Ein neuer Termin zeigt die offenen Punkte der vorigen mit dem
  heutigen Stand der verknüpften Aufgabe oder des Tickets. Erledigtes erscheint
  einmal als erledigt und danach nicht mehr.

## 5. Wer darf was

| Person | Inhalte sehen | Bearbeiten |
|---|---|---|
| Ersteller | alles | alles, solange nicht entzogen |
| Verantwortlicher | alles | alles; lädt Mitglieder ein; kann dem Ersteller die Rechte entziehen |
| Mitglied | alles | nur die ihm zugewiesenen Punkte und eigene Vorbereitung |
| Meeting-Administrator | **keine Inhalte** | Titel, Termine, Verantwortlichen wechseln, Reihe archivieren oder löschen |

Neue Rechte: `meetings.use` (Besprechungen anlegen und teilnehmen),
`meetings.admin` (Verwaltung ohne Inhalte). Die Sicht auf Inhalte hängt nie an
einer Rolle, nur an Ersteller, Verantwortlichem und Mitgliedern.

Daraus folgt:

- Der Administrator kann sich weder als Mitglied noch als Verantwortlichen
  eintragen. Wechselt er den Verantwortlichen, steht das im Verlauf und die
  Mitglieder werden benachrichtigt.
- Suche, Strg+K, KI-Zugang, Copilot, Benachrichtigungen und Anhänge halten
  dieselbe Regel. Anhänge von Besprechungen gibt es nur nach dieser Prüfung.
- Wer den Server oder die Datenbank verwaltet, kann Daten technisch lesen. Das
  kann eine Anwendung nicht verhindern.
- Aufgaben und Tickets folgen ihren üblichen Rechten. Was in deren Titel und
  Beschreibung steht, sehen also auch Personen außerhalb der Besprechung. Vor dem
  Anlegen weist das PDH darauf hin.

## 6. Protokoll und ISO 9001

ISO 9001 schreibt kein Protokoll-Layout vor. Sie verlangt gelenkte
dokumentierte Information (Abschnitt 7.5: Kennzeichnung, Prüfung und Freigabe,
Schutz vor Änderung, Aufbewahrung) und bei der Managementbewertung festgelegte
Inhalte (Abschnitt 9.3). Quelle: DIN EN ISO 9001:2015, Normtext bei DIN Media
(https://www.dinmedia.de), nicht frei verfügbar. Das PDH erfüllt die
Anforderungen an die Lenkung; eine Bestätigung im Audit ersetzt das nicht.

- Protokollnummer, Datum, Ort, Teilnehmer, Verteiler, Tagesordnung, Punkte mit
  Zuständigem und Termin.
- Nach „Beenden“ gibt der Verantwortliche frei. Danach ist der Termin gesperrt;
  Korrekturen ergeben eine neue Fassung mit Änderungsvermerk.
- Das PDF liegt unter **Meetings → Dokumente**, je Reihe, alle Fassungen.
- Vorlage „Managementbewertung“ mit den Eingaben aus 9.3.2 und den Ergebnissen
  aus 9.3.3 als Tagesordnung.

## 7. Termine, Erinnerung, Vorbereitung

- Serientermine (wöchentlich, alle 14 Tage, monatlich, frei).
- Einladung mit Kalenderdatei, damit der Termin auch in Outlook steht.
- Erinnerung als Mitteilung und Mail, Vorlauf einstellbar (Vorgabe 1 Tag),
  dazu eine Erinnerung an offene Maßnahmen vor dem nächsten Termin.
- Vorbereitung: Mitglieder reichen Tagesordnungspunkte, Dokumente, Bilder (auch
  per Ziehen und Ablegen) und Links für den kommenden Termin ein.

## 8. Projekte und Managementsysteme

- Eine Reihe gehört wahlweise zu einem Projekt oder Managementsystem.
- Projekte bekommen **Meilensteine** (neu). Ein Besprechungstermin kann an
  einem Meilenstein hängen; Projektseite und Besprechung verlinken sich.
- **„+“ am Auswahlfeld:** Wer das Recht hat, legt Projekt oder
  Managementsystem sofort an. Sonst wählt man einen Verantwortlichen, und er
  bekommt die Anlage als Aufgabe.

## 9. Notizen und OneNote

- Notizblock im PDH je Reihe und je Projekt, nur für die Berechtigten.
- OneNote zuerst als hinterlegter Link zum Notizbuch. Ein echter Abgleich
  braucht eine Anmeldung jedes Benutzers bei Microsoft und eine zusätzliche
  Freigabe in der Microsoft-Verwaltung; er wäre ein eigenes Paket.

## 10. Pakete

| Paket | Inhalt |
|---|---|
| M1 | Reihen, Termine, Teilnehmer, Punkte, Rechte, Aufgaben und Tickets, Stand des vorigen Termins |
| M2 | Freigabe, Fassungen, PDF, Dokumente, Vorlage Managementbewertung |
| M3 | Serientermine, Einladung, Erinnerung, Vorbereitung |
| M4 | Projekte und Managementsysteme, Meilensteine, „+“ |
| M5 | Notizblock, OneNote-Link |

## 11. Offene Fragen

1. Darf jeder Benutzer eine Besprechungsreihe anlegen? (Vorschlag: ja.)
2. Gäste ohne PDH-Konto: nur als Name im Protokoll und PDF per Mail?
   (Vorschlag: ja.)
3. Wie lange werden Protokolle aufbewahrt? (Vorschlag: nie automatisch löschen.)
