# Ansichtsrechte mit Abteilungsebene – Teilpaket 1 „Regel und Kern“ Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Störungen, Tickets, Aufgaben und Wartung (Pläne und Aufträge) zeigen einen Vorgang nur noch, wenn die Person das Ansichtsrecht der Art in der Abteilung des Vorgangs hat oder beteiligt ist – an jeder Stelle des Kerns (Liste, Baum, Board, Kurzansicht, Detail, Druck, CSV, Anhänge, Kommentare, Historie, `/api/v1`).

**Architecture:** `viewRights` (heute nur Projekt und KVP) wird um die vier Arten erweitert; `canViewRec` bleibt die einzige Einzelprüfung (Recht in der Abteilung, Bearbeiten/Abschließen/Bereichsadmin schließt ein, Beteiligte immer, Rollen-Abteilung bleibt als zusätzliche Grenze, Fehler = nicht sichtbar). Für Listen kommt ein neuer SQL-Baustein `viewVisibleSQL` (Vorbild `movesRefVisibleSQL`, `scopeCond`, `recScopeAt`), der die Regel in die Abfrage legt statt Kennungen zu laden. Die beiden Sperrschichten `DepartmentScopeMiddleware` und `APIDepartmentScope` rufen `canViewRec` für alle Pfade aus `scopePaths` auf.

**Tech Stack:** Go, chi, pgx, PostgreSQL, html/template; Tests mit Labor-Datenbank (`go test`, Integrationstests mit `-tags integration`, Git Bash).

**Spec:** `docs/superpowers/specs/2026-12-05-ansichtsrechte-abteilung-design.md` (Abschnitte 3, 4, 6, 8 Teilpaket 1, 9 „Entschieden 08.12.2026“, 10). Bestand mit Datei und Zeile: `docs/superpowers/notes/2026-12-05-ansichtsrechte-bestandsaufnahme.md`.

**Vorläufig:** Version 0.82.121, **keine Migration**, kein neues Recht. Beim Merge neu vergeben (`VERSION`, `CHANGELOG.md` nach oben, `git fetch origin main` und mergen, nächste Korrekturversion).

## Global Constraints

- Regel in einem Satz: „Einen Vorgang sieht, wer das Ansichtsrecht seiner Art in der Abteilung des Vorgangs hat oder daran beteiligt ist; die Abteilung der Rolle begrenzt zusätzlich, wie heute.“ (Weg A)
- Ansichtsrechte: `faults.view`, `tickets.view`, `tasks.view`, `maintenance.view` (gilt für Plan und Auftrag). Bearbeiten (`*.edit`), Abschließen (`*.resolve`) und Bereichsadministrator (`*.admin`) in derselben Abteilung zählen als Ansehen; ein ausdrückliches Verbot (`granted = false`) des Ansichtsrechts an der Person geht vor.
- Beteiligt = angelegt, verantwortlich, zugewiesen oder Mitglied der zuständigen Gruppe (Aufgaben zusätzlich `task_assignees`); Quelle ist `scopeTables[…].people` in `dept_scope.go`. Beteiligte sehen immer.
- Vorgang ohne Anlage oder an Anlage ohne Abteilung: sichtbar mit dem Ansichtsrecht **irgendwo**.
- Abteilung des Vorgangs = Abteilung der Anlage (`infrastructure_department`) ∪ Abteilung der zuständigen Gruppe (`recordDeptSource`, `recordDeptQuery`).
- Fehlerfall: nie „alles“. Nur die `…Err`-Helfer (`deptScopeForErr`, `recordDepartmentsErr`, `viewDepartments`) auf Ansehen-Wegen; bei Fehler „nicht sichtbar“ bzw. 403/503 mit Grund im Server-Protokoll (`componentLog("rechte")`), Text nur über `database.UserError`/`response.Fail`.
- Ohne Recht antworten Detail, Kurzansicht, Druck, Schnittstelle mit 403 „Kein Zugriff“ (wie bisher bei fremder Abteilung).
- Leitstand/Infobildschirm ohne Anmeldung, Terminal (Person mit Karte), Abgleich/Exporte als System, Zeitbuchungen, Projekte, KVP, IT-Geräte, Lager bleiben unverändert.
- Liste mit 50 000 Störungen weiter unter 0,5 s; Prüfung in der Abfrage, kein Nachfiltern nach `LIMIT`.
- Neue/geänderte Texte deutsch; Handbuch (`web/templates/help.gohtml`, Kapitel „Administration“ und Vorgangsarten), `CHANGELOG.md` unter `### Sicherheit`; `TestHelpCoversAllPages`/`TestChangelogMatchesVersion` müssen grün bleiben.
- Klassischer und neuer Rahmen: `TestClassicWorkContentUnchanged` (Goldens) bleibt grün.

## Review Focus

- Rolle ohne Abteilung mit Recht „nur in A“: Vorgang in B erscheint in keiner Liste, keinem Baum, keiner Zahl, nicht per Adresse (Task 1, 3, 4).
- Rolle ganz ohne Ansichtsrecht, aber zugewiesen: sieht den Vorgang weiter (Task 1, 3).
- Recht „nur in A“ an einer Rolle der Abteilung B: sieht in A nichts (Rollen-Abteilung sperrt weiter) (Task 3).
- Datenbankfehler beim Laden von Abteilung oder Recht: Liste leer, Detail 403/503, nie alles (Task 1, 2, 3).
- Vorgang an Anlage ohne Abteilung und Vorgang ohne Anlage: sichtbar mit Recht irgendwo, unsichtbar ohne (Task 1, 2).
- Gruppe in Abteilung B, Anlage in A, Recht nur in A: gilt als „in B und A“ – sichtbar (Task 1, 2).
- Kennung existiert nicht oder ist keine UUID: wie heute (404 vom Handler bzw. nicht sichtbar), kein 500 (Task 3).

---

## File Structure

- Modify `internal/web/view_rights.go`: `viewRights`, `involvedSource`, `canViewRec`, `canViewRecAs`, `mayViewAny`, `viewFilter`-Pfad für Projekte/KVP unverändert.
- Create `internal/web/view_sql.go`: `viewVisibleSQL`, `viewListScope` (Abfrage-Baustein für Listen; eine Verantwortung).
- Modify `internal/web/dept_scope.go`: beide Middleware-Schichten, `apiListModules`.
- Modify `internal/web/record_links.go`: `historyModules` (Störung, Ticket, Aufgabe, Wartung), `canViewRecord`.
- Modify `internal/web/handler.go` (`Faults`, `Tickets`, `FaultDetail`, `TicketDetail`), `tasks_handler.go`, Wartungsseiten, `work_frame.go`/`work_brief.go`/`work_move.go`, Listen-Export (`list_block.go`, Aufrufer): Listenabfragen.
- Tests: `internal/web/view_rights_vorgaenge_test.go` (Regel, ohne Datenbank), `internal/web/view_sql_integration_test.go` (`//go:build integration`), `internal/web/view_wachter_test.go` (Wächter 1–3).
- Create `deploy/lab/ansicht/pruefbericht.sql` (Prüfabfrage aus Spec Abschnitt 5, nur lesend).

---

### Task 1: Regel erweitern – `canViewRec` für Störung, Ticket, Aufgabe, Wartung

**Files:**
- Modify: `internal/web/view_rights.go`
- Test: `internal/web/view_rights_vorgaenge_test.go`

**Interfaces:**
- Consumes: `h.viewMode(r, perm) (all bool, depts []string, useRBAC bool)`, `h.viewDepartments(ctx, refType, id)`, `h.hasPermIn(r, perm, depts)`, `scopeTables[refType].people`, `refAlias`.
- Produces: `viewRights` mit den Schlüsseln `fault`, `ticket`, `task`, `maintenance_task`, `maintenance_plan`; `func viewPerms(refType string) []string` (Ansehen-Recht zuerst, danach `*.resolve`, `*.edit`, `*.admin` der Art; Rüstzeiten/Stillstände nicht in diesem Paket); `involvedSource` kennt die neuen Arten; `canViewRec`/`canViewRecAs`/`mayViewAny` werten alle Rechte aus `viewPerms`.

- [ ] **Step 1: Failing test** `TestCanViewRecVorgaenge` als Tabellentest (Test-Hooks `hasPermHook`, `viewDeptErr` und die vorhandenen Test-Muster aus `view_rights_test.go` nutzen). Fälle mit erwartetem Ergebnis: Recht überall → ja; Recht nur A, Vorgang in A → ja; nur A, Vorgang in B → nein; nur A, Vorgang ohne Anlage → ja; kein Recht, aber `*.edit` in A, Vorgang in A → ja; nur `*.admin` → ja; kein Recht, beteiligt → ja; kein Recht, nicht beteiligt → nein; Verbot `granted=false` an der Person, nicht beteiligt → nein; `viewDeptErr` gesetzt, nicht beteiligt → nein (nie „alles“); ungültige UUID → nein. Je Fall für alle fünf Arten (Schleife).
- [ ] **Step 2:** `go test ./internal/web -run TestCanViewRecVorgaenge -count=1` → FAIL (Typ gilt heute als „immer ja“).
- [ ] **Step 3: Implementieren.** `viewRights` um `fault: "faults.view"`, `ticket: "tickets.view"`, `task: "tasks.view"`, `maintenance_task`/`maintenance_plan: "maintenance.view"` erweitern (Konstanten wie `permProjectsView`). `involvedSource` liefert für diese Arten `scopeTables[t].table`, `.people`. In `canViewRec`/`canViewRecAs`/`mayViewAny`/`viewMode`-Aufrufen die Liste `viewPerms(refType)` durchgehen: die erste Berechtigung, die überall oder in einer Abteilung des Vorgangs gilt, genügt; Projekt/KVP behalten genau ihr heutiges Verhalten (`viewPerms` liefert dort nur das Ansehen-Recht). Verbot an der Person: `rbac.Scope` liefert es bereits als „kein Recht“; nicht umgehen.
- [ ] **Step 4:** Test aus Step 1 und `go test ./internal/web -run 'View|Scope' -count=1` → PASS.
- [ ] **Step 5: Commit** `git add internal/web/view_rights.go internal/web/view_rights_vorgaenge_test.go && git commit -m "Ansichtsrechte: Regel für Störung, Ticket, Aufgabe und Wartung (0.82.121)"`

### Task 2: Abfrage-Baustein `viewVisibleSQL`

**Files:**
- Create: `internal/web/view_sql.go`
- Test: `internal/web/view_sql_integration_test.go` (`//go:build integration`)

**Interfaces:**
- Consumes: `canViewRec` aus Task 1 (als Referenz im Test), `scopeTables`, `recordDeptSource`, `deptScopeForErr`.
- Produces: `func (h *Handler) viewListScope(r *http.Request, refType string, firstParam int) (cond string, args []any, err error)` und `func viewVisibleSQL(refType, alias string, pUser, pAll, pDepts int) string`. `cond` ist eine mit `AND` anhängbare Bedingung („Vorgang unter `alias` ist sichtbar“); bei „Recht überall und Rolle ohne Abteilung“ ist `cond` leer (kein Aufwand); bei einem Fehler `err != nil` und Aufrufer zeigen nichts. Parameter: `pUser` (Benutzer-ID), `pAll` (bool: Recht überall), `pDepts` (Abteilungen des Rechts als `text[]`); die Rollen-Abteilung behandelt weiter `scopeSQL` (beide Bedingungen werden mit AND verbunden).

- [ ] **Step 1: Failing Integrationstest** `TestViewVisibleSQLMatchesCanViewRec`: in der Labor-Datenbank je Art Vorgänge anlegen (Anlage in A, Anlage in B, Anlage ohne Abteilung, ohne Anlage, Gruppe in B + Anlage in A, beteiligt/unbeteiligt) und für Personen (Recht überall, nur A, nur B, kein Recht + beteiligt, kein Recht) prüfen: die Menge aus `SELECT id FROM <tabelle> r WHERE <cond>` ist genau die Menge, für die `canViewRec` wahr ist. Zweiter Test `TestViewListScopeDBError`: bei `h.viewDeptErr` liefert `viewListScope` einen Fehler.
- [ ] **Step 2:** `go test -tags integration ./internal/web -run 'TestViewVisibleSQL|TestViewListScope' -count=1` → FAIL (Funktion fehlt).
- [ ] **Step 3: Implementieren** in `view_sql.go`: `viewVisibleSQL` baut aus `scopeTables[refType].people` (über `scopePeople`) und der Abteilungsquelle (`recordDeptSource`: Anlage über `infrastructure_department`, Gruppe über `user_groups.department_id`) die Bedingung: Recht überall ODER (Vorgang ohne Abteilung UND Recht irgendwo) ODER Abteilung des Vorgangs in `pDepts` ODER beteiligt. Die Abteilungen des Rechts einmal je Anfrage über `rbac.Scope` für jedes Recht aus `viewPerms` bestimmen und vereinigen (Unterabteilungen sind schon enthalten). Ohne Anlagen-Abteilung zählt „irgendwo“ = `len(depts) > 0 || all`.
- [ ] **Step 4:** Tests → PASS.
- [ ] **Step 5: Commit** `git commit -am "Ansichtsrechte: Abfrage-Baustein für Listen"` (Dateien mit `git add` nennen).

### Task 3: Einzelwege – Detail, Kurzansicht, Druck, Historie, Anhänge, `/api/v1`

**Files:**
- Modify: `internal/web/dept_scope.go` (`DepartmentScopeMiddleware`, `APIDepartmentScope`), `internal/web/record_links.go` (`historyModules`, `canViewRecord`), Handler von `/api/v1/attachments/{id}` und `/api/v1/time/{id}` (Datei per `Grep` auffinden; sie prüfen die Abteilung des Vorgangs nicht).
- Test: `internal/web/view_wege_integration_test.go` (`//go:build integration`)

**Interfaces:**
- Consumes: `canViewRec(r, refType, id) bool` (Task 1); `scopeTarget(path) (refType, id string, ok bool)`.
- Produces: jede Route mit Pfad aus `scopePaths` für `fault`, `ticket`, `task`, `maintenance_task`, `maintenance_plan` antwortet ohne Sicht mit 403 (Web: `http.Error` „Kein Zugriff“; API: JSON `{"success":false,"error":"Kein Zugriff"}`); Historie/Kommentare/Verknüpfungen (`/records/{fields,links,history,…}/<art>/<id>`) und Anhänge folgen derselben Regel.

- [ ] **Step 1: Failing Tests** je Weg mit zwei Personen (Recht nur A, Vorgang in B) und drei Arten mindestens: `GET /faults/{id}` → 403; `GET /work/fault/{id}/brief` → 403; `GET /faults/{id}?print=1` → 403; `GET /records/history/fault/{id}` → 403; `GET /api/v1/faults/{id}` → 403; Liste `/api/v1/faults` enthält die Kennung nicht; `/api/v1/attachments/{id}` und `/api/v1/time/{id}` eines Vorgangs in B → 403. Gegenprobe: zugewiesene Person ohne Recht → 200; Person mit Recht in A → 200. Unbekannte UUID → bisheriges Verhalten (404 durch den Handler).
- [ ] **Step 2:** `go test -tags integration ./internal/web -run TestViewWege -count=1` → FAIL.
- [ ] **Step 3: Implementieren.** `DepartmentScopeMiddleware`: nach der Rollen-Abteilung für Arten aus `viewRights` zusätzlich `canViewRec`; unbekannte IDs weiter an den Handler. `APIDepartmentScope`: `viewType` nicht mehr nur für `project`, sondern für jede Art aus `viewRights` (Einzel- und Listenweg, Liste mit `filterJSONFunc` nur als Übergang – die Quelle selbst wird in Task 4 gefiltert); `s == nil && viewType == ""`-Kurzschluss bleibt für Arten ohne Ansichtsrecht. `historyModules`: `historyLogin` für fault/ticket/task/maintenance_task durch `historyViewRight(key)` ersetzen; `canViewRecord`: Zweig `viewRights` gilt jetzt auch für die neuen Arten (Ersatz der Zeile `hasPerm(ViewPerm) || hasPerm(EditPerm)` für diese Arten). Die beiden API-Anhangs-/Zeit-Handler prüfen die Abteilung des Vorgangs über `recordInScope` + `canViewRec` (bzw. ihr Gate in `gateRules`).
- [ ] **Step 4:** Tests → PASS; `go test ./internal/web -run 'TestDetailPrintRoutesRegistered|TestClassicWorkContentUnchanged' -count=1` → PASS.
- [ ] **Step 5: Commit** (Dateien nennen) „Ansichtsrechte: Einzelwege und Schnittstelle“.

### Task 4: Listen, Baum, Board, CSV, Zahlen

**Files:**
- Modify: Listenabfragen von `Faults`/`Tickets` (`handler.go`), `TasksPage` (`tasks_handler.go`), Wartungsliste, `workTreeFor` (`work_frame.go`), Board (`work_move.go`/Board-Handler), CSV/Druck der Liste (`list_block.go`-Aufrufer), Kachel-/Reiterzahlen (`hiddenCategoryCounts`, Statistik der Arten), `apiListModules`-Weg in `dept_scope.go`.
- Test: `internal/web/view_listen_integration_test.go` (`//go:build integration`), Zeitmessung `TestViewListPerfFaults` (nur mit `PDH_PERF=1`).

**Interfaces:**
- Consumes: `viewListScope` (Task 2); bisherige `scopeSQL`/`allowedIDsFor`.
- Produces: jede Liste, jeder Baum, jedes Board, jeder Export und jede Zahl der vier Arten nutzt `viewListScope` als Bedingung der Hauptabfrage (kein `allowedIDsFor`-Nachfiltern); bei `err != nil` leere Liste, Meldung „Die Liste konnte nicht geladen werden.“ und Protokolleintrag.

- [ ] **Step 1: Failing Tests:** Person mit Recht nur A, Vorgänge in A und B: Seiten `/faults`, `/tickets`, `/tasks`, `/maintenance`, Baum (`?tab=items`), Board, CSV-Export, Druckliste und Zahlen auf Kacheln/Reitern zeigen und zählen nur A (Titel von B im HTML nicht vorhanden; Zahl = Zahl der Zeilen). Gegenprobe: nur beteiligt → die zugewiesenen Zeilen. `viewListScope`-Fehler (`viewDeptErr`) → Liste leer, kein Titel aus B. `TestViewListPerfFaults`: 50 000 Störungen angelegt, Seite 1 der Liste unter 500 ms.
- [ ] **Step 2:** Tests → FAIL.
- [ ] **Step 3: Implementieren.** In jeder Fundstelle (per `Grep` nach `scopeAllowedIDs`, `scopeSQL`, `allowedIDsFor` für die vier Arten) die Bedingung aus `viewListScope` zur Abfrage fügen und das Nachfiltern entfernen; `workTreeFor` bekommt seine Karten aus denselben gefilterten Abfragen (`workTreeInput` ändert sich nicht). Zahlen (Kacheln, Reiter, Kategorien) mit derselben Bedingung zählen. Die Listen-Filterung in `APIDepartmentScope` (Task 3) bleibt als zweite Sicherung.
- [ ] **Step 4:** Tests → PASS; Zeitmessung vor (Wert aus `main` notieren) und nach dem Umbau in der Commit-Nachricht festhalten.
- [ ] **Step 5: Commit** „Ansichtsrechte: Listen, Baum, Board, Export und Zahlen mit der Regel in der Abfrage“.

### Task 5: Wächter 1–3

**Files:**
- Create: `internal/web/view_wachter_test.go`

**Interfaces:**
- Consumes: `viewRights`, `scopeTables`, `scopePaths`, `pageTemplateOf`/Routenregister aus `page_templates_test.go`.

- [ ] **Step 1: Tests schreiben** (sie müssen gleich grün sein, sonst Lücke melden): `TestViewRightsCoverScopeTables` – jede Art aus `scopeTables`, die eine Vorgangsart ist (fault, ticket, task, maintenance_task, maintenance_plan, setupRef, „downtime“, project, kvp), steht in `viewRights` oder in einer ausdrücklichen Ausnahmeliste (`setupRef`, `downtime` mit Verweis auf Teilpaket 3); `TestReadRoutesCallViewCheck` – jede GET-Route aus dem Routenregister, deren Pfad zu einem `scopePaths`-Eintrag einer Art aus `viewRights` passt, läuft in der Prüfung durch `DepartmentScopeMiddleware` (Test ruft die Middleware je Pfadmuster mit einer Person ohne Recht und erwartet 403); `TestNoFailOpenHelpersOnViewPaths` – Quelltextsuche: `view_rights.go` und `view_sql.go` enthalten weder `recordDepartments(` noch `deptScopeFor(` (nur die `…Err`-Gegenstücke).
- [ ] **Step 2:** `go test ./internal/web -run 'TestViewRightsCover|TestReadRoutesCall|TestNoFailOpen' -count=1` → PASS.
- [ ] **Step 3: Commit** „Ansichtsrechte: Wächter 1–3“.

### Task 6: Handbuch, Änderungsprotokoll, Version, Prüfbericht, Gesamtlauf

**Files:**
- Modify: `web/templates/help.gohtml` (Kapitel „Administration“: Abschnitt „Rechte je Abteilung“ um das Ansehen ergänzen, „So geht's“ „Ein Team soll nur seine Störungen sehen“; Kapitel der Vorgangsarten: Satz „Sie sehen Vorgänge, für die Sie das Ansichtsrecht haben oder an denen Sie beteiligt sind.“), `CHANGELOG.md` (`### Sicherheit`, ein Satz je Punkt), `VERSION` (vorläufig 0.82.121), `AGENTS.md` (Eintrag Offene Punkte).
- Create: `deploy/lab/ansicht/pruefbericht.sql` (die beiden Abfragen aus Spec Abschnitt 5, nur lesend, mit Kopfkommentar „vor dem Einspielen auf dem produktiven Testserver ausführen und dem Anwender vorlegen“).

- [ ] **Step 1:** Texte schreiben (Anwendersprache, kurze Sätze); Hinweis im Handbuch: Rolle mit Abteilung begrenzt zusätzlich; für „Recht in anderer Abteilung als die Rolle“ die Rolle ohne Abteilung anlegen.
- [ ] **Step 2:** `go vet ./...` und `go test ./...` (Git Bash, Labor-Datenbank) sowie `go test -tags integration ./internal/web -count=1`; erwartet: grün bis auf die in AGENTS.md genannten bekannten roten; `TestHelpCoversAllPages`, `TestChangelogMatchesVersion`, `TestClassicWorkContentUnchanged` grün.
- [ ] **Step 3:** Schlussprüfung vorbereiten: Prüfabfrage gegen die Labor-Datenbank laufen lassen und das Ergebnis in den Merge-Text legen (Rollen ohne Ansichtsrecht je Art, auf Abteilungen begrenzte Ansichtsrechte).
- [ ] **Step 4: Commit** „Ansichtsrechte Teilpaket 1: Handbuch, Änderungsprotokoll, Prüfbericht (0.82.121)“.
