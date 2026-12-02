# Archivierte Vorgänge an der Anlage, Zurückholen, automatisches Archivieren (Entwurf, 02.12.2026)

Version **0.82.102** (nach 0.82.101 Abgleich, vor 0.82.103 Umbuchen/Inventur). Bestand:
`docs/superpowers/notes/2026-12-02-archiv-bestand.md`. Wunsch: AGENTS.md Punkt 45.

## Anlass (Anwender)

„Archivierte Vorgänge sollen weiterhin im Anlagenstamm sichtbar sein, nun eben nicht bearbeitbar;
Admins und Manager können den Status ändern, um sie aus dem Archiv zurückzuholen und nachträglich zu
bearbeiten.“ – „Eine automatische Archivierung der Vorgänge soll nach Beendigung des Vorgangs je
Vorgangsart einstellbar sein, als Standard 10 Tage.“ – „Die Zeit und der erste Kommentar sollen im
Anlagenstamm und in der Zeiterfassung zur Auswertung bleiben; archiviert heißt beendet und hat den Status
schreibgeschützt.“

## Entscheidungen des Anwenders (02.12.2026)

1. **Drei Zustände (Variante A):** *offen* – *erledigt* (abgeschlossen, noch bearbeitbar zum Nachtragen) –
   *archiviert* (beendet, schreibgeschützt).
2. **Archiv nimmt nichts aus Auswertungen:** archivierte Vorgänge, Rüstzeiten und Stillstände zählen weiter
   in Anlagenstamm, Rüstzeit- und Stillstandsauswertung, Kennzahlen und Zeiterfassung.
3. **Alle Arten archivieren automatisch:** Störungen, Tickets, Aufgaben, Wartungsaufträge, Rüstzeiten
   (auch Ordnung & Sauberkeit) und Stillstände.
4. **Tage je Art** unter „Regeln & Einstellungen“, Vorgabe **10**, **0 = nie**; ändern darf, wer heute die
   Regeln der Art einstellt (Vorgangsarten: `system.manage_roles` wie die Termin-Vorgabe; Wartung:
   `maintenance.admin`; Rüstzeiten: `setup.admin`; Stillstände: `downtime.admin`).
5. **Lauf** einmal täglich, nur am aktiven Server, nicht in der Wartung.
6. **Bestand:** Was beim Update schon archiviert ist, bleibt archiviert.
7. **Sichtbar** auf der Anlagenseite (neuer Reiter „Vorgänge“, offen, erledigt und archiviert, filterbar) und
   im Vorgangsbaum (Ansicht „Archiv“ zeigt Archiviertes unter seiner Anlage), dort nur lesend.
8. **Zurückholen:** je Art ein neues Recht mit Abteilungsebene, per Migration an Admin und Manager; der
   Bereichsadministrator der Art darf es ohnehin. Taste im Menüband des archivierten Vorgangs → Status
   (nur offene Status der Art) und Grund (Pflicht) → beides im Verlauf → Vorgang wieder offen und
   bearbeitbar. Bei Wartung bleibt ein schon angelegter Folgetermin unverändert.
9. **„Archivieren“ von Hand** (heutige Taste) archiviert weiter sofort.
10. **Zwei Wege beim Zurückholen:** „Erledigt lassen, nur nachbearbeiten“ (Status und Abschlusszeit
    bleiben, nur der Schreibschutz fällt) und „Wieder öffnen“ (offener Status der Art). Wird ein wieder
    geöffneter Wartungsauftrag erneut abgeschlossen, rechnet die Folgeplanung nicht neu.
11. **Frist nach dem Zurückholen** zählt ab dem Zurückholen neu, mit voller Tagezahl.
12. **Material-Rückgabe** ins Lager bleibt bis 90 Tage nach dem Abschluss auch an archivierten Vorgängen
    erlaubt (Lagerbuchung, keine Änderung am Vorgang).
13. **Zeitbuchungen** an archivierten Vorgängen darf korrigieren, wer heute fremde Zeiten bearbeiten darf,
    mit Pflicht-Grund im Verlauf; kein neues Recht.

## Ziele, Nicht-Ziele, Anti-Ziele

- Ziel: Nachtragsfrist nach dem Abschluss, danach verlässlicher Schreibschutz; Archiv an der Anlage sichtbar.
- Nicht-Ziel: Löschen archivierter Vorgänge; eigene Archiv-Datenbank; Änderung der Löschrechte.
- Anti-Ziele: Ein archivierter Vorgang fällt aus einer Auswertung, Zeitsumme oder Anlagen-Historie heraus;
  ein archivierter Vorgang lässt sich auf irgendeinem Weg (Formular, Menüband, Board, Terminal, App,
  Schnittstelle, Abgleich, Copilot/MCP) ohne Zurückholen ändern; ein Update sperrt Nutzer aus.

## Bauweg (Approaches)

- **Gewählt: Tageslauf setzt `archived_at`, Schreibschutz hängt an `archived_at`.** Abschlusswege setzen
  nur noch den Abschluss; der Lauf archiviert nach Ablauf der Tage; Bearbeiten prüft `archived_at`;
  Zurückholen leert es.
- Verworfen: Archiv nur errechnet (Abschluss + Tage, ohne Lauf) – eine geänderte Tagezahl würde rückwirkend
  sperren/entsperren, über 100 Abfragen bräuchten die Rechnung.
- Verworfen: Sofort-Archiv behalten plus Nachtragsfrist als zweites Merkmal – zwei Bedeutungen von
  „archiviert“, widerspricht Entscheidung 1.

## Bau im Einzelnen (Vorgaben für den Plan)

### Zustände je Art
| Art | erledigt (Abschluss) | Zeitpunkt für die Frist | archiviert |
|---|---|---|---|
| Störung, Ticket, Aufgabe | Status `resolved`/`closed` | `resolved_at` | `archived_at` gesetzt |
| Wartungsauftrag | Status `done`/`skipped` | `completed_at` (bzw. Zeitpunkt des Überspringens) | `archived_at` |
| Rüstzeit, Ordnung & Sauberkeit | Status `done`/`fault` (Ende gesetzt) | `ended_at` | `archived_at` |
| Stillstand | Ende gesetzt | `ended_at` | `archived_at` |

### Abschluss ohne Sofort-Archiv
Alle Abschlusswege von Störung, Ticket und Aufgabe setzen `archived_at` nicht mehr (Fundstellen im Bestand).
Ausnahmen, die weiter sofort archivieren: Taste „Archivieren“ (Entscheidung 9) und Aufgabe „Verwerfen“.
Der Abgleich (`archiveTx`, „Beendet am“, Rückwirkend) setzt `archived_at` ebenfalls nicht mehr sofort;
rückwirkend angelegte, längst erledigte Zeilen werden beim nächsten Tageslauf archiviert, wenn ihr
Abschluss älter als die Frist ist. Der Auslöser `pdh_reopen_unarchive` bleibt (Wechsel auf offen leert
beides).

### Tageslauf
Ein Lauf je Tag (Muster `StartKVPScheduler`, Block `if !mirrorOn`, `maintSkip`) setzt je Art
`archived_at = now(), archived_by = <Systembenutzer>` für erledigte Einträge, deren Fristzeitpunkt älter
als die eingestellten Tage ist (Fristzeitpunkt = späterer Wert aus Abschluss und letztem Zurückholen,
Entscheidung 11); Tage 0 = Art auslassen. Still (keine Änderungshinweise), ein
Verlaufseintrag je Vorgang „Automatisch archiviert“. Neue Einstellungen in `app_settings`
`archive_days_<art>` (Vorgabe 10).

### Schreibschutz
Ein archivierter Eintrag ist schreibgeschützt auf allen Wegen: Detailseiten (Bearbeiten-Reiter, Felder,
Maßnahmen, Kommentare, Anhänge, Material, Zeiten, Zuweisen, Kategorien, Feldwerte), Menüband (graue Tasten
mit Grund „Archiviert – zuerst aus dem Archiv zurückholen“), Board, Terminal, App, `/api/v1`, Abgleich
(eingehende Änderungen an archivierten Vorgängen werden nicht übernommen, Vermerk), Copilot/MCP. Lesen
bleibt erlaubt. Prüfung zentral (eine Hilfsfunktion je Datensatz), nicht verstreut.

### Auswertungen zählen weiter
Alle Abfragen, die heute mit `archived_at IS NULL` *Erledigtes* zählen (Rüstzeit- und Stillstandsauswertung,
Terminal-Folien, Kennzahlen, Zeitsummen, Anlagen-Historie, Rüstzeiten in der Historie), zählen künftig nach
Status/Zeitraum ohne Archiv-Filter. Abfragen für *offene* Arbeit (Listen offen, Board, Leitstand offene,
„Meine Arbeit“, laufende Rüstzeit/Stillstand) bleiben, wie sie sind (ein offener Eintrag ist nie
archiviert). Die Zeiterfassung zeigt Buchungen archivierter Vorgänge weiter und rechnet sie mit;
Bearbeiten solcher Buchungen bleibt für Berechtigte der Zeiterfassung möglich, mit Pflicht-Grund im Verlauf
(Entscheidung 13). Ausnahme vom Schreibschutz außerdem: Material-Rückgabe bis 90 Tage (Entscheidung 12).

### Listen und Baum
- Vorgangsliste: Filter „Erledigt“ (erledigt, nicht archiviert) zusätzlich zu „Archiv“; „Archiv“ zeigt nur
  noch archivierte.
- Baum: Ansicht „Archiv“ zeigt archivierte Vorgänge unter ihrer Anlage (statt der offenen).
- Anlagenseite: neuer Reiter „Vorgänge“ (Schlüssel z. B. `records`, nicht `work`) mit allen Vorgängen der
  Anlage samt Unteranlagen, Filter Art, Zustand (offen/erledigt/archiviert), Zeitraum, Suche; Sicht nach
  Abteilungsrecht wie die Anlagen-Historie.

### Zurückholen
- Neue Rechte (Migration, Kategorie der Art): `faults.reopen`, `tickets.reopen`, `tasks.reopen`,
  `maintenance.reopen`, `setup.reopen`, `downtime.reopen` – an Rollen admin und manager; Prüfung mit
  `hasPermRec` am Datensatz; Bereichsadministrator der Art darf immer.
- Ablauf: Taste „Aus dem Archiv zurückholen“ → Fenster mit Weg (Entscheidung 10): „Erledigt lassen, nur
  nachbearbeiten“ (Status und Abschlusszeit bleiben) oder „Wieder öffnen“ mit offenem Status der Art
  (Rüstzeit/Stillstand: „läuft wieder“ nur ohne laufenden Eintrag gleicher Art an der Anlage) – und Grund
  (Pflicht, bis 1000 Zeichen) → `archived_at` leer, Zeitpunkt des Zurückholens gespeichert, ggf. Status
  gesetzt, Verlauf „Aus dem Archiv zurückgeholt: <Grund>“ mit altem und neuem Status.
- „Nachbearbeiten“ darf den Auslöser `pdh_reopen_unarchive` nicht auslösen (Status bleibt erledigt).
- Die Frist zählt ab dem Zurückholen neu (Entscheidung 11).
- Wartung: erneuter Abschluss eines wieder geöffneten Auftrags ruft die Folgeplanung (`ScheduleNext`) nicht auf.
- Zurückholen nur am aktiven Server (Spiegel sperrt ohnehin), nicht in der Wartung.

## Rechte, Daten, Tests

- Migration 248: Rechte (6), `app_settings`-Vorgaben, Spalte `unarchived_at timestamptz` an tickets, faults,
  tasks, maintenance_tasks, setup_times, downtimes (Zeitpunkt des letzten Zurückholens), Kennzeichen für
  „wieder geöffnet“ an maintenance_tasks (kein `ScheduleNext` beim erneuten Abschluss; Form dem Bauenden
  überlassen); `downtimes.archived_by` ergänzen.
- Tests: Abschluss setzt kein Archiv; Lauf archiviert nach Frist je Art, 0 = nie, still; Schreibschutz auf
  allen Wegen (je Weg ein Test); Auswertungen zählen Archiviertes; Zurückholen mit Recht in der Abteilung,
  ohne Recht 403; Status nur offene; Grund Pflicht; Verlauf; Spiegel/Wartung.
- Handbuch (Kapitel Vorgänge, Anlagen, Rüstzeiten, Stillstände, Administration), CHANGELOG (`### Geändert`:
  Erledigt wird erst nach X Tagen archiviert), Übersetzungen.

## Dem Bauenden überlassen

Name und Ort der zentralen Schreibschutz-Prüfung; genaue Texte; Aufteilung in Teilschritte; Gestaltung des Zurückholen-Fensters nach den Bausteinen der neuen
Oberfläche (beide Rahmen).

## Festlegungen ohne Rückfrage (Entwurfsprüfung, 02.12.2026)

- Das Recht „fremde Zeiten bearbeiten“ ist das heute in der Zeiterfassung dafür genutzte (im Plan am Code
  bestimmen); kein neues Recht.
- Der Grund beim Korrigieren von Zeitbuchungen und beim Zurückholen steht im Verlauf des Vorgangs
  (`record_history.message`).
