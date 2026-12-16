# Ein Verantwortlicher, mehrere Zuständige – Entwurf

Stand 16.12.2026, Grundlage `origin/main` 0.82.199. Wunsch des Anwenders: Bei
Vorgängen sollen auch die Mitarbeiter auswählbar sein – **ein Verantwortlicher**
und **mehrere Zuständige/Ausführende**. Dies ist ein Entwurf, kein Code. Jede
Frage hat eine Empfehlung; gebaut wird erst nach Bestätigung.

## 1 Bestand je Vorgangsart

Am Code und in den Migrationen geprüft (nur lesend).

| Art (Tabelle) | Verantwortlich | Zuständig | Gruppe | Mehrere Zuständige? |
|---|---|---|---|---|
| Aufgabe (`tasks`) | `responsible_to` (eine) | `task_assignees` (Mig. 062) | `assigned_group_id` | **ja, schon heute** |
| Ticket, Störung (`tickets`, `faults`) | `responsible_to` | `assigned_to` (eine) | `assigned_group_id` | nein |
| Wartungsauftrag (`maintenance_tasks`) | `responsible_to` | `assigned_to` | `assigned_group_id` | nein |
| Wartungsplan, Jahresplan-Termin | `responsible_to` (nur Plan) | `assigned_to` | `assigned_group_id` | nein |
| Projekt (`projects`) | `responsible_to` | `assigned_to` + Mitgliederliste `project_members` (nur Sicht) | `assigned_group_id` | Mitglieder ja, aber ohne Rolle „Ausführender“ |
| IT-Gerät (`it_assets`) | `responsible_to` | `assigned_to` | – | nein |
| Rüstzeit (`setup_times`) | `responsible_to` = Anlagenverantwortlicher (automatisch) | `assigned_to` = Schichtführer (automatisch) | – | nein |
| Stillstand (`downtimes`) | – | – | – | nur `created_by`/`ended_by` |
| KVP | `responsible_to` = Umsetzer, `reviewer_id` = Prüfer | – | – | nein |
| Anlage/Prüfpflichten/Messmittel | `responsible_to` bzw. Standard-Verantwortlicher (Mig. 127/129), keine Ausführenden | – | – | nein |
| Externe (Fremdfirma/Person) | `record_external_parties` (Mig. 065), Rolle `responsible`/`assigned`, **mehrere** | | | ja |

Weitere Fundstellen, die schon „mehrere Personen“ kennen:

- Aufgaben: `task_assignees` mit Schreibweg `tasks.Repository.SetAssignees`;
  wird in 32 Dateien benutzt (Beteiligung, Board „Meine“, Copilot, Kalender).
- Zeit: Im Fertigstellen-Assistenten gibt es **Mitwirkende** (`completion.go`):
  je Person eine eigene Zeitbuchung, im Maßnahmentext „Beteiligt: …“
  (`internal/core/actionnote`). Sie werden nicht am Vorgang gespeichert, nur als
  Zeitbuchungen und Text.
- Beteiligung = `scopeTables` in `internal/web/dept_scope.go` (Ersteller,
  Verantwortlicher, Zuständiger, Gruppe); `recordInvolved` (`perm_gate.go`) und
  `workMoveMine` (`work_move.go`) bauen darauf. Die Sichtregel „Beteiligung
  lockert die Abteilungsgrenze“ hängt an derselben Bedingung.
- Zuweisen: `peopleTable`/Speichern in `handler.go` (um Zeile 2212–2460, schreibt
  `assigned_to` + `responsible_to`, Historie „people“), dazu `group_assign.go`,
  Broker (`broker.go`, „nicht zugewiesen“), Push „Annehmen“ (`push.go`, setzt
  `assigned_to`), Planer/Besetzen (`planner*.go`), Leitstand (`global_dashboard*`),
  Abgleich (`extsync/assign.go`: Kategorie → Gruppe/Person/Verantwortlicher),
  Umwandeln (`recmove`), App (`app_work*`), Terminal, REST `/api/v1`, Copilot/MCP
  (`copilot_data.go`).

Fazit: **Verantwortlich + Zuständig gibt es schon überall außer bei Stillstand
und KVP**; „mehrere Zuständige“ gibt es nur bei Aufgaben. Das Muster
(`task_assignees`) ist erprobt und kann verallgemeinert werden.

## 2 Zielmodell

**Ein Verantwortlicher** bleibt die Spalte `responsible_to` (eine Person). Das
ist der, der dafür geradesteht; er ändert sich selten. **Mehrere Zuständige**
(Ausführende) kommen in eine gemeinsame Tabelle:

```
record_assignees (ref_type, ref_id, user_id, position, created_by, created_at)
  PK (ref_type, ref_id, user_id), Index (user_id, ref_type)
```

Entscheidungen im Modell:

- **Gemeinsame Tabelle statt Spalten je Art** (wie `record_external_parties`):
  eine Schreibstelle, eine Beteiligungsbedingung, ein Auswahl-Baustein.
  `ref_type` wie bei den Verweisen (`ticket`, `fault`, `maintenance_task`,
  `task`, `project`, `it_asset`, `setup_time`, `maintenance_plan`).
  Kein Fremdschlüssel auf den Vorgang möglich; Aufräumen beim Löschen und
  Umwandeln (`recmove`) per Code, wie bei den externen Beteiligten.
- **`assigned_to` bleibt als „Hauptzuständiger“** (= `position` 1) erhalten und
  wird von **einer** Schreibstelle (`internal/core/assignees`, Wächtertest wie
  `TestTimeEntriesSingleWriter`) mit der Tabelle gleichgehalten. Warum: 323
  Treffer in 51 Go-Dateien und 20 Vorlagen lesen `assigned_to` (Listen, Push,
  Planer, Abgleich, App, API). Sie laufen unverändert weiter und zeigen den
  Hauptzuständigen; neue und wichtige Stellen (Beteiligung, „Meine“, Kacheln)
  lesen die Tabelle. So ist jedes Paket einzeln auslieferbar.
- **Aufgaben:** `task_assignees` wird in `record_assignees` überführt (Daten
  übernehmen, `position` nach `created_at`); `task_assignees` bleibt als
  Lese-Sicht für Tests und ältere Abfragen. `tasks.assigned_to` gibt es nicht
  (wurde mit Mig. 062 gelöscht) – es wird als Hauptzuständiger neu angelegt.
- **Gruppe** (`assigned_group_id`) bleibt **eine** Gruppe und wird **nicht** in
  Personen aufgelöst (Mitglieder wechseln; die Gruppe gilt dann automatisch).
  Auswahl: Personen *und* optional eine Gruppe im selben Feld. Die externen
  Beteiligten bleiben, wie sie sind.
- **Übernahme ohne Datenverlust:** Migration legt die Tabelle an und füllt sie
  aus allen `assigned_to` (alle Arten, `position` 1) und `task_assignees`.
  Danach stimmen Spalte und Tabelle überein. `responsible_to` wird nicht
  angefasst. Die Rückwärts-Migration (down) löscht nur die Tabelle.
- **Verantwortlicher Pflicht?** Nein. Heute optional und oft über Kategorie oder
  Anlagenstandard gefüllt (Mig. 129/245); ein Pflichtfeld würde Abgleich, App,
  Terminal und Schnellanlage blockieren. Empfehlung: Hinweis „kein
  Verantwortlicher“ als Filter und Kennzahl, kein Zwang. Verantwortlicher ist
  automatisch auch beteiligt.
- **Wer darf ändern:** wie heute das Zuweisen (Rechte-Regel in `perm_gate.go`,
  `hasPermRec` je Datensatz, Abteilung zählt). Verantwortlichen ändern darf
  dasselbe Recht; Zuständige hinzufügen/entfernen zusätzlich der Verantwortliche
  selbst (Empfehlung, Frage 2). Nur Personen weitergeben, die man sehen/zuweisen
  darf; jede Änderung in die Historie („Zuständige: + Anna, − Bernd“).

## 3 Wirkung auf Rechte und Sicht

- **Beteiligung** (`scopeTables.people`, `recordInvolved`, `workMoveMine`,
  Board „Meine“, Widgets „Meine Aufgaben“, Push-Empfänger, Fertigstellen):
  überall zusätzlich `EXISTS (… record_assignees …)`. Eine gemeinsame
  SQL-Hilfe `assigneeCond(alias, refType)` ersetzt die verstreuten Einzelfälle;
  Wächtertest, dass keine neue Beteiligungsbedingung `assigned_to` allein nutzt.
- **Bearbeiten/Fertigstellen:** ein Zuständiger darf wie heute der eine
  Zugewiesene (Fertigstellen, Status, Material, Zeit). Verantwortlicher ebenso.
  Es werden **keine neuen Rechte** nötig; es gilt die Rechte-Sperre an Anlagen
  im Bau unverändert (`recordInvolvedErr`).
- **Abteilungsgrenze:** „Beteiligung lockert die Abteilungsgrenze“ gilt für alle
  Zuständigen gleich. Neu zu klären: Darf man eine Person einer fremden
  Abteilung als Zuständigen wählen? Empfehlung: ja, mit Hinweis; sie sieht den
  Vorgang dann (wie heute bei Zuweisung).
- **Benachrichtigungen:** jede neu hinzugefügte Person bekommt „zugewiesen“,
  entfernte „nicht mehr zuständig“; Verantwortlicher bei Änderung ebenso.
  Anzahl je Vorgang begrenzen (Empfehlung 10), damit nichts ausufert.
- **Board/Kacheln „Meine“**, Planer/Kalender (Personenzeile), Leitstand:
  ein Vorgang erscheint in der Zeile **jeder** Zuständigen (Planer: Besetzen
  fügt eine Person hinzu statt zu ersetzen; „von Hand besetzt“ bleibt).
  Leitstand zeigt „Anna +2“.
- **Zählungen** („nicht zugewiesen“ im Broker, Arten ohne Zuständigen): gelten
  weiter, wenn weder Hauptzuständiger noch Gruppe vorhanden.

## 4 Oberfläche

- **Ein Baustein „Personen wählen“** (Mehrfachauswahl mit Suche, Chips mit
  Namen, Reihenfolge = Hauptzuständiger zuerst, „+“ nur mit Recht gibt es hier
  nicht, weil Personen keine Stammdaten sind) und ein zweites Feld
  „Verantwortlich“ (Einzelauswahl). „Gruppe hinzufügen“ im selben Fenster als
  einzelner Zusatz. Gleicher Baustein in Anlegen-Assistent (`create_wizard`),
  „Neue Zuweisung“ (`assignment_new`), Detail (Karte „Personen“ aus
  `RecordPartiesWeb`), Menüband „Zuweisen“ (Baum und Detail), Planer-Fenster.
- **Listen/Kacheln:** Spalte „Zuständig“ zeigt bis zu zwei Namen und „+N“;
  Tooltip mit allen; am Handy nur Kürzel/„Anna +2“. Filter „Meine“ und
  „Zuständig: Person“ greifen auf die Tabelle.
- **Handy/Terminal/App:** App zeigt alle Zuständigen, kann sich selbst
  hinzufügen („Ich übernehme“ – ersetzt nicht mehr den bisherigen); Terminal
  „Weitermachen“ fügt die angemeldete Person hinzu. Kein Fenster mit mehr als
  einer Auswahl je Schritt (Assistent bleibt „eine Frage je Schritt“).
- Beide Rahmen, Fiori/Fluent hell/dunkel, nur Variablen aus `tokens.css`,
  Texte über `pdhT`; Handbuch (Kapitel je Art, „So weist du mehrere Personen
  zu“), Skizze in `help_figures.gohtml`, Kontexthilfe.

## 5 Abgleich/Importe

Das Fremdsystem liefert meist **eine** Person. Empfehlung: Sie wird
**Zuständiger** (`position` 1, wie `assigned_to` heute), nicht Verantwortlicher;
Verantwortlicher kommt wie bisher aus Kategorie/Anlagenstandard
(`extsync/assign.go`, „Liste geht vor“). **Händisch hinzugefügte Zuständige
bleiben beim nächsten Abgleich stehen**; der Abgleich ersetzt nur den
Hauptzuständigen **und nur, solange niemand ihn von Hand geändert hat**
(Bestand). Zeile „Beendet von“ geht weiter an das Fremdsystem aus dem
Verantwortlichen/Abschließenden. Keine Änderung an Profilen nötig; Vorlagen und
KI-Zugang (`sync_*`) bleiben gleich. Importe löschen (`sync_purge`) nehmen die
Zeilen in `record_assignees` mit.

## 6 Zeitbuchung / Mitwirkende

Im Fertigstellen-Assistenten wird „Mitwirkende“ **aus den Zuständigen
vorbelegt** (abwählbar, weitere hinzufügbar; wer arbeitet, bucht – Bestand).
Die Schreibstelle der Zeiten (`timecheck`) und der Text „Beteiligt:“ bleiben
unverändert; „Beteiligt“ bleibt der Nachweis, wer **gearbeitet hat**, die
Zuständigen sind **wer zuständig war** – zwei verschiedene Dinge, nicht mischen.
Wer mitwirkt und nicht zuständig ist, wird nicht automatisch Zuständiger
(Frage 5). Summen „Zeitbuchungen“ an Anlage/Vorgang ändern sich nicht.

## 7 Schnittstellen, Handbuch, Protokoll

- **REST `/api/v1`** (tickets, faults, tasks, maintenance, projects): bisher
  `assigned_to` (eine ID) bleibt gültig = Hauptzuständiger; neu optional
  `assignees: [ids]`. Antworten liefern beides (`assigned_to` + `assignees`).
  Aufgaben liefern `assignees` schon heute – gleiches Format. Neuer schreibender
  Weg braucht Regel in `gateRules`/`TestAPIV1WritesAreGuarded`.
- **App `/api/app/v1`**, Terminal, MCP/Copilot: lesen die Liste; Copilot
  „zugewiesen an“ zeigt alle.
- **Recht:** kein neues. Handbuch (Kapitel Störungen, Tickets, Aufgaben &
  Projekte, Wartung, Administration), `TestHelpChaptersMatch`.
- **Änderungsprotokoll:** je Paket ein Punkt unter „Neu“ bzw. „Geändert“.
- **Migration:** nächste freie nach 346 auf `origin/main`, also **347**
  (`347_record_assignees`); Nummer vor dem Merge gegen `origin/main` prüfen,
  `migrations/checksums.txt` eintragen. **Version:** nächste Korrekturversion
  nach der dann geltenden (jetzt 0.82.200).

## 8 Pakete und Aufwand (ehrlich)

Schätzung in Arbeitstagen eines Entwicklers inkl. Tests und Schlussprüfung;
die große Zahl der Fundstellen (~50 Dateien je Spalte) ist der Haupttreiber.

1. **Paket 1 – Grundlage + Aufgaben, Tickets, Störungen (3–4 Tage):**
   Migration 347, Schreibstelle `assignees`, Bedingungshilfe `assigneeCond`,
   `scopeTables`/`recordInvolved`/`workMoveMine`/Board „Meine“/Widgets/Push/
   Copilot, Baustein „Personen wählen“, Detail, Menüband „Zuweisen“,
   Anlegen-Assistent, REST, Historie, Handbuch. Aufgaben ziehen von
   `task_assignees` um. Berührte Dateien (Auswahl): `dept_scope.go`,
   `perm_gate.go`, `work_move.go`, `work_board.go`, `handler.go`,
   `record_parties.go`, `dashboard_widgets*.go`, `push.go`, `copilot_data.go`,
   `assignment_new.go`, `create_wizard.gohtml`, `modules/tasks`, `modules/tickets`,
   `modules/faults`, `broker.go`, `recmove`.
2. **Paket 2 – Wartung, Rüstzeit, Projekte, IT, Stillstand, KVP (3–4 Tage):**
   `maintenance_tasks`/`plans`/`visits` (`modules/maintenance/*`,
   `planner_maint.go`, Jahresplan), `ruesten/store.go`, Projekte
   (`project_members` und Zuständige verbinden: Mitglied ≠ Zuständiger),
   `it_assets`, Abgleich (`extsync/assign.go`), Stillstand/KVP nur wenn gewünscht
   (Frage 6), Anlagen-Reiter „Vorgänge“.
3. **Paket 3 – Planer, Leitstand, App, Terminal (2–3 Tage):** Personenzeilen im
   Planer/Kalender/Leitstand, `app_work*.go`, Terminal („Weitermachen“),
   Kacheln „+N“, Fertigstellen: Mitwirkende vorbelegen.

Gesamt rund 8–11 Tage; Paket 1 allein ist schon nutzbar (die übrigen Arten
behalten ihre Einzelzuweisung und zeigen sie in der neuen Karte).

## 9 Offene Fragen (mit Empfehlung)

1. **Hauptzuständiger oder gleichrangig?** Empfehlung: erste Person = Haupt
   (für Listen/Abgleich/App), alle anderen gleichrangig.
2. **Wer darf Zuständige ändern?** Empfehlung: wer heute zuweisen darf, dazu der
   Verantwortliche des Vorgangs.
3. **Verantwortlicher Pflicht?** Empfehlung: nein, nur Hinweis/Filter.
4. **Gruppe neben Personen?** Empfehlung: eine Gruppe bleibt wählbar, wird nicht
   aufgelöst.
5. **Wird ein Mitwirkender (Fertigstellen) automatisch Zuständiger?**
   Empfehlung: nein; „Beteiligt“ bleibt Nachweis der Arbeit.
6. **Auch Stillstand und KVP?** Empfehlung: Stillstand nein (Ereignis, keine
   Zuständigkeit); KVP später (Umsetzer + Prüfer sind schon zwei Rollen).
