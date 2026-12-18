# Bestandsaufnahme: Wer darf welche Vorgänge sehen? (Stand 0.82.112, 05.12.2026)

Grundlage für den Entwurf
`docs/superpowers/specs/2026-12-05-ansichtsrechte-abteilung-design.md`.
Gelesen am Code im Stand von `main` 0.82.112, nur lesend. Zeilenangaben gelten
für diesen Stand.

Anlass: Ein Recht wie „Störungen ansehen nur in Abteilung A“ soll überall
gelten – in Listen, Detailseiten und Historie (Anwender 05.12.2026: „ja“).

## 1. Zwei verschiedene Abteilungsregeln im Code

| Regel | Wo | Was sie tut |
|---|---|---|
| **Abteilung der Rolle** („Abteilungssperre“) | `internal/web/dept_scope.go:43–60` (`scopeTables`), `:67–73` (`scopeCond`), `:91–97` (`scopeSQL`), `:102–140` (`deptScopeFor`/`deptScopeForErr`) | Rolle mit `roles.department_id` (Migration 084) sieht nur Vorgänge, deren Anlage in dieser Abteilung samt Unterabteilungen liegt. Uneingeschränkt, wenn die Rolle keine Abteilung hat oder die Abteilung bzw. ein Vorfahr `is_global` ist (Migration 087: Instandhaltung, IT, Office, GL). Lässt **immer** durch: Vorgänge ohne Anlage, Anlagen ohne Abteilung, Vorgänge, an denen die Person beteiligt ist. Gilt für jede Art in `scopeTables`, **unabhängig vom Recht**. |
| **Abteilungsebene eines Rechts** | `internal/core/rbac/scope.go:34–71` (`Scope`), `:76–93` (`HasPermissionInDepartment`); `internal/core/rbac/rbac.go:468` (`HasPermissionForUser`) | Seit Migration 147: `role_permissions.department_id`, `user_permissions.department_id` (NULL = überall). `Scope` liefert „überall“ oder eine Liste von Abteilungen samt Unterabteilungen. Einzelrecht des Benutzers geht vor; `<bereich>.admin` zählt mit; ein ausdrückliches Verbot des Einzelrechts schlägt das Admin-Recht. Ein Datensatz ohne Abteilung gilt für jeden, der das Recht irgendwo hat. |

Die Rollen-Abteilung ist heute die **einzige** Abteilungsgrenze beim Ansehen
von Störungen, Tickets, Aufgaben und Wartung. Die Abteilungsebene der Rechte
wirkt beim Ansehen nur bei Projekten, KVP, IT-Assets, Lager und an einzelnen
Stellen (Terminal, App, Strg+K, Lagerbewegungen).

### Helfer

| Helfer | Datei:Zeile | Regel | Fehlerfall |
|---|---|---|---|
| `hasPerm` | `fieldsets.go:63` | Recht irgendwo (Abteilung egal) | – |
| `hasPermRec` | `perm_gate.go:177` | Recht in der Abteilung des Datensatzes (`recordDepartments`) | offen bei DB-Fehler (Bestand) |
| `hasPermIn` | `rbac_guard.go:53` | Recht in einer bestimmten Abteilung | – |
| `recordDeptSource` / `recordDepartments` / `recordDeptQuery` | `perm_gate.go:25–38`, `:44–113` | Abteilung eines Vorgangs = Abteilung der Anlage (`infrastructure_department`) **∪** Abteilung der zuständigen Gruppe | `recordDepartments` offen, `recordDepartmentsErr` geschlossen |
| `recordDepartmentsBatch` | `perm_gate.go:119` | dieselbe Regel für viele Datensätze | – |
| `viewRights` | `view_rights.go:29` | Liste der Arten mit eigenem Ansichtsrecht: heute nur Projekte, KVP, IT-Assets u. Ä. – **nicht** fault, ticket, task, maintenance_task, setup, downtime | – |
| `involvedSource` | `view_rights.go:55–65` | „beteiligt“ je Art | – |
| `viewDepartments` | `view_rights.go:119` | Abteilungen, in denen jemand ansehen darf | geschlossen |
| `canViewRec` / `canViewRecAs` | `view_rights.go:214–237`, `:242` | Ansichtsrecht in der Abteilung des Datensatzes oder beteiligt; Arten außerhalb `viewRights` → immer ja | geschlossen |
| `mayViewAny` | `view_rights.go:267` | Ansichtsrecht irgendwo oder beteiligt an irgendeinem | – |
| `viewFilter` / `viewIDs` / `tableIDs` | `view_rights.go:279–306`, `:324–356` | filtert Listen, lädt dafür die Kennungen der ganzen Tabelle – für Störungen zu langsam | geschlossen |
| `recordInScope` / `allowedIDsFor` | `dept_scope.go:177–196`, `:153–172` | Rollen-Abteilung für einen bzw. viele Datensätze | `recordInScope` offen, `…Err` geschlossen |
| `mayOnRecord` | `record_reopen.go:55` | Recht am Datensatz, geschlossen | geschlossen |
| `recordInvolved` | `perm_gate.go:605` | beteiligt (für Bearbeiten) | – |
| `movesRefSightFor` / `movesRefVisibleSQL` | `movement_ref.go:156–300` | **Vorbild**: Ansichtsrecht der Art in der Abteilung als SQL-Bedingung | geschlossen |

### „Beteiligt“ je Art (`scopeTables.people`, `dept_scope.go:43–60`)

| Art | beteiligt ist, wer … |
|---|---|
| fault, ticket, maintenance_task, maintenance_plan, project | angelegt hat (`created_by`), verantwortlich ist (`responsible_to`), zugewiesen ist (`assigned_to`) oder Mitglied der zuständigen Gruppe ist |
| task | angelegt, verantwortlich, in `task_assignees`, Gruppe |
| setup (Rüstzeit, „Ordnung & Sauberkeit“) | angelegt, verantwortlich, zugewiesen – **ohne Gruppe** |
| downtime | angelegt (`created_by`) oder beendet (`ended_by`) |

### Abteilung eines Vorgangs

- **Bearbeiten** (`recordDeptQuery`, `perm_gate.go:44–113`): Abteilung der
  Anlage über die Sicht `infrastructure_department` (Migration 087, erbt
  vom nächsten Elternknoten, Tiefe ≤ 50) **∪** Abteilung der zuständigen Gruppe.
- **Ansehen über die Rolle** (`scopeCond`, `dept_scope.go:67–73`): **nur** die
  Abteilung der Anlage. Die Gruppe zählt nicht.
- **Ohne Anlage oder ohne Abteilung:** Rollen-Abteilung lässt durch;
  `HasPermissionInDepartment` lässt durch, wenn das Recht irgendwo besteht.

## 2. Bestandsaufnahme je Stelle

Spalte „Lücke“: **ja** = das Ansichtsrecht der Art in der Abteilung des
Vorgangs wird dort heute nicht durchgesetzt.

### 2.1 Störungen, Tickets, Aufgaben, Wartung – Listen, Baum, Detail

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Menüeintrag Störungen/Tickets/Aufgaben/Wartung | `nav.go:41–73` (`needs`) | Recht irgendwo, nur Ausblenden | ja (nur Menü) |
| Liste Störungen, Tickets (`/faults`, `/tickets` → `WorkBoardPage`) | `handler.go:2333`, `:2337`; `work_board.go:340` | **kein Recht**; Rollen-Abteilung über `workVisibleCond` (`work_board.go:528–534`) | ja |
| Karten/Zeilen der Vorgangsliste | `work_board.go:568–639` (`workCards`) | Rollen-Abteilung | ja |
| Board (Kanban) | `work_board.go:340ff.` | wie Liste | ja |
| Baum links (neuer Rahmen) | `work_tree.go` (`buildWorkTree`) über `workCards` | Rollen-Abteilung | ja |
| Kurzansicht `/work/{art}/{id}/brief` | `work_brief.go:49–90` | Rollen-Abteilung wie Detailseite, kein Recht | ja |
| Vorschau (peek) | `work_peek.go:86` | Rollen-Abteilung | ja |
| Detail Störung | `handler.go:3098` (`FaultDetail`) | Rollen-Abteilung (Middleware), kein Recht | ja |
| Detail Ticket | `handler.go` (Ticket-Detail) | wie Störung | ja |
| Liste/Detail Aufgaben | `tasks_handler.go:94`, `:126` | Rollen-Abteilung, kein Recht | ja |
| Wartung Liste/Plan/Auftrag | `maintenance_web.go:30–44`, `:154–206` | Rollen-Abteilung, kein Recht | ja |
| Abteilungssperre für Detailadressen | `dept_scope.go:202–244` (`scopePaths`/`scopeTarget`), `:261–271` (`DepartmentScopeMiddleware`) | Rollen-Abteilung je Adresse | – (bleibt) |
| Schreiben an einem Vorgang einer Art aus `viewRights` | `perm_gate.go:518–527` | verlangt zusätzlich `canViewRec` | – (wirkt nach Erweiterung von selbst) |
| Bearbeiten-Rechte | `perm_gate.go:246–466` (`gateRules`), `:471–535` (`PermissionGateMiddleware`) | Recht in der Abteilung des Datensatzes (`hasPermRec`) | – |
| Druck, CSV, Spalten der Liste | `list_block.go`, Druckansichten `?print=1` | wie Liste/Detail | ja |
| Anhänge, Kommentare, Maßnahmen an der Detailseite | über die Detailroute bzw. `/api/v1/attachments/{id}` | Rollen-Abteilung; Anhang-API prüft die Abteilung des Vorgangs nicht (Bestand, AGENTS.md Punkt 45) | ja |

### 2.2 Rüstzeiten und Stillstände

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Rüstzeiten-Liste | `setup_pages.go:23–31`, `:60–66` | Recht irgendwo + Rollen-Abteilung | ja |
| Rüstzeit-Detail | `setup_pages.go:164–198` | Recht in der Abteilung (Zielzustand) | nein |
| Stillstände-Auswertung | `downtime_report.go:133–260` | Recht in der Abteilung als SQL (Zielzustand) | nein |
| „Beteiligt“ bei Rüstzeit ohne Gruppe, Stillstand nur Anleger/Beender | `dept_scope.go:43–60` | abweichend von den übrigen Arten | Abstimmung nötig |

### 2.3 Anlage

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Reiter „Vorgänge“ an der Anlage | `infra_records.go:189–220` | Recht der Art **irgendwo** + Rollen-Abteilung; Rüstzeiten und Stillstände abteilungsübergreifend | ja |
| Anlagen-Historie | `infra_history.go:32–42`, `:589–625` | nur Rollen-Abteilung, **kein Recht je Art**; gefiltert **nach** dem LIMIT (Seiten können leer wirken) | ja |
| Reiter „Verknüpfungen“ / „Offene Vorgänge an der Anlage“ | `record_links.go:314–356` (`RecordLinksWeb`), `:404–444` (`linkRecords`) | **keine Prüfung**, auch keine Rollen-Abteilung; zeigt Titel verknüpfter Vorgänge und Projekte | **ja (weitestes Loch)** |
| Historie verknüpfter Vorgänge | `record_links.go:117–155` (`historyModules`) | Kommentar im Code: „Seiten verlangen nur Anmeldung + Abteilungssperre“ | ja |
| Prüfung je verknüpftem Datensatz | `record_links.go:562–579` (`canViewRecord`) | ruft `canViewRec` → wirkt nach Erweiterung von selbst | – |

### 2.4 Kalender, Startseite, Leitstand, Planer

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Kalender | `calendar_board.go:274`, `:330`, `:450–480`, `:759` | `calendar.view` + Rollen-Abteilung, **kein Recht je Art** | ja |
| Startseiten-Widgets (Listen, Zahlen) | `dashboard_widgets.go:64–76`, `:505–540`, `:600–760` | Recht irgendwo bzw. nur Rollen-Abteilung | ja |
| Kalender-Widget | `dashboard_widgets_calendar.go:93–95`, `:127` | wie Kalender | ja |
| Leitstand angemeldet | `global_dashboard.go:428–439`, `handler.go:2168` | Rollen-Abteilung | ja |
| Leitstand/Infobildschirm ohne Anmeldung | `global_dashboard.go` | öffentlich, bewusst (Handbuch `help.gohtml:2136–2142`) | Nicht-Ziel |
| Planer Wartung | `planner_maint.go:129`, `:245–250` | Recht irgendwo | ja |
| Wartungstermine (Jahresplan) | `maintenance_visits.go:333` | Recht am Plan (Zielzustand) | nein |
| Zuweisungs-Board | `assignment_board.go:78` | Recht irgendwo | ja |

### 2.5 Suche, Lager, Zeit

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Strg+K (Palette) | `palette.go:61–119` | Ansichtsrecht in der Abteilung als SQL (Zielzustand) | nein |
| Lagerbewegungen, Bezug auf Vorgang | `movement_ref.go:156–300`, `stock_movements_list.go:455` (`refPermScope`) | Ansichtsrecht der Art in dessen Abteilung (Zielzustand, Vorbild) | nein |
| Material buchen, Bezug wählen | `material_book.go:409`, `:735`; `part_booking.go:115–152` | Recht am Vorgang / beteiligt | teils |
| Zeitbuchungen-Liste | `time_list.go:166–270` | eigene Regel `timetracking.view_all`; Titel des Vorgangs | Nicht-Ziel (Titel prüfen) |

### 2.6 Benachrichtigungen, Chat, Copilot, KI-Zugang

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Push-Alarmseite | `push.go:567–570` | Recht irgendwo, **keine Abteilungsprüfung** | ja |
| Chat: Vorgang teilen / Verweis-Vorschau | `chat_actions.go:87–104` | Titel jeder Störung/jedes Tickets wird gezeigt | ja |
| Copilot-Daten | `copilot_data.go:26–31`, `:94–114`, `:396` | Rollen-Abteilung, teils Recht irgendwo | ja |
| Copilot-Vorschläge (ähnliche Vorgänge) | `copilot_suggest.go:94–110` | Rollen-Abteilung | ja |
| KI-Zugang (MCP) lesende Werkzeuge | `mcp_io.go:133`, `mcp_registry.go:453` | nutzt Copilot-Daten → wie Copilot | ja |

### 2.7 Schnittstellen

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| `/api/v1/…` Vorgänge | `cmd/server/main.go:486–507` (`APIDepartmentScope`), `dept_scope.go:315–470`; Module z. B. `internal/modules/faults/service_handler.go:431–461` | Rollen-Abteilung; Ansichtsrecht nur für Projekte (`dept_scope.go:429–462`); Module prüfen kein Ansichtsrecht | ja |
| JSON-Listen filtern | `dept_scope.go:528` (`filterJSONList`), `:577–612` (`filterScoped`/`scopeGantt`) | Rollen-Abteilung | ja |
| `/api/app/v1` (App) | `app_work.go:116–219`, `appViewPerm` `:142` | Ansichtsrecht in der Abteilung (Zielzustand); Aufgaben ohne eigenes Recht (`""`) | teils (Aufgaben) |

### 2.8 Terminal und Abgleich

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Terminal Vorgänge, Wartung, Rüsten, Plan | `terminal_vorgaenge.go:51–62`, `:329`; `terminal_wartung.go:37`, `:86`; `terminal_setup.go:179–191`; `terminal_plan.go:115`; `terminal_page.go:233`; `terminal_free.go:23–29`, `:106`; `terminal_card_store.go:100` | Recht der Person mit Karte in der Abteilung (Zielzustand) | nein |
| Terminal-Leitstand | `terminal_global.go:210`, `:315–340`, `:472` | Anlage des Terminals, öffentlich gedacht | Nicht-Ziel |
| Abgleich (Fremdsysteme) | `internal/modules/extsync` | läuft als System, keine Ansicht | Nicht-Ziel |

### 2.9 Weitere Stellen mit Vorgangstiteln

| Stelle | Datei:Zeile | Heutige Regel | Lücke |
|---|---|---|---|
| Neu-anlegen-Assistent (Partner, Anlagenbaum) | `create_wizard.go:112` | Recht irgendwo | ja (Titel) |
| Archiv-Schutz | `archive_guard.go:156`, `:193` | Bearbeiten | – |
| „Vorgang wurde umgewandelt“ | `record_moved.go:65–76` | Rollen-Abteilung | ja |
| Beteiligte, Bausteine, Gruppen zuweisen | `record_parties.go:57`, `record_blocks.go:105`, `group_assign.go:77` | Bearbeiten-Rechte | – |
| Kategorien-Zählung, Partner-Auswahl | `categories.go:184`, `partners.go:168` | Recht irgendwo | ja (Anzahl/Titel) |

## 3. Wo heute schon die Zielregel gilt

Terminal, App (Einzelansicht), Strg+K, Lagerbewegungen, Stillstände-Auswertung,
Rüstzeit-Detail, Wartungstermine. Daran lässt sich die gemeinsame Regel
ausrichten; `movesRefVisibleSQL` ist das Vorbild für die SQL-Bedingung.

## 4. Handbuch

- `web/templates/help.gohtml:2136–2142`: Abteilung der Rolle; öffentlicher
  Leitstand zeigt alles.
- `help.gohtml:2874–2880`: Das Handbuch verspricht schon heute ein Recht je
  Abteilung, mit dem Beispiel „Störungen sehen überall“ – beim Ansehen stimmt
  das nicht.
- `help.gohtml:2888–2894`: Ansichtsrechte Projekte/KVP (0.82.3).

## 5. Migrationen (Vorgeschichte)

- 045: Rollen, Rechte, `role_permissions`; die Ansichtsrechte
  `faults.view`, `tickets.view`, `maintenance.view`, `tasks.view` gibt es
  seit damals.
- 054: Einzelrechte `user_permissions`.
- 084: `roles.department_id`.
- 087: Abteilungsbaum, `is_global`, Sicht `infrastructure_department`.
- 125: `infrastructure.view` an alle Rollen („bisher durften alle“).
- 147: Abteilungsebene der Rechte, Bereichsadministratoren.
- 183: `projects.view`, `kvp.view` an jede bestehende Rolle ohne Abteilung –
  Muster für den Übergang.
- 190: weitere Rechte-Vorbelegung (Muster).

Die Ansichtsrechte gibt es für alle Arten schon: `faults.view`,
`tickets.view`, `maintenance.view`, `tasks.view` (Migration 045),
`setup.view` (159), `downtime.view` (199), dazu `calendar.view` (146). Sie
steuern heute nur das Menü und einzelne Stellen. Die App behandelt Aufgaben
ohne Ansichtsrecht (`app_work.go:142`), obwohl `tasks.view` existiert.
Letzte Migration auf `main`: 255.
