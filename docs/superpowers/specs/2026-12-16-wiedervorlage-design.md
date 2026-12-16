# Entwurf: Wiedervorlagetermin bei wartenden Vorgängen

Stand 16.12.2026, Grundlage `origin/main` 0.82.199. Noch nicht vom Anwender bestätigt.

Wunsch: „Wartende Vorgänge sollen einen Wiedervorlagetermin bekommen und nicht überfällig sein.“

## 1. Befund

- **Status „Wartet“ (`pending`)** gibt es bei Störungen, Tickets, Aufgaben und
  Wartungsaufträgen. Rüstzeiten, Stillstände, KVP und Projekte haben ihn nicht
  und bleiben außen vor.
- **Wege nach „Wartet“:** Board-Ziehen (`work_move.go`), Status im
  Detail-Formular und über die Schnittstelle, Leitstand „Warten“
  (`global_dashboard_actions.go`), Terminal „Warten“
  (`terminal_vorgaenge.go`), Terminal-Nachfrage „Macht jemand weiter?“
  (`terminal_zeit_weiter.go`), Abgleich, verknüpfte Vorgänge (`synclink`).
  „Geht noch weiter“ im Fertigstellen-Assistenten und in der App setzt **nicht**
  auf „Wartet“, sondern auf „In Arbeit“ – das beendet das Warten.
- **Nur der Leitstand kennt einen Wiedervorlagetermin, und er überschreibt dafür
  die Fälligkeit** (`due_date`). Der ursprüngliche Termin ist danach weg, die
  Termintreue rechnet mit dem neuen Datum, bei Wartungen ohne `planned_for`
  kann sich der Planrhythmus verschieben.
- **„Überfällig“** wird an vielen Stellen einzeln berechnet (SQL, Go und
  JavaScript), immer als „Fälligkeit vor heute und nicht erledigt“. Keine
  Stelle beachtet den Status „Wartet“.

## 2. Regeln (Empfehlung)

### 2.1 Setzen

| Weg | Termin | Vorbelegung |
|---|---|---|
| Board, Detailseite, Leitstand | Pflicht (Fenster mit Datum) | heute + 7 Tage |
| Terminal „Warten“ | Schnellwahl morgen / 1 Woche / 2 Wochen | ein Tipp genügt, kein Datumsfeld |
| Terminal-Nachfrage (auch Ablauf ohne Antwort) | automatisch | heute + 7 Tage |
| Abgleich, Schnittstelle, verknüpfter Vorgang | freiwillig | leer; verknüpfter Vorgang übernimmt das Datum |

- Der Termin liegt heute oder später.
- **Wartegrund:** freiwillig, eine Zeile (höchstens 200 Zeichen). Er steht an der
  Karte, in der Detailseite und im Verlauf.
- Solange der Vorgang wartet, lassen sich Termin und Grund ändern
  („Weiter warten“). Jede Änderung steht im Verlauf.

### 2.2 Während des Wartens

- Ein wartender Vorgang ist **nie überfällig** – mit und ohne Termin.
- Die Fälligkeit (`due_date`) bleibt unverändert und wird weiter angezeigt,
  aber ohne Rot.
- Ohne Termin (Altbestand, Abgleich, Schnittstelle) erscheint der Hinweis
  „ohne Wiedervorlage“.

### 2.3 Am Wiedervorlagetag

- Der Status **bleibt** „Wartet“.
- Ab diesem Tag trägt der Vorgang die gelbe Marke **„Wiedervorlage fällig“**
  (nicht „überfällig“, nicht rot), bis jemand ihn weiterbearbeitet oder einen
  neuen Termin setzt.
- **Eine** Nachricht im PDH je Termin: an die zugewiesene Person (bei Aufgaben
  alle Zugewiesenen), sonst die verantwortliche Person, sonst die Gruppe.
  Ist niemand eingetragen, bleibt es bei der Marke.
- Der Lauf läuft stündlich, nicht am Spiegel und nicht während der Wartung.

### 2.4 Ende des Wartens

- Jeder Statuswechsel weg von „Wartet“ (und das Archivieren) löscht Termin und
  Grund. Das erledigt ein Datenbank-Auslöser, damit kein Weg vergessen wird.
  Der Verlauf behält beides.
- Danach gilt wieder die ursprüngliche Fälligkeit; liegt sie zurück, ist der
  Vorgang sofort wieder überfällig.

### 2.5 Ausnahmen

- **Prüfpflichten** bleiben überfällig, auch wenn ihr Auftrag wartet (rechtliche
  Frist; Anzeige und Erinnerung der Prüfpflicht ändern sich nicht).
- Lieferungen, KVP-Fristen, Messmittel-Fristen, Schulungen: unverändert.

## 3. Anzeige

- **Listen, Board, Baum, Kurzansicht:** bei wartenden Vorgängen
  „Wiedervorlage TT.MM.“, fällig mit gelber Marke. Fällige Wiedervorlagen
  sortieren im Board oben, nach den Überfälligen.
- **Filter:** neuer Chip „Wiedervorlage fällig“ (heute und älter) je Art.
  Der Chip „Überfällig“ enthält keine wartenden mehr.
- **Startseite:** die vorhandenen Kacheln und Listen zählen wartende nicht mehr
  als überfällig. Fällige Wiedervorlagen stehen in „Meine Aufgaben“ und
  „Offene Vorgänge“ mit Marke. Keine neue Kachel.
- **Kalender, Planer, Terminal-Plan und Folien:** wartende Vorgänge stehen am
  Wiedervorlagetag (mit Sanduhr); liegt er zurück, unter heute. Ohne Termin am
  bisherigen Tag, ohne Warnzeichen.
- **Leitstand:** die Überfällig-Prüfung im Browser beachtet den Status; kein
  blinkender Rand bei wartenden.
- **Anlagen-Ampel:** wartende Wartungsaufträge färben nicht als überfällig.
- Beide Rahmen, Fiori/Fluent, hell/dunkel, nur Werte aus `tokens.css`. Keine
  neuen Kopfleisten-Knöpfe.

## 4. Rechte

Kein neues Recht. Termin und Grund setzen oder ändern darf, wer den Status
ändern darf (`h.hasPermRec` mit dem Bearbeiten-Recht der Art; Terminal und
Leitstand wie heute bei „Warten“). Sehen darf sie, wer den Vorgang sieht.
Die neue Route bekommt eine Regel in `gateRules`; am Spiegel nur lesen.

## 5. Datenmodell

Migration **348** `348_wait_until` (`main` steht bei 346; 347 ist im Branch
`feature/projekt-meilensteine` belegt – vor dem Merge prüfen) samt Eintrag in
`migrations/checksums.txt`.

Je `faults`, `tickets`, `tasks`, `maintenance_tasks`:

- `wait_until DATE`
- `wait_reason TEXT`
- `wait_notified DATE` (Termin, für den schon benachrichtigt wurde)

Dazu der Auslöser aus 2.4 (er bricht nie das Speichern ab).

**Altbestand:** Für heute wartende Vorgänge mit Leitstand-Eintrag
(`global_dashboard_actions`, `action = 'wait'`) wird dessen Termin in
`wait_until` übernommen. Die überschriebene Fälligkeit wird nicht
zurückgerechnet. Übrige wartende bleiben ohne Termin.

Die Regel „überfällig“ und „Wiedervorlage fällig“ steht an **einer** Stelle
(neue Datei `internal/web/wait.go`: Go-Funktion und SQL-Baustein); ein Test
prüft, dass die bekannten Stellen sie benutzen.

## 6. Abgleich, App, Terminal, KI-Zugang, Kennzahlen

- **Abgleich:** Wiedervorlage und Grund gehen nicht ins Fremdsystem und kommen
  nicht von dort. Setzt das Fremdsystem „wartet“, bleibt der Termin leer; setzt
  es einen anderen Status, fallen die Werte weg. Kein neues Zielfeld.
- **App:** Der Server liefert zusätzlich `wait_until`. Die App zeigt ihn erst
  mit einem App-Update (eigenes Repository); ob sie „überfällig“ selbst rechnet,
  ist dort zu prüfen.
- **Terminal:** Schnellwahl im Assistenten, mit Einmal-Kennung wie heute.
- **KI-Zugang/Copilot:** „nur überfällige“ lässt wartende weg; Antworten nennen
  die Wiedervorlage.
- **Kennzahlen:** „Überfällig“ zählt ohne wartende. „Termintreue“ bleibt gegen
  die ursprüngliche Fälligkeit gerechnet.
- **Grafana:** die mitgelieferte Übersicht wertet keine Fälligkeit aus – nichts
  zu tun.
- **Outlook-Kalender:** unverändert (Termine bleiben an der Fälligkeit).

## 7. Pakete

Aufwand: klein = unter 200 Zeilen, mittel = 200–600, groß = darüber (ohne Tests).
Alle drei gehören in **eine** Version, damit nie ein Termin ohne Wirkung sichtbar
ist.

### Paket 1: Daten und Überfällig-Regel (mittel)

`migrations/348_wait_until.*.sql`, `migrations/checksums.txt`,
`internal/web/wait.go` (neu); Regel einbauen in `work_board.go`, `work_peek.go`,
`asset_info.go`, `maintenance_web.go`, `planner_maint.go`,
`dashboard_widgets.go`, `dashboard_widgets_calendar.go`, `calendar_board.go`,
`plant_watch.go`, `projects_handler.go`, `copilot_data.go`,
`terminal_aufgaben.go`, `terminal_plan.go`, `terminal_vorgaenge.go`,
`terminal_wartung.go`, `terminal_leiste.go`, `terminal_wizard_vorg.go`,
`user_detail.go`, `web/templates/global_dashboard.gohtml`.

### Paket 2: Setzen auf allen Wegen (groß)

`internal/web/wait.go` (Route), `perm_gate.go`, `work_move.go`,
`web/static/ui/pdh-board.js`, `handler.go` und die Detailvorlagen
(`fault_detail`, `ticket_detail`, `task_detail`, `maintenance_detail`),
`global_dashboard_actions.go` (Termin in `wait_until` statt `due_date`),
`terminal_vorgaenge.go`, `terminal_zeit_weiter.go`,
`web/static/terminal-wizard.js`, `internal/core/synclink`, `recmove`
(beim Umwandeln mitnehmen), `internal/modules/maintenance/service.go` (`Wait`).

### Paket 3: Anzeige, Nachricht, Unterlagen (mittel)

`work_board.go` (Chip, Marke), `work_tree.go`, Listen- und Widget-Vorlagen,
`app_work.go`, `wait_job.go` (neu, Start in `cmd/server`), Übersetzungen,
`web/templates/help.gohtml` (Störungen, Tickets, Aufgaben, Wartung, Leitstand,
Anlagenterminal), ggf. `widgets/help_figures.gohtml`, `CHANGELOG.md`, `VERSION`.

Tests: Regel wartend/fällig, Auslöser je Art, jeder Setz-Weg, Nachricht genau
einmal, klassische Goldens.

## 8. Offene Fragen

1. **Pflicht?** Muss beim Setzen auf „Wartet“ ein Termin angegeben werden?
   *Empfehlung:* Ja in der Oberfläche und am Terminal, vorbelegt mit 1 Woche;
   Abgleich und Schnittstelle freiwillig; Wartegrund freiwillig.
2. **Wiedervorlagetag:** Bleibt der Status „Wartet“ oder geht er zurück auf
   „Offen“? *Empfehlung:* bleibt „Wartet“, gelbe Marke „Wiedervorlage fällig“.
3. **Wer wird benachrichtigt?** *Empfehlung:* zugewiesene Person(en), sonst
   verantwortliche Person, sonst Gruppe; einmal je Termin, nur im PDH.
4. **Nach dem Warten:** Gilt wieder die alte Fälligkeit, auch wenn sie vorbei
   ist? *Empfehlung:* ja; wer sie verschieben will, tut das selbst.
5. **Leitstand:** Soll „Warten“ die Fälligkeit nicht mehr überschreiben?
   *Empfehlung:* ja, nur noch die Wiedervorlage setzen.
6. **Termintreue:** Soll Wartezeit herausgerechnet werden?
   *Empfehlung:* nein, erst bei Bedarf als eigenes Paket.
