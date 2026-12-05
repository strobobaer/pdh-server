# Teil B1: Projektmodus – Grundlage und Weboberfläche – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Anlagen im Bau und Neuanschaffungen sind nur für die Mitglieder ihres Projekts zugänglich: Projekte bekommen eine Mitgliederliste; eine zentrale Sperre blendet Anlagen im Bau samt Unteranlagen, Vorgängen und Prüfpflichten in der Weboberfläche für alle anderen aus – sichtbar bleibt nur der oberste Knoten, ausgegraut mit „Im Bau“. Das Sonderrecht `infrastructure.construction` hebt die Sperre auf, „Investitionen“ `infrastructure.invest` hebt für Mitglieder die Abteilungsgrenze auf. Der Schalter zum Einschalten ist gebaut, bleibt aber bis B2 verborgen.

**Architecture:** Ein Schnappschuss je Server (`construction_sight.go`, 30 s) hält alle Anlagen im Bau mit Projekt, oberstem Knoten und Abteilung sowie die Personen je Projekt (Sicht `project_people`). Daraus entsteht je Person eine Sicht (gesperrt / Mitglied / Abteilungsgrenze offen). Die Sicht steckt **im vorhandenen Abteilungs-Scope** (`deptScope`, `dept_scope.go`): `deptScopeFor` liefert nicht mehr `nil`, sobald für die Person eine Anlage gesperrt ist, und `sightSQL` (ersetzt `scopeSQL`) hängt die Sperre an jede Listenabfrage. Datensatz-Rechte laufen über eine Stelle (`recordPermFor`, genutzt von `hasPermRec` und `PermissionGateMiddleware`). Die Anlage selbst sperrt eine Middleware für `/infrastructure/{id}…` und `/a/{id}` (Hinweisseite), neue Zuordnungen ein Schreibnetz für Felder wie `infrastructure_id`. Statische Wächter verhindern, dass eine Abfrage an der Regel vorbeigeht.

**Tech Stack:** Go, chi, pgx (PostgreSQL), html/template + htmx, Rechte über `internal/core/rbac`.

**Spec:** `docs/superpowers/specs/2026-12-05-projektmodus-pflichtenhefte-design.md` (Abschnitte 2, 3 Teil 2 Weg 2a, 4.1 „Migration 255“, 4.2, 4.3, 4.4, 4.5 oberer Teil, 4.8, 5 Punkt B1, 6 Entscheidungen 1–3). Teil A ist gebaut (0.82.111, Migration 254); dieser Plan gilt dem nächsten Teil **B1**, wie der Entwurf ihn schneidet.

## Global Constraints

- Version vorläufig **0.82.114** (`main` 0.82.112; 0.82.113 geht voraussichtlich an den Bildschirmschoner). Migration vorläufig **257** `257_infra_construction.up.sql` (255 ist vergeben, 256 voraussichtlich Bildschirmschoner). Beim Merge prüfen und umstellen (Aufgabe 12). Eintrag in `migrations/checksums.txt` mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- Datenmodell (Entwurf 4.1): `infrastructure.construction_project_id UUID REFERENCES projects(id) ON DELETE RESTRICT` (gesetzt = im Bau), `construction_since TIMESTAMPTZ`, `construction_by UUID REFERENCES users(id) ON DELETE SET NULL`; Tabelle `project_members (project_id, user_id, added_by, added_at, PRIMARY KEY (project_id, user_id))`, `project_id` und `user_id` mit `ON DELETE CASCADE`; Sicht `project_people (project_id, user_id)` = Mitgliederliste ∪ verantwortlich ∪ zugewiesen ∪ angelegt ∪ Mitglieder der zugewiesenen Gruppe; Sicht `infrastructure_construction (infrastructure_id, project_id, root_id)` rekursiv wie `infrastructure_department`, Tiefe ≤ 50.
- Rechte (Kategorie **„Infrastruktur & Anlagen“**, per Migration nur an Rolle `admin`, `department_id IS NULL`): `infrastructure.construction` „Anlagen im Bau – Sonderrecht“ (ohne Mitgliedschaft ansehen und bearbeiten, Projektmodus schalten, Mitglieder pflegen); `infrastructure.invest` „Investitionen: Anlagen im Bau als Mitglied abteilungsübergreifend bearbeiten“. `infrastructure.admin` schließt beide ein (`rbac.AreaAdminKey`).
- Wer was darf (Entwurf 4.2): Mitglied **mit** `infrastructure.invest` (in der Abteilung der Anlage oder überall) – an der Anlage gilt keine Abteilungsgrenze; Mitglied **ohne** – sieht Anlage und Vorgänge, bearbeitet im Rahmen seiner Rechte und Abteilung; **Sonderrecht** ohne Mitgliedschaft – wie ohne Projektmodus; alle anderen (auch mit Rechten überall, auch bisher Beteiligte) – nur der oberste Knoten, ausgegraut „Im Bau“. Das Sonderrecht ersetzt keine Fachrechte.
- Sperre bei jedem Fehler: **gesperrt**, nie offen.
- Texte: Schild „Im Bau“; Ablehnung „Kein Zugriff: Die Anlage ist im Bau – Zugang nur für Projektmitglieder.“; Hinweisseite „Diese Anlage ist im Bau. Zugang haben nur die Mitglieder des Projekts „…“. Ansprechperson: …“.
- Darstellung (Entwurf 4.5): Nicht-Mitglied – Zeile 45 % Deckkraft, Schrift `--muted`, Schild schräg (−8°), `--fs-xs`, gestrichelter Rand `--border`; Mitglied – volle Deckkraft, Schild `--warn-soft` / `--warn`; Hinweisseite mit diagonalem Wasserzeichen „IM BAU“, Deckkraft ~8 %, `--text`, `aria-hidden`; Zeile `aria-label="… – im Bau, kein Zugang"`. Nur Werte aus `web/static/ui/tokens.css`, Regeln in `web/static/ui/pdh.css`; `TestColorLiteralsRatchet` darf nicht steigen; klassischer Rahmen für Anlagen ohne Projekt unverändert (`TestClassicWorkContentUnchanged`).
- Der Schalter (Einschalten beim Anlegen, Karte „Projektmodus“, Vorschau, Beenden) wirkt nur mit `Handler.constructionSwitch == true` (Umgebungsvariable `PDH_CONSTRUCTION_PREVIEW=1`, sonst 404 und nicht angezeigt). Mitgliederliste am Projekt ist sofort sichtbar.
- Spiegelserver: lesen nach denselben Regeln; Schalten und Mitglieder nur am aktiven Server (`h.mirrorGate`).
- Tests in Git Bash; Integrationstests mit `-tags integration` und `PDH_TEST_DSN` (Labor-Datenbank).

## Review Focus

- Person mit Rechten **überall** (heute `deptScopeFor == nil`): Störungsliste, Widget-Zähler, Kalender und Planer enthalten keine Vorgänge einer Unteranlage im Bau (Test in Aufgabe 3 und 11).
- Bisher **zugewiesene** Nicht-Mitglied-Person öffnet die Störung an einer Unteranlage im Bau per Adresse, über `POST /tickets/{id}/status-web` und über `/api/v1/faults/{id}` → 403 mit „Anlage im Bau“, nichts geändert (Test in Aufgabe 4).
- Schnappschuss lässt sich nicht laden und es gibt keinen früheren → jede Anlage gilt als gesperrt, `sightSQL` liefert `infrastructure_id IS NULL` (Test in Aufgabe 2).
- Neue Störung mit `infrastructure_id` einer Unteranlage im Bau als Formular, als JSON und als multipart (mit Foto) → 403, kein Datensatz (Test in Aufgabe 5).
- Mitglied **mit** „Investitionen“ bearbeitet eine Störung an der Anlage im Bau einer fremden Abteilung → erlaubt; ohne → abgelehnt; nach dem Entfernen aus der Mitgliederliste am selben Server sofort 403 (Test in Aufgabe 4 und 8).

## Dateistruktur

- Neu: `migrations/257_infra_construction.up.sql`; `internal/web/construction_sight.go` (Schnappschuss, Sicht), `construction_guard.go` (Middleware, Schreibnetz, Hinweisseite), `construction_switch.go` (Schalten, verborgen), `project_members.go`, `construction_notify.go`; `web/templates/infra_construction.gohtml`; `internal/web/testdata/construction_allow.txt` (Ausnahmeliste der Wächter mit Grund je Zeile); Tests `construction_*_test.go`.
- Geändert: `dept_scope.go` (`deptScope`, `sightSQL`, `idSight`), `perm_gate.go` (`hasPermRec`, Gate, `recordInvolvedErr`), `view_rights.go` (`canViewRec`, `involvedSource`), `infra_web.go` (`infraTreeFor`, Detail-Kinder, Anlegen), `tree_move.go`, `palette.go`, `asset_info.go` (Etiketten), `infra_records.go`, `infra_history.go`, `infra_obligation_sight.go`, `projects_handler.go`, `work_board.go`, `copilot_data.go`, die 11 Dateien mit `scopeSQL`, `record_created.go`, `pdh_system.go`, `broker.go`, `maintenance_notify.go`, `infra_obligations.go`, `push.go`, `handler.go` (Routen, Middleware), `cmd/server/main.go` (Schreibnetz, Hook), `internal/core/infrastructure/infrastructure.go` (Feld, Hook), Vorlagen `infrastructure.gohtml`, `infra_detail.gohtml`, `project_detail.gohtml`, `widgets/work_tree.gohtml`, `web/static/ui/pdh.css`, `web/static/ui/pdh-app.js`.

---

### Aufgabe 1: Migration 257 und Rechte

**Files:**
- Create: `migrations/257_infra_construction.up.sql`
- Modify: `migrations/checksums.txt`
- Test: `internal/web/construction_migration_integration_test.go`

**Interfaces:**
- Consumes: `infrastructure`, `projects` (038, 083, 085), `user_group_members`, `infrastructure_department` (087), `role_permissions.department_id` (147).
- Produces: Spalten und Tabelle wie in Global Constraints, dazu `CHECK ((construction_project_id IS NULL) = (construction_since IS NULL))`, Teilindex `infrastructure (construction_project_id) WHERE construction_project_id IS NOT NULL`; Sichten `project_people`, `infrastructure_construction` (nächster Knoten mit Projekt gewinnt; `root_id` = dieser Knoten); Auslöserfunktion `pdh_infra_construction_check()` `BEFORE INSERT OR UPDATE OF construction_project_id, parent_id ON infrastructure`: Ein Kennzeichen darf weder über noch unter einem anderen Kennzeichen liegen (auch nicht desselben Projekts) – sonst `RAISE EXCEPTION 'Anlage im Bau: Darüber oder darunter ist schon eine Anlage im Bau.'` (SQLSTATE `P0001`, kommt in Go als `database.Refusal`); zwei Rechte samt Vergabe an `admin`.

- [ ] **Step 1: Write the failing test** `TestConstructionMigration`:
  - Halle › Linie › Presse; `UPDATE infrastructure SET construction_project_id=P, construction_since=NOW() WHERE id=Linie` gelingt; `infrastructure_construction` liefert für Linie und Presse `(P, root=Linie)`, für Halle nichts.
  - Kennzeichen an Presse (gleiches oder anderes Projekt) → `P0001`; Halle mit Kennzeichen unter eine Anlage im Bau hängen → `P0001`; `construction_since` ohne Projekt → `23514`.
  - `DELETE FROM projects WHERE id=P` → `23503`.
  - `project_people` für P enthält: Eintrag aus `project_members`, `responsible_to`, `assigned_to`, `created_by` und ein Mitglied der Gruppe `assigned_group_id`, jede Person genau einmal.
  - Beide Rechte haben `category = 'Infrastruktur & Anlagen'`; Rolle `admin` hat beide mit `department_id IS NULL`; keine andere Rolle hat sie.
- [ ] **Step 2: Run test to verify it fails**
  Run: `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionMigration` – Expected: FAIL (Spalte fehlt).
- [ ] **Step 3: Write the migration** mit Kopfkommentar (Zweck, vorläufige Version, Entscheidungen 1–3 vom 05.12.2026, „Schalter erst mit B2 sichtbar“). Rechte mit `ON CONFLICT (key) DO NOTHING`, Vergabe mit `ON CONFLICT (role_id, permission_id) DO NOTHING`.
- [ ] **Step 4: Checksumme** – `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`, danach ohne Variable – Expected: PASS.
- [ ] **Step 5: Run test to verify it passes** (Befehl wie Step 2) – Expected: PASS.
- [ ] **Step 6: Commit** – `git commit -m "Projektmodus: Anlagen im Bau, Projektmitglieder, Rechte Sonderrecht und Investitionen (Migration 257)"`

### Aufgabe 2: Schnappschuss und Sicht je Person

**Files:**
- Create: `internal/web/construction_sight.go`
- Modify: `internal/web/handler.go` (Feld am `Handler`)
- Test: `internal/web/construction_sight_test.go`

**Interfaces:**
- Consumes: Sichten aus Aufgabe 1; `h.rbac.HasPermissionInDepartment(uid, role, perm, depts)`.
- Produces:
  - `const permConstruction = "infrastructure.construction"`, `const permInvest = "infrastructure.invest"`, `const msgConstructionLocked = "Kein Zugriff: Die Anlage ist im Bau – Zugang nur für Projektmitglieder."`.
  - `type constructionInfo struct{ ProjectID, RootID, DeptID string }`; `type constructionSnapshot struct { Infra map[string]constructionInfo; People map[string]map[string]bool; Lead, Name map[string]string }` (`Lead` = `responsible_to`, sonst `created_by`).
  - `type constructionCache struct { mu sync.Mutex; snap *constructionSnapshot; at time.Time; load func(context.Context) (*constructionSnapshot, error) }`, Feld `Handler.construction *constructionCache` (in `NewHandler` mit `load = h.loadConstructionSnapshot`), Feld `Handler.constructionSwitch bool`.
  - `func (h *Handler) loadConstructionSnapshot(ctx context.Context) (*constructionSnapshot, error)` – zwei Abfragen (`infrastructure_construction` LEFT JOIN `infrastructure_department`; `project_people` und `projects` nur für Projekte mit Anlagen im Bau).
  - `func (h *Handler) constructionSnap(ctx context.Context) (*constructionSnapshot, error)` – höchstens 30 s alt; Ladefehler mit früherem Stand: früherer Stand + Protokollzeile; ohne früheren Stand: Fehler.
  - `func (h *Handler) forgetConstruction()`.
  - `type constructionSight struct { Blocked, Member, Open map[string]bool; Root map[string]string; Broken bool }`; `func (c constructionSight) Locked(infraID string) bool` (`""` nie, sonst `Broken || Blocked[id]`); `func (c constructionSight) Active() bool` (`Broken || len(Blocked) > 0`).
  - `func constructionSightFrom(snap *constructionSnapshot, uid string, may func(perm, dept string) bool) constructionSight` – rein: je Anlage im Bau `member := People[proj][uid]`; `!member && !may(permConstruction, dept)` → `Blocked`; `member` → `Member`; `member && may(permInvest, dept)` → `Open`; `Root` für alle. `may(perm, "")` heißt „irgendwo“.
  - `func (h *Handler) constructionSightFor(ctx context.Context, uid, role string) constructionSight` (Fehler ⇒ `Broken`), `func (h *Handler) constructionSight(r *http.Request) constructionSight` (angemeldete Person; ohne Person: alle Anlagen im Bau gesperrt).

- [ ] **Step 1: Write the failing tests**
  - `TestConstructionSightFrom` (Tabelle): Nicht-Mitglied ohne Rechte → Linie und Presse in `Blocked`; Mitglied → `Member`, nicht `Blocked`, nicht `Open`; Mitglied + `invest` in der Abteilung der Anlage → `Open`; Mitglied + `invest` nur in einer anderen Abteilung → nicht `Open`; Sonderrecht in der Abteilung der Anlage → weder `Blocked` noch `Member`; Sonderrecht in anderer Abteilung → `Blocked`; `Root["Presse"] == "Linie"`.
  - `TestConstructionFailsClosed`: Lader liefert Fehler ohne früheren Stand → `Broken`, `Locked("x")`, nicht `Locked("")`; mit früherem Stand → früherer Stand gilt; nach `forgetConstruction()` wird neu geladen (Zähler am Lader).
  - `TestConstructionSnapCache`: zweiter Aufruf innerhalb 30 s lädt nicht neu (Uhr als Feld `now func() time.Time` am Cache).
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run 'TestConstructionSight|TestConstructionFails|TestConstructionSnap'` – Expected: FAIL (undefined).
- [ ] **Step 3: Implement** wie Interfaces.
- [ ] **Step 4: Run tests to verify they pass** – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Schnappschuss der Anlagen im Bau und Sicht je Person (gesperrt bei Fehlern)"`

### Aufgabe 3: Zentrale Sichtregel in allen Listen (`sightSQL`)

**Files:**
- Modify: `internal/web/dept_scope.go`; mechanisch alle Aufrufer von `scopeSQL` (`app_scan.go`, `app_work.go`, `asset_info.go`, `calendar_board.go`, `copilot_data.go`, `dashboard_widgets.go`, `palette.go`, `part_booking.go`, `planner_maint.go`, `zeit_ziele.go`), `scopeCond` (`work_board.go`, `copilot_data.go:802`), Aufrufer von `scopeAllowedIDs`/`allowedIDsFor` (`assignment_new.go`, `copilot_suggest.go`, `energy_meters.go`, `esppdh.go`, `it_perm.go`, `maintenance_visits.go`, `maintenance_web.go`, `projects_handler.go`, `work_board.go`, `work_peek.go`, `global_dashboard.go`), `infra_records.go:219`, `infra_history.go:592`
- Create: `internal/web/testdata/construction_allow.txt`
- Test: `internal/web/sight_sql_test.go`, `internal/web/sight_sql_integration_test.go`

**Interfaces:**
- Consumes: `constructionSightFor` (Aufgabe 2).
- Produces:
  - `type deptScope struct { UserID string; Departments []string; All bool; Blocked, Member []string; Broken bool }` – `All`: keine Abteilungsgrenze. `deptScopeForErr` setzt die Felder aus Abteilung **und** Sicht (`Blocked`/`Member` sortiert); Ergebnis `nil` nur, wenn `All` und weder `Blocked` noch `Broken`. Ein Fehler der Abteilungsabfrage bleibt wie bisher offen (Bestand), die Sperre nie.
  - `func sightSQL(s *deptScope, refType, alias string, n int) (string, []any)` (ersetzt `scopeSQL`, das entfällt) und `func sightCond(s *deptScope, refType, alias string, n int) (string, []any)` (ohne `" AND "`; ersetzt `scopeCond`/`scopeWhere`). Bedingung: `(<Abteilung wie bisher, bei All weggelassen> OR <alias>.infrastructure_id = ANY($m::uuid[])) AND (<alias>.infrastructure_id IS NULL OR <alias>.infrastructure_id <> ALL($b::uuid[]))`; `Broken` ⇒ zweiter Teil `<alias>.infrastructure_id IS NULL`. Für `refType == "project"` entfällt der Sperrteil (Festlegung 3). **Nur benutzte Platzhalter**, fortlaufend ab `$n+1`, Argumente in derselben Reihenfolge.
  - `type idSight struct{ allow, deny map[string]bool }`, `func (s *idSight) OK(id string) bool` (`nil` = alles), `func (s *idSight) SQL(col string, args *[]any) string` (`" AND col = ANY($k)"` bzw. `" AND NOT (col = ANY($k))"`). `allowedIDsFor`/`scopeAllowedIDs` liefern `*idSight`: mit Abteilungsgrenze `allow`, bei `All` nur `deny` (Vorgänge an gesperrten Anlagen) – so lädt eine Person mit Rechten überall nicht alle Kennungen. `filterScoped`, `workScopeCond` und `APIDepartmentScope` nutzen `OK`/`SQL`.
  - `recordInScopeErr` nutzt `sightCond`; neue Funktion `func (h *Handler) recordLockedBySight(ctx context.Context, s *deptScope, refType, id string) (bool, error)` für die Meldung.

- [ ] **Step 1: Write the failing tests**
  - `TestSightSQLPlaceholders`: für die Fälle „nur Abteilung“, „nur Sperre (All)“, „Abteilung + Sperre + Mitglied“, „Broken“, „project + Sperre“ und `n` ∈ {0, 3}: Zahl verschiedener `$k` = `len(args)`, fortlaufend ab `n+1`; `project` enthält kein `<> ALL`; `Broken` enthält `infrastructure_id IS NULL`.
  - `TestSightSQLEverywhere` (statisch, Muster `TestNoUTCDayTruncate`): in `internal/web/*.go` ohne Tests kommt `scopeSQL(` nicht vor; `scopeCond(`, `scopeWhere(` und Lesen von `.Departments` eines `deptScope` nur in `dept_scope.go`; jede Datei mit `infrastructure_department` in einem SQL-Text steht in `testdata/construction_allow.txt` mit Grund oder nutzt `sightSQL`/`sightCond`. Erste Fassung der Liste: `app_assets.go`, `app_scan.go` („App: B2“), `movement_ref.go`, `stock_scope.go`, `stock_movements_list.go`, `material_book.go`, `parts.go` („Lager: B2“), `mcp_io.go`, `mcp_syncmap.go`, `sync_mapentries.go`, `copilot_data.go` („Messwerte, KI-Zugang, Abgleich: B2“), `terminal_*.go`, `leitstand_boards.go` („Terminals, Leitstand: B2“), `perm_gate.go`, `view_rights.go`, `it_perm.go`, `time_list.go`, `zeit_ziele.go`, `infra_web.go`, `infra_obligation_sight.go`, `handler.go` („Abteilung eines einzelnen Datensatzes – Sperre über recordPermFor bzw. Middleware“). Neue Dateien fallen auf.
  - `TestSightSQLLists` (Integration): Anlage im Bau (Projekt P) mit Unteranlage, je eine Störung, ein Ticket, eine Aufgabe, ein Wartungsauftrag an der Unteranlage und je einer an einer normalen Anlage. Person mit allen `*.view` überall (Rolle ohne Abteilung) → `scopeAllowedIDs` lässt die vier im Bau nicht durch, die normalen schon; Widget-Zähler (`dashboard_widgets.go` Ticket- und Störungszähler) zählen sie nicht; Mitglied von P mit Rolle in einer anderen Abteilung sieht alle acht; Zugewiesene Nicht-Mitglied-Person sieht die vier nicht.
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run 'TestSightSQL'` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestSightSQLLists` – Expected: FAIL.
- [ ] **Step 3: Implement** – `dept_scope.go` wie Interfaces; alle Aufrufer umstellen (Compiler führt); `infra_records.go` und `infra_history.go` auf `sightCond` statt eigener Abteilungsliste (Mitglieder sehen Vorgänge an der Anlage im Bau auch aus fremder Abteilung).
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `go test ./internal/web` – Expected: PASS (auch `TestDeptScope*`).
- [ ] **Step 5: Commit** – `git commit -m "Rechte: eine Sichtregel für Abteilung und Projektmodus in allen Listen (sightSQL)"`

### Aufgabe 4: Datensatz-Rechte und Pfad-Sperren der Vorgänge

**Files:**
- Modify: `internal/web/perm_gate.go`, `internal/web/view_rights.go`, `internal/web/dept_scope.go` (`DepartmentScopeMiddleware`, `APIDepartmentScope`), Stellen mit `recordDepartments(`+`hasPermIn(`/`HasPermissionInDepartment(` außerhalb von `perm_gate.go`
- Test: `internal/web/construction_perm_test.go`, `internal/web/construction_perm_integration_test.go`

**Interfaces:**
- Consumes: `constructionSightFor`, `msgConstructionLocked`, `recordDeptQuery`.
- Produces:
  - `func (h *Handler) recordScopeErr(ctx context.Context, refType, id string) (depts []string, infraID string, err error)` – eine Abfrage; `infraID` = `id` bei `infrastructure`, sonst `infrastructure_id` der Tabelle aus `scopeTables` (andere Typen: `""`).
  - `func (h *Handler) recordPermFor(ctx context.Context, uid, role, perm, refType, id string) bool` – ist die Sicht nicht `Active()` und gibt es keine Anlage im Bau, genau der bisherige Weg; sonst: Fehler oder `Locked(infraID)` ⇒ `false` (außer `refType == "project"`); `Open[infraID]` ⇒ Abteilungen leer; dann `HasPermissionInDepartment`. `hasPermRec` und `PermissionGateMiddleware` nutzen nur noch diese Funktion.
  - `func (h *Handler) recordLocked(ctx context.Context, uid, role, refType, id string) bool` (Fehler ⇒ `true`). `canViewRec` und `recordInvolvedErr` (Rolle über `users`) liefern bei `recordLocked` `false` – auch für bisher Beteiligte.
  - `DepartmentScopeMiddleware`, `checklistReadDenied` und `APIDepartmentScope`: zuerst `recordLockedBySight` → 403 mit `msgConstructionLocked`, dann wie bisher.
  - Wächter `TestRecordPermThroughSight` (statisch): `recordDepartments(`/`recordDepartmentsErr(` zusammen mit `hasPermIn(`/`HasPermissionInDepartment(` in derselben Funktion nur in `perm_gate.go`, `view_rights.go`, `construction_sight.go` oder mit Zeile in `testdata/construction_allow.txt` (Grund, z. B. „Lagerort: B2“, „nur Anzeige eines Hinweises“). Stellen mit Typ `infrastructure` oder einem Typ aus `scopeTables` werden auf `hasPermRec` umgestellt.

- [ ] **Step 1: Write the failing tests**
  - Unit `TestRecordPermForMatrix` über eine reine Hilfsfunktion `recordPermDecide(cs constructionSight, infraID, refType string, depts []string, scopeErr error, has func(depts []string) bool) bool`: gesperrt → false; `Open` → `has(nil)`; Fehler bei aktiver Sicht → false; `project` an gesperrter Anlage → wie ohne Sperre.
  - `TestRecordPermThroughSight` (statisch, wie oben).
  - Integration `TestConstructionRecordAccess`: Linie (Abteilung A, im Bau, Projekt P) › Presse; Störung S an Presse, zugewiesen an X (kein Mitglied, `faults.edit` überall). X: `GET /faults/S` → 403 mit „Anlage im Bau“; `POST /tickets/T/status-web` (Ticket an Presse) → 403, Status unverändert; `GET /api/v1/faults/S` → 403. Mitglied M1 (Rolle Abteilung B, `faults.edit` in B, mit `infrastructure.invest` überall) → `POST /faults/S/analyze` erlaubt; Mitglied M2 (gleich, ohne `invest`) → 403 „Recht faults.edit fehlt“, aber `GET /faults/S` 200; Sonderrecht-Person ohne Mitgliedschaft mit `faults.edit` überall → erlaubt; Admin → erlaubt. Danach M1 aus `project_members` löschen, `forgetConstruction()` → `GET /faults/S` 403.
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run 'TestRecordPerm'`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionRecordAccess` – Expected: FAIL.
- [ ] **Step 3: Implement** wie Interfaces.
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `go test ./internal/web -run 'TestPermGate|TestHasPermRec|TestCanViewRec'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Vorgänge an Anlagen im Bau nur für Mitglieder, Investitionen ohne Abteilungsgrenze"`

### Aufgabe 5: Anlage selbst – Hinweisseite, QR, Schreibnetz

**Files:**
- Create: `internal/web/construction_guard.go`, `web/templates/infra_construction.gohtml`
- Modify: `internal/web/handler.go` (Middleware neben `DepartmentScopeMiddleware`, Zeile 567), `cmd/server/main.go` (Schreibnetz nach `PermissionGateMiddleware`, Zeile 462), `internal/web/asset_info.go` (`assetLabelItems`), Handler mit `ParseMultipartForm` und Anlagenfeld
- Test: `internal/web/construction_guard_test.go`, `internal/web/construction_guard_integration_test.go`

**Interfaces:**
- Consumes: `constructionSight`, `constructionSnap`, `canViewInfra`, `canViewRec`, `gateDeny`, `frameTemplateName`.
- Produces:
  - `func (h *Handler) ConstructionInfraMiddleware(next http.Handler) http.Handler` für `^/infrastructure/(uuid)(/.*)?$` und `^/a/(uuid)$`: nicht gesperrt → weiter. Gesperrt: `GET` genau `/infrastructure/{id}` bzw. `/a/{id}` (Abfrage-Teil egal) → ist `Root[id] != id` 302 auf denselben Weg mit dem obersten Knoten, sonst Hinweisseite (200); jeder andere Weg (Reiter-Fragmente, `history.csv`, Schreiben) → `gateDeny` 403 mit `msgConstructionLocked`. Ohne `canViewInfra` bei `/infrastructure/…` weiter (der Handler antwortet 403 wie bisher).
  - `type InfraConstructionData struct { BaseData; Name, Path, ProjectName, LeadName string }` (`ProjectName` nur mit `canViewRec(r, "project", P)`), `func (h *Handler) renderConstructionHint(w http.ResponseWriter, r *http.Request, rootID string)` – Seite `infrastructure`, Vorlage per `ParseFiles` wie `InfraDetail`, beide Rahmen; ohne Knöpfe zum Neuanlegen.
  - `func (h *Handler) ConstructionWriteGuard(next http.Handler) http.Handler` – nur Schreibmethoden und nur, wenn die Sicht der Person `Active()`; liest Felder aus urlencoded-Formular und JSON (bis 1 MiB, Körper danach wiederhergestellt; oberste Ebene und Objekte in Arrays der obersten Ebene); `var constructionWriteFields = []string{"infrastructure_id", "infra", "infra_ids", "infraId", "station_infra_id", "infrastructure"}`, dazu `parent_id` auf Wegen unter `/infrastructure` und `/api/v1/infrastructure`; ein gesperrter Wert → 403 mit `msgConstructionLocked`. multipart wird **nicht** gelesen.
  - `func (h *Handler) constructionGuardForm(r *http.Request) error` – dieselbe Prüfung nach `ParseMultipartForm` im Handler.
  - `var constructionWriteFieldsIgnore = map[string]string{"infra_name": "Text", "infrastructure_name": "Text", "infraPath": "Anzeige", "clear_infrastructure": "Ja/Nein"}`.
  - `assetLabelItems` lässt gesperrte Anlagen weg.

- [ ] **Step 1: Write the failing tests**
  - `TestConstructionWriteFieldsKnown` (statisch): jeder Name aus `FormValue("…")`, `PostFormValue("…")`, `Form["…"]` und `json:"…"` in `internal/**/*.go` (ohne Tests), der `infra` enthält, steht in `constructionWriteFields`, `constructionWriteFieldsIgnore` oder ist `parent_id`.
  - `TestConstructionMultipartGuarded` (statisch): jede Funktion mit `ParseMultipartForm(` und einem Feld aus `constructionWriteFields` ruft `constructionGuardForm(` auf (Ausnahme `backup.go` mit Grund in der Ausnahmeliste).
  - Integration `TestConstructionInfraPaths` (Nicht-Mitglied mit `infrastructure.view`/`edit` überall): `GET /infrastructure/Linie` → 200, enthält „Diese Anlage ist im Bau“, Projektnamen nur mit `projects.view`, nicht „Stammdaten“; `GET /infrastructure/Presse?tab=master` → 302 `/infrastructure/Linie`; `GET /a/Presse` → 302 `/a/Linie`; `GET /infrastructure/Linie/history.csv` → 403; `POST /infrastructure/Linie/edit` → 403, Name unverändert; `POST /api/v1/infrastructure/Linie` → 403 (Gate über `recordPermFor`). Mitglied: alle Wege wie ohne Projektmodus.
  - Integration `TestConstructionWriteGuard`: neue Störung an Presse als `application/x-www-form-urlencoded` (`POST /faults/report-web` bzw. der vorhandene Meldeweg), als JSON `POST /api/v1/faults` und als multipart mit Foto → je 403, keine neue Zeile in `faults`; dasselbe an Halle → angelegt; Mitglied → angelegt.
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run 'TestConstructionWrite|TestConstructionMultipart'`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestConstructionInfraPaths|TestConstructionWriteGuard'` – Expected: FAIL.
- [ ] **Step 3: Implement** wie Interfaces; Hinweisseite nach Entwurf 4.5 (Pfad, Wasserzeichen `aria-hidden`, Ansprechperson).
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `go test ./internal/web -run 'TestHelpCoversAllPages|TestNoDirectBaseRender|TestColorLiteralsRatchet'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Hinweisseite statt Anlage, Zuordnung an Anlagen im Bau nur für Mitglieder"`

### Aufgabe 6: Bäume, Anlagen-Auswahl, Strg+K

**Files:**
- Modify: `internal/web/infra_web.go` (`infraTreeViews` → `infraTreeRaw`, neu `infraTreeFor`, Detail `Children`), alle Aufrufer von `infraTreeViews` (`stock_movements_list.go`, `time_list.go`, `work_board.go`, `work_frame.go`; `plant_watch.go`, `plant_watch_handshake.go` bleiben roh, Ausnahmeliste „Schnellübersicht: B2“), `tree_frame.go` (`treeNode.Locked`), `work_tree.go`, `palette.go`, `internal/core/infrastructure/infrastructure.go`, `cmd/server/main.go` (Hook), Vorlagen `infrastructure.gohtml` (`infra_node`), `infra_detail.gohtml` (Unteranlagen, Streifen für Mitglieder), `widgets/work_tree.gohtml`, `web/static/ui/pdh.css`, `web/static/ui/pdh-app.js` (Auswahl)
- Test: `internal/web/construction_tree_test.go`

**Interfaces:**
- Consumes: `constructionSight`, `constructionSnap` (Projektname, Mitgliederzahl).
- Produces:
  - `InfraNodeView` zusätzlich `Construction, Locked bool; ConstructionProject string; ConstructionMembers int`.
  - `func markConstruction(nodes []InfraNodeView, cs constructionSight, project func(infraID string) (name string, members int)) []InfraNodeView` – rein: Knoten im Bau `Construction`; gesperrte Knoten: der oberste bleibt mit `Locked`, ohne `Children`, ohne Typ-Details; gesperrte darunter fallen weg.
  - `func (h *Handler) infraTreeFor(r *http.Request) []InfraNodeView`; `infraTreeRaw(ctx)` nur noch für Hintergrundläufe und die Ausnahmeliste.
  - `treeNode.Locked bool`: kein Verweis, keine Zahl, keine Blätter, nicht aufklappbar; `buildWorkTree` übernimmt `Locked` aus der Eingabe.
  - `infrastructure.Infrastructure` zusätzlich `UnderConstruction bool` (JSON `under_construction`, omitempty) und `Locked bool` (JSON `locked`, omitempty); `infrastructure.Handler.TreeFor func(r *http.Request, tree []*Infrastructure) []*Infrastructure` (ohne Hook unverändert); `func (h *Handler) InfraAPITree(r *http.Request, tree []*infrastructure.Infrastructure) []*infrastructure.Infrastructure` (Person aus `middleware.UserIDKey`, dieselbe Regel wie `markConstruction`).
  - Auswahl (`pdh-app.js`): Knoten mit `locked` ausgegraut, Schild „Im Bau“, `aria-disabled="true"`, nicht wählbar.
  - `paletteAsset.Construction bool`; gesperrte oberste Knoten als Treffer mit Schild „Im Bau“ (Verweis auf die Hinweisseite), gesperrte darunter keine Treffer.
  - CSS-Klassen `infra-locked`, `im-bau-badge`, `im-bau-member`, `im-bau-watermark` nach Global Constraints.

- [ ] **Step 1: Write the failing tests**
  - `TestMarkConstruction`: Halle › Linie (gesperrt, Root) › Presse → Halle hat genau ein Kind Linie mit `Locked`, ohne Kinder; als Mitglied: Linie `Construction`, nicht `Locked`, Presse da.
  - `TestInfraTreeRawCallers` (statisch): `infraTreeRaw(` nur in `infra_web.go`, `plant_watch*.go` und Hintergrundläufen aus der Ausnahmeliste.
  - `TestConstructionTreeRender`: `infra_node` mit gesperrtem Knoten enthält `infra-locked`, „Im Bau“, `aria-label="Linie 4 (neu) – im Bau, kein Zugang"`, keinen Verweis `/infrastructure/<id>`; `widgets/work_tree.gohtml` ebenso ohne Zahl; Mitglied: `im-bau-member`; `checkScripts` grün.
  - `TestPaletteConstruction`: Suche „Linie“ → ein Treffer mit `Construction`; Suche „Presse“ → keiner.
  - `TestInfraAPITree`: JSON-Baum für Nicht-Mitglied enthält Linie mit `"locked":true`, ohne `children`; für Mitglied `"under_construction":true` und Presse.
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run 'TestMarkConstruction|TestInfraTreeRaw|TestConstructionTree|TestPaletteConstruction|TestInfraAPITree'` – Expected: FAIL.
- [ ] **Step 3: Implement** wie Interfaces.
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `go test ./internal/web -run 'TestClassicWorkContentUnchanged|TestColorLiteralsRatchet|TestBaseInlineBudget|TestUIFilesNoTemplateSyntax'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Anlagen im Bau im Baum, in der Auswahl und in Strg+K ausgegraut"`

### Aufgabe 7: Prüfpflichten, Kalender, Planer, Startseiten-Widgets

**Files:**
- Modify: `internal/web/infra_obligation_sight.go` (`obligationSightOf`), `calendar_board.go`, `dashboard_widgets_calendar.go` (nur falls die Abfragen nicht schon über Aufgabe 3 laufen)
- Test: `internal/web/construction_lists_integration_test.go`

**Interfaces:**
- Consumes: `deptScope.Blocked`/`Broken` (über `constructionSightFor`), `obligationSightOf(ctx, u, alias, n)`.
- Produces: `obligationSightOf` hängt `AND (<alias>.infrastructure_id <> ALL($k::uuid[]))` an (bei `Broken`: keine Einträge); `runObligationReminders` bleibt ungefiltert (Empfänger regelt Aufgabe 10).

- [ ] **Step 1: Write the failing test** `TestConstructionLists`: fällige Prüfpflicht an Presse, fälliger Wartungsauftrag an Presse, Ticket an Presse mit Fälligkeit heute. Nicht-Mitglied mit Rechten überall: Überblick „fällig“ auf `/infrastructure`, Kalender-Daten, Planer (`planner_maint.go`), „Mein Kalender“ (als verantwortliche Person) und Startseiten-Zähler enthalten nichts davon; Mitglied sieht alle drei.
- [ ] **Step 2: Run test to verify it fails** – `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionLists` – Expected: FAIL (Prüfpflicht im Überblick).
- [ ] **Step 3: Implement** – Prüfpflichten-Sicht; übrige Stellen nur prüfen (laufen über `sightSQL`/`idSight`), Abweichungen nachziehen.
- [ ] **Step 4: Run tests to verify they pass** – Befehl wie Step 2, dazu `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestObligationSightLists|TestCalendar|TestPlanner'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Prüfpflichten, Kalender, Planer und Startseite ohne Anlagen im Bau"`

### Aufgabe 8: Projektmitglieder

**Files:**
- Create: `internal/web/project_members.go`
- Modify: `internal/web/dept_scope.go` (`scopeTables["project"]`), `internal/web/view_rights.go` (`involvedSource` nutzt dieselbe Bedingung), `internal/web/projects_handler.go` (`ProjectDetail`), `internal/web/handler.go` (Routen), `web/templates/project_detail.gohtml`, Löschweg der Projekte (Meldung bei `23503`)
- Test: `internal/web/project_members_test.go`, `internal/web/project_members_integration_test.go`

**Interfaces:**
- Consumes: `project_people`, `project_members`, `forgetConstruction`, `hasPermRec`, `userOptions`, `addHistory`, `mirrorGate`.
- Produces:
  - Beteiligung am Projekt zusätzlich `OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = r.id AND pm.user_id = $1::uuid)` – Mitglieder sehen das Projekt.
  - `type projectPerson struct{ UserID, Name, Source string; Removable bool }` (`Source` ∈ „Projektleitung“, „Zuständig“, „Angelegt“, „Gruppe „…““, „Mitglied“; nur „Mitglied“ entfernbar); `func (h *Handler) projectPeople(ctx context.Context, projectID string) ([]projectPerson, error)`.
  - `func (h *Handler) mayManageMembers(r *http.Request, projectID string) bool` – Projektleitung (`responsible_to`) **oder** `hasPermRec(r, permConstruction, "infrastructure", a)` für eine Anlage im Bau des Projekts; ohne Anlage im Bau: an `projects.infrastructure_id`, ohne Anlage das Sonderrecht überall.
  - `POST /projects/{id}/members` (Feld `user_id`) → `ProjectMemberAddWeb`; `POST /projects/{id}/members/{uid}/delete` → `ProjectMemberRemoveWeb`. Historie am Projekt („Mitglied … aufgenommen/entfernt“) und an jeder Anlage im Bau des Projekts; danach `forgetConstruction()`. Entfernen einer Person mit offenen Vorgängen an der Anlage: Zuweisung bleibt, Hinweis an die Projektleitung im System-Chat mit der Zahl (Frage 3).
  - Karte „Mitglieder“ (immer) und „Anlagen im Bau“ (nur wenn vorhanden) auf der Projektseite, beide Rahmen.
  - Projekt löschen mit Anlage im Bau: Meldung „Das Projekt hat Anlagen im Bau – erst den Projektmodus beenden.“

- [ ] **Step 1: Write the failing tests**
  - `TestProjectMembersRender`: Karte zeigt Quellen; Entfernen-Knopf nur bei „Mitglied“ und nur mit `mayManageMembers`; Formular „Aufnehmen“ nur mit `mayManageMembers`.
  - Integration `TestProjectMembers`: Projektleitung nimmt Y auf → Zeile in `project_members`, Historie, Y sieht das Projekt (`canViewRec`) ohne `projects.view`; Person mit `projects.edit` überall, ohne Sonderrecht, nicht Leitung → 403; Admin entfernt Y → Zeile weg; Leitung lässt sich nicht entfernen (keine Zeile, Knopf fehlt); am Spiegel → abgelehnt; Projekt mit Anlage im Bau löschen → Meldung, Projekt bleibt.
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run TestProjectMembersRender`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestProjectMembers` – Expected: FAIL.
- [ ] **Step 3: Implement** wie Interfaces.
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestProject|TestDeptScope'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projekte: Mitgliederliste, Mitglieder sehen das Projekt"`

### Aufgabe 9: Projektmodus schalten (verborgen bis B2)

**Files:**
- Create: `internal/web/construction_switch.go`
- Modify: `internal/web/infra_web.go` (`InfraCreate`, `infraMasterAllowed`), `internal/web/tree_move.go`, `internal/web/handler.go` (Routen, `constructionSwitch` aus `PDH_CONSTRUCTION_PREVIEW`), `web/templates/infra_detail.gohtml` (Karte „Projektmodus“ im Reiter Stammdaten), `web/templates/infrastructure.gohtml` (Haken beim Anlegen)
- Test: `internal/web/construction_switch_integration_test.go`

**Interfaces:**
- Consumes: Aufgaben 1–8; `mayCreateProject`, `canViewRec`, `database.Refusal`.
- Produces:
  - `GET /infrastructure/{id}/construction/preview?project_id=` → `InfraConstructionPreviewWeb`: Fragment mit `type constructionPreview struct{ Open, Obligations, Values int; Outsiders []UserOption }` (offene Vorgänge im Teilbaum, Prüfpflichten, Import-Zuordnungen; Beteiligte dieser Vorgänge, die nicht in `project_people` stehen, als Haken `add_member`).
  - `POST /infrastructure/{id}/construction` → `InfraConstructionOnWeb` (Felder `project_id` oder `new_project_name`, `add_member`); Recht: `hasPermRec(r, permConstruction, "infrastructure", id)` und `canViewRec` des Projekts bzw. `mayCreateProject` für ein neues. In **einer** Transaktion `func (h *Handler) setConstruction(ctx context.Context, tx pgx.Tx, infraID, projectID, uid string, addMembers []string) error`: Kennzeichen desselben Projekts im Teilbaum entfernen, Kennzeichen setzen, die einschaltende Person und `addMembers` in `project_members`, `projects.infrastructure_id` setzen, wenn leer; Historie an Anlage („Projektmodus eingeschaltet – Projekt …“) und Projekt. Danach `forgetConstruction()`.
  - `POST /infrastructure/{id}/construction/off` → `InfraConstructionOffWeb` (Sonderrecht; Historie „Projektmodus beendet“; Teil C ersetzt ihn durch den Übergabe-Assistenten).
  - `InfraCreate`: Haken `construction=1` mit `construction_project_id` (gleiche Rechte, gleiche Transaktion).
  - Unteranlage aus dem Bau herausziehen (`tree_move.go`, `infraMasterAllowed`): neuer oberster Knoten im Bau ≠ alter ⇒ zusätzlich `permConstruction` am Knoten; Ablehnung des Auslösers als `database.Refusal` (Text des Auslösers).
  - Alle Wege 404 und Karte/Haken unsichtbar, solange `h.constructionSwitch == false`; Schreibwege mit `mirrorGate`.

- [ ] **Step 1: Write the failing test** `TestConstructionSwitch` (`h.constructionSwitch = true`): ohne Sonderrecht → 403; Admin schaltet Linie mit Projekt P ein → Kennzeichen, Admin in `project_members`, `add_member`-Person aufgenommen, `projects.infrastructure_id` = Linie, Historie an Anlage und Projekt; Vorschau nennt die richtige Zahl offener Vorgänge und die zugewiesene Nicht-Mitglied-Person; Einschalten an Presse → Meldung des Auslösers; Einschalten an Halle mit demselben Projekt → Linie verliert ihr Kennzeichen, Halle trägt es; Presse per Ziehen aus dem Bau unter eine andere Anlage durch Mitglied ohne Sonderrecht → abgelehnt; Beenden → Kennzeichen weg, Nicht-Mitglied sieht die Anlage wieder (nach `forgetConstruction`). Mit `constructionSwitch = false`: alle drei Wege 404, Stammdaten ohne Karte.
- [ ] **Step 2: Run test to verify it fails** – `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionSwitch` – Expected: FAIL.
- [ ] **Step 3: Implement** wie Interfaces.
- [ ] **Step 4: Run tests to verify they pass** – Befehl wie Step 2, dazu `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestTreeMove|TestInfra'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Einschalten mit Vorschau und Beenden (bis zur Freigabe verborgen)"`

### Aufgabe 10: Benachrichtigungen nur an Mitglieder

**Files:**
- Create: `internal/web/construction_notify.go`
- Modify: `internal/web/pdh_system.go` (`changeRecipients`), `broker.go` (`dispatchToBrokers`), `maintenance_notify.go` (`planTaskRecipients`), `infra_obligations.go` (`runObligationReminders`), `push.go` (`pushNewRecords`, Anlage mitlesen)
- Test: `internal/web/construction_notify_test.go`, `internal/web/construction_notify_integration_test.go`

**Interfaces:**
- Consumes: `constructionSnap`, `recordScopeErr`, Rollen der Empfänger (eine Abfrage).
- Produces: `func (h *Handler) constructionRecipients(ctx context.Context, refType, refID string, uids []string) []string` – Anlage nicht im Bau: unverändert; sonst nur Personen aus `People[Projekt]` und mit `permConstruction` in der Abteilung der Anlage; bleibt niemand übrig, obwohl jemand vorgesehen war: die Projektleitung (`Lead`). Ladefehler ⇒ nur die Projektleitung, ohne Projekt niemand.

- [ ] **Step 1: Write the failing tests**
  - `TestConstructionNotifyGuard` (statisch): die fünf genannten Funktionen rufen `constructionRecipients(` auf.
  - Integration `TestConstructionNotify`: neue Störung an Presse, zugewiesen an X (Nicht-Mitglied) und Mitglied M → System-Chat nur an M; nur an X zugewiesen → Hinweis an die Projektleitung; fällige Prüfpflicht mit X verantwortlich → Erinnerung an die Projektleitung; Push-Empfängergruppe mit X und M → nur M in `push_alerts.recipients`.
- [ ] **Step 2: Run tests to verify they fail** – `go test ./internal/web -run TestConstructionNotifyGuard`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionNotify` – Expected: FAIL.
- [ ] **Step 3: Implement** wie Interfaces.
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestRecordCreated|TestBroker|TestPush|TestObligationReminder'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Projektmodus: Hinweise und Erinnerungen nur an Projektmitglieder"`

### Aufgabe 11: Abdeckung aller Wege und Tempo

**Files:**
- Create: `internal/web/construction_sight_coverage_integration_test.go`
- Test: dieselbe Datei

**Interfaces:**
- Consumes: alles Vorherige.
- Produces: `TestConstructionSightCoverage` (Entwurf 4.8, Muster `dept_scope_integration_test.go`) und `TestConstructionSightTempo`.

- [ ] **Step 1: Write the test** – Tabelle *Weg × Person* mit erwarteter Antwort. Personen: Admin; Nicht-Mitglied mit allen Rechten überall; zugewiesene Nicht-Mitglied-Person; Mitglied ohne „Investitionen“ (Rolle Abteilung B); Mitglied mit „Investitionen“; Sonderrecht ohne Mitgliedschaft. Wege (B1): `/infrastructure` (Baum), `/infrastructure/{Linie}`, `/infrastructure/{Presse}`, `/a/{Presse}`, `/infrastructure/{Linie}/history.csv`, `/a/labels?ids=…`, `/api/v1/infrastructure/tree`, `/api/palette?q=Linie` und `?q=Presse`, `/faults` (Liste), `/faults/{S}`, Board und Baum im neuen Rahmen, Kalender, Planer, Startseiten-Zähler, Überblick „fällig“, `POST /api/v1/faults` an Presse, `POST /faults/{S}/analyze`. Erwartet: Nicht-Mitglied und Zugewiesene → Hinweis/403/kein Treffer; Mitglieder → 200 (Bearbeiten über die Abteilungsgrenze nur mit „Investitionen“); Sonderrecht → wie ohne Projektmodus; Admin → alles.
- [ ] **Step 2: Tempo** – `TestConstructionSightTempo` (nur mit `PDH_TEMPO=1`): 10 000 Störungen, 5 Projekte im Bau; Median aus 20 Abfragen der Störungsliste (Person mit Rechten überall) höchstens **5 ms** langsamer als ohne Anlagen im Bau.
- [ ] **Step 3: Run** – `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionSightCoverage` und mit `PDH_TEMPO=1 … -run TestConstructionSightTempo` – Expected: PASS; Lücken in den zuständigen Aufgaben schließen.
- [ ] **Step 4: Commit** – `git commit -m "Projektmodus: Abdeckungstest aller Wege und Tempo"`

### Aufgabe 12: Abschluss – Handbuch, Änderungsprotokoll, Version, Prüfung vor dem Merge

**Files:**
- Modify: `web/templates/help.gohtml` (Kapitel Projekte: „Projektmitglieder“ als `.hb-howto` „So nimmst du jemanden ins Projekt auf“), `web/i18n/*.json` (neue Texte), `CHANGELOG.md`, `VERSION`, `AGENTS.md` (offene Punkte: neuer Punkt B1), bei Abweichung Migration/`checksums.txt`
- Test: `TestHelpChaptersMatch`, `TestHelpPageRenders`, `TestChangelogMatchesVersion`

- [ ] **Step 1: Handbuch** – Projekte: Mitglieder, wer sie pflegt, „Mitglieder sehen das Projekt“. Abschnitt `#construction` und Skizze in `widgets/help_figures.gohtml` folgen mit B2 (Festlegung 9). Rechte erscheinen automatisch (`help.go`).
- [ ] **Step 2: `CHANGELOG.md`** `## [0.82.114] – JJJJ-MM-TT` (vorläufig) – `### Neu`: „Projekte haben eine Mitgliederliste; Mitglieder sehen das Projekt.“ `### Sicherheit`: „Neue Rechte „Anlagen im Bau – Sonderrecht“ und „Investitionen“ für den kommenden Projektmodus (nur Administratoren).“; `VERSION` = `0.82.114`.
- [ ] **Step 3: AGENTS.md** – Punkt „Projektmodus B1“ mit Entwurf, Plan, Branch, Migration, Rechten, `PDH_CONSTRUCTION_PREVIEW`; Stand und Datum der Liste.
- [ ] **Step 4: Stand holen und Nummern prüfen** – `git fetch origin main && git merge origin/main`; `git ls-tree --name-only origin/main migrations/ | sort | tail -5`, `git show origin/main:VERSION`; vergebene Nummer → nächste freie, Zeile in `checksums.txt` neu, Labor-Eintrag in `schema_migrations` umschreiben; Dopplungen suchen: `git grep -n "project_members\|infrastructure.construction\|infrastructure.invest\|sightSQL" origin/main`.
- [ ] **Step 5: Voller Lauf** – `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestConstruction|TestSightSQL|TestProjectMembers|TestDeptScope|TestObligation'` – Expected: grün bis auf die bekannten roten Tests aus AGENTS.md.
- [ ] **Step 6: Browser (lokal, `PDH_CONSTRUCTION_PREVIEW=1`)** – als Admin Linie einschalten, Mitglied aufnehmen; als Nicht-Mitglied: Baum (klassisch und neuer Rahmen), Hinweisseite, QR, Strg+K, Anlagen-Auswahl im Formular „Neue Störung“; als Mitglied: Streifen „Im Bau“, Projektseite mit Mitgliedern. Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px: kein Überlauf, keine Konsolenfehler, Schild lesbar. Testdaten entfernen.
- [ ] **Step 7: Commit** – `git commit -m "Handbuch und Änderungsprotokoll: Projektmitglieder, Grundlage Projektmodus (0.82.114)"`; Schlussprüfung (Claude und Codex) nach AGENTS.md.

---

## Festlegungen beim Planen

1. **Nächster Teil ist B1** wie im Entwurf (Abschnitt 5). Migration 255 aus dem Entwurf ist vergeben → vorläufig **257**, Version **0.82.114**.
2. **Sperre im Abteilungs-Scope statt eigenem Parameter.** `deptScopeFor` wird an rund 60 Stellen genutzt (Web, App, Copilot, KI-Zugang); trägt der Scope die Sperre, wirkt sie dort ohne eigene Änderung. `sightSQL` ersetzt `scopeSQL` (Name aus dem Entwurf), damit der Compiler jede Stelle zeigt. Vorbild der Ausnahmeliste: `color_literals.txt`.
3. **Projekte selbst werden nicht gesperrt**, nur Anlagen und Vorgänge – der Entwurf zeigt auf der Hinweisseite den Projektnamen „nur mit Sicht auf das Projekt“, also bleibt das Projekt nach seinen Regeln sichtbar.
4. **Keine verschachtelten Anlagen im Bau** (Auslöser): so ist der „oberste Knoten“ eindeutig. Einschalten über einer Anlage desselben Projekts übernimmt deren Kennzeichen in derselben Transaktion.
5. **„Investitionen“ mit Abteilungsebene:** wirkt für Anlagen im Bau in der Abteilung, für die es vergeben ist (überall = alle) – wie jedes Recht im PDH.
6. **Schnappschuss je Server, 30 s** (Entwurf 4.4): am eigenen Server sofort neu, am anderen Server bis 30 s später. Ladefehler: letzter Stand; ohne Stand gilt jede Anlage als gesperrt.
7. **Schreibnetz** liest urlencoded und JSON zentral, multipart nicht (die Handler begrenzen dort die Größe selbst, `backup.go` liest im Strom) – stattdessen `constructionGuardForm` im Handler, erzwungen durch einen Wächter.
8. **Schalter bis B2 hinter `PDH_CONSTRUCTION_PREVIEW=1`**, sonst 404. B1 hat ein schlichtes „Projektmodus beenden“; Teil C ersetzt es durch die Übergabe.
9. **Handbuch-Abschnitt „Anlagen im Bau“ erst mit B2**, weil die Funktion vorher unsichtbar ist; B1 beschreibt die Projektmitglieder.
10. **`/api/v1/infrastructure/tree` schon in B1**, weil die Anlagen-Auswahl aller Formulare daraus lädt; die übrigen `/api/v1`-Wege, App, Copilot/KI-Zugang, Lager, Messwerte, Schnellübersicht und Leitstand folgen mit B2 (in B1 auf der Ausnahmeliste der Wächter mit „B2“).
11. Eine Unteranlage, für die jemand das Sonderrecht nur in ihrer eigenen Abteilung hat, bleibt unter einem gesperrten obersten Knoten im Baum verborgen und ist nur über ihre Adresse erreichbar.
12. **Ansprechperson** auf der Hinweisseite und Ersatz-Empfänger: Projektleitung, ohne sie die Person, die das Projekt angelegt hat.

## Offene Fragen an den Anwender

1. **Projektmitglieder schon jetzt?** Die Mitgliederliste am Projekt kommt mit B1; Mitglieder sehen damit das Projekt auch ohne Recht „Projekte ansehen“.
   - A: Sofort sichtbar und nutzbar (Teams lassen sich vor dem Projektmodus aufbauen).
   - B: Erst zusammen mit dem Projektmodus (B2) zeigen.
   - *Empfehlung: A.*
2. **IT-Geräte und Messstellen an einer Anlage im Bau:** Sie hängen wie Vorgänge an der Anlage und wären für Nicht-Mitglieder ebenfalls ausgeblendet – auch für die IT, die das Netz der neuen Linie einrichtet.
   - A: Ausblenden wie Vorgänge; wer daran arbeitet, wird Projektmitglied.
   - B: IT-Geräte und Messstellen bleiben für alle mit dem Fachrecht sichtbar.
   - *Empfehlung: A* (eine Regel für alles an der Anlage).
3. **Mitglied wird entfernt, hat aber noch offene Vorgänge an der Anlage:**
   - A: Zuweisung bleibt, die Person sieht sie nicht mehr; die Projektleitung bekommt einen Hinweis mit der Zahl.
   - B: Zuweisung wird gelöst, die Vorgänge gehen an die Projektleitung.
   - C: Entfernen geht erst, wenn keine offenen Vorgänge mehr zugewiesen sind.
   - *Empfehlung: A* (nichts geht verloren, die Leitung entscheidet).
4. **Prüfung am Testverbund vor B2:** Der Schalter ist bis B2 verborgen.
   - A: Für die Browserprüfung am Testverbund den Vorschau-Schalter (`PDH_CONSTRUCTION_PREVIEW=1`) auf beiden Servern setzen und danach wieder entfernen.
   - B: Am Testverbund nur die Projektmitglieder prüfen, den Projektmodus erst mit B2.
   - *Empfehlung: A* (Fehler fallen vor B2 auf; der produktive Testserver bleibt unberührt).

---

## Selbstprüfung

1. **Abdeckung des Entwurfs (B1):** Datenmodell 4.1 → Aufgabe 1; Rechte 4.2 → Aufgaben 1, 2, 4; Sperre 4.4 (`constructionSight`, `sightSQL`, `hasPermRec`, fail-closed) → Aufgaben 2–4; Wege aus 4.3 für B1: Baum, Hinweisseite, QR, Strg+K, Auswahl → Aufgaben 5, 6; Listen, Kalender, Planer, Widgets, Prüfpflichten → Aufgaben 3, 7; Benachrichtigungen → Aufgabe 10; Mitglieder und Einschalten mit Nachfrage → Aufgaben 8, 9; Darstellung 4.5 → Aufgaben 5, 6; Tests 4.8 (`TestConstructionSightCoverage`, `TestSightSQLEverywhere`, `TestConstructionFailsClosed`, Benachrichtigungen, Goldens, Tempo 5 ms, Browser) → Aufgaben 2, 3, 10, 11, 12. Bewusst nicht hier: Wege aus 4.3 mit „B2“ (Festlegung 10), Übergabe-Assistent, ruhende Wartungspläne, Menüband-Gruppe „Projekt“, Warnung beim Zuweisen (Teil C).
2. **Zentrale Regel am echten Code:** Listen über `deptScope`/`sightSQL`/`idSight` (`dept_scope.go`), Einzeldatensätze über `recordPermFor` (`perm_gate.go`) und die Pfad-Middlewares (`DepartmentScopeMiddleware`, `APIDepartmentScope`, neu `ConstructionInfraMiddleware`), Bäume über `infraTreeFor`, neue Zuordnungen über `ConstructionWriteGuard`. Wächter: `TestSightSQLEverywhere`, `TestRecordPermThroughSight`, `TestInfraTreeRawCallers`, `TestConstructionWriteFieldsKnown`, `TestConstructionMultipartGuarded`, `TestConstructionNotifyGuard` – jede Ausnahme mit Grund in `testdata/construction_allow.txt`.
3. **Namen und Typen:** `constructionSnapshot`, `constructionSight` (`Blocked`, `Member`, `Open`, `Root`, `Broken`, `Locked`, `Active`), `constructionSightFor`, `forgetConstruction`, `deptScope` (`All`, `Blocked`, `Member`, `Broken`), `sightSQL`/`sightCond`, `idSight`, `recordScopeErr`, `recordPermFor`, `recordLocked`, `msgConstructionLocked`, `permConstruction`, `permInvest`, `InfraNodeView.Locked`, `treeNode.Locked`, `constructionRecipients` – in allen Aufgaben gleich.
4. **Review Focus mit Tests belegt:** Rechte überall → `TestSightSQLLists`, `TestConstructionLists`; Zugewiesene → `TestConstructionRecordAccess`; fail-closed → `TestConstructionFailsClosed`; drei Körperarten → `TestConstructionWriteGuard`; Investitionen und sofortiges Entfernen → `TestConstructionRecordAccess`, `TestProjectMembers`.
5. **Umfang:** keine Funktionsrümpfe; die SQL-Bedingung von `sightCond` steht aus, weil Platzhalter-Regel und Projekt-Ausnahme sie sonst nicht festlegen.
