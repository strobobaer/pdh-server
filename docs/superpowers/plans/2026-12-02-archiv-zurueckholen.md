# Archivierte Vorgänge an der Anlage, Zurückholen, automatisches Archivieren – Bauplan (0.82.102)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Abschluss archiviert nicht mehr sofort; ein Tageslauf archiviert nach einstellbaren Tagen; Archiviertes ist schreibgeschützt, zählt aber weiter in allen Auswertungen, ist an der Anlage und im Baum sichtbar und lässt sich mit eigenem Recht zurückholen.

**Architecture:** Neues Paket `internal/core/archive` kennt je Art Tabelle, Abschluss- und Fristzeitpunkt und führt den Tageslauf aus. Der Schreibschutz sitzt zentral in einer Middleware (`ArchivedWriteGuard`, über `scopeTarget`) plus einer Hilfsfunktion `recordWritable` für Wege ohne Datensatz im Pfad. Zurückholen ist eine eigene Route je Datensatz.

**Tech Stack:** Go, PostgreSQL (Migration 248), html/template + htmx.

**Spec:** `docs/superpowers/specs/2026-12-02-archiv-zurueckholen-design.md` (Entscheidungen 1–13). Bestand: `docs/superpowers/notes/2026-12-02-archiv-bestand.md`.

## Global Constraints

- Version **0.82.102**, CHANGELOG `## [0.82.102] – 2026-12-02`; eine Migration **248** (`248_archive_reopen.up.sql`), Checksumme mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- Arten und Schlüssel: `ticket`, `fault`, `task`, `maintenance_task`, `setup` (Tabelle `setup_times`, auch Ordnung & Sauberkeit), `downtime` (Tabelle `downtimes`).
- Einstellungen: `archive_days_ticket`, `archive_days_fault`, `archive_days_task`, `archive_days_maintenance`, `archive_days_setup`, `archive_days_downtime`; Vorgabe **10**, **0 = nie**, erlaubt 0–3650.
- Neue Rechte: `tickets.reopen`, `faults.reopen`, `tasks.reopen`, `maintenance.reopen`, `setup.reopen`, `downtime.reopen` – Kategorie der Art (Tickets, Störungen, Aufgaben & Projekte, Wartung, Infrastruktur & Anlagen), Rollen `admin` und `manager`, Muster Migration 238; Prüfung `hasPermRec(r, recht, art, id)`; Bereichsadministrator der Art (`tickets.admin` …, `setup.admin`, `downtime.admin`) darf immer.
- Texte (wörtlich): Sperre „Archiviert – zuerst aus dem Archiv zurückholen.“; Verlauf „Automatisch archiviert“; Verlauf „Aus dem Archiv zurückgeholt: <Grund>“; Wege „Erledigt lassen, nur nachbearbeiten“ und „Wieder öffnen“; Grund Pflicht, höchstens 1000 Zeichen.
- Tageslauf: Muster `StartKVPScheduler` (internal/web/kvp.go:1551), Start im Block `if !mirrorOn` (cmd/server/main.go:347-384), `h.maintSkip("archivieren")`; still (`SET LOCAL pdh.sync_silent='1'`), `updated_at` nicht ändern.
- Oberfläche in beiden Rahmen, Fiori/Fluent × hell/dunkel; Farben nur aus `tokens.css`; Texte über `t` mit en/ro/tr/mk; Handbuch mitpflegen (AGENTS.md).
- Tests in Git Bash, `PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_test?sslmode=disable'`. Bekannt rot: `TestUpdate*`, `TestITNet*`, `TestTerminalPlan*`, `TestTerminalGlobalSlidesJSON`, `TestUUIDv7Policy`, `TestBausteinListeTimeScope`.

## Festlegungen dieses Plans

1. **Rechte für die Tage** folgen der Regel „wer heute die Regeln der Art einstellt“ (Entscheidung 4), nicht den im Entwurf genannten Schlüsseln: Ticket/Störung/Aufgabe `system.manage_roles` (`WorkSettingsWeb`), Wartung `maintenance.admin` überall (`canMaintRules`), Rüstzeiten **`setup.edit`** (Karte „Rüstzeiten: Höchstdauer und Karenzzeit“, `SetupSettingsWeb`), Stillstände **`downtime.edit`** (neue Karte „Stillstände“ in den Core-Einstellungen, eine Seite für Stillstands-Einstellungen gibt es nicht).
2. **Sofort archivieren** weiterhin: Taste „Archivieren“ (`RecordArchiveWeb`), Verwerfen im Leitstand (Ticket, Störung, Aufgabe – `global_dashboard_actions.go:246-258`, `tasks.Service.Discard`). `QuickResolve` bekommt dafür einen ausdrücklichen Schalter (`archive bool`), sonst archiviert er nicht.
3. **„Schon erledigt“-Prüfungen** auf den Status umstellen (statt `archived_at IS NULL`): faults/service_handler.go:252,291; tasks/resolve.go:245,263; tickets/resolve.go:226,254 – sonst doppelter Abschluss mit doppelter Materialbuchung.
4. **Wartung „Wieder öffnen“**: Status `open`, `completed_at` leer, `reopened = true`; erneuter Abschluss ruft `ScheduleNext` nicht auf (Kurzschluss in schedule.go nach dem ersten SELECT); ein offen gehaltener alter Auftrag blockiert wie heute jeder offene Auftrag den nächsten Planauftrag.
5. **Abgleich**: archiviert nie sofort (archiveTx, closedAtTx, Create mit Archive, recmove.go:577); Änderungen aus dem Fremdsystem an archivierten Vorgängen werden nicht übernommen (Vermerk „Archiviert – Änderung aus dem Fremdsystem nicht übernommen“), wie heute schon bei Stillständen (target_downtime.go:155).
6. **App** bleibt strenger (sperrt schon „erledigt“, `appWorkCan`).
7. **Copilot-Lesesicht** (`copilot_data.go:93`) zeigt Archiviertes weiter nicht (nur offene Arbeit), unverändert.
8. **Zeitbuchungen** an archivierten Vorgängen: Bearbeiten/Löschen mit `timetracking.view_all` in der Abteilung der Buchung (`mayEditOtherTime`) und Pflicht-Grund; der Grund geht in den Verlauf des Vorgangs (Muster `attWorkChange`, attendance.go:~860). Neue Buchungen auf archivierte Vorgänge sind gesperrt.
9. **Material-Rückgabe** bis 90 Tage bleibt ohne Code-Änderung möglich (`bookRefLabel` prüft über `Closed`), solange der Tageslauf `updated_at` nicht ändert.

## Review Focus

1. **Doppelter Abschluss**: erledigter, nicht archivierter Vorgang lässt sich kein zweites Mal abschließen; keine zweite Materialbuchung (Task 2).
2. **Kein Schreibweg vorbei am Schutz**: Formular, Menüband, Board, Zuweisen-Brett, Kalender, Zeit starten, Anhänge löschen, Abschluss-Assistent, `/api/v1`, Abgleich (Task 4).
3. **Auswertungen**: archivierte Rüstzeiten, Stillstände und Vorgänge zählen weiter (Task 5).
4. **Zurückholen „nur nachbearbeiten“** behält Status und Abschlusszeit, löst den Auslöser 108 nicht aus, und der Tageslauf archiviert erst nach voller Frist ab dem Zurückholen wieder (Task 3/8).
5. **Wartung**: erneuter Abschluss nach „Wieder öffnen“ verschiebt Folgetermine nicht (Task 8).

---

### Task 1: Grundlage – Migration 248, Paket `archive`, Abteilung für Stillstände

**Files:**
- Create: `migrations/248_archive_reopen.up.sql`, `internal/core/archive/archive.go`, `internal/core/archive/archive_integration_test.go`
- Modify: `pkg/appsettings/appsettings.go` (Schlüssel), `internal/web/perm_gate.go` (`recordDeptSource` + `"downtime": {"downtimes", false}`), `internal/web/dept_scope.go` (`scopeTables`; `scopePaths` nur, falls es eine Route für Stillstände gibt)

**Interfaces – Produces:**
- `type Kind struct { Key, Table, HistoryRef, DoneCond, ClosedExpr string }` und `var Kinds = map[string]Kind{…}` für die sechs Arten: DoneCond ticket/fault/task `status::text IN ('resolved','closed')`, maintenance `status::text IN ('done','skipped')`, setup/downtime `ended_at IS NOT NULL`; ClosedExpr ticket/fault/task `resolved_at` (Aufgabe verworfen ohne resolved_at: `COALESCE(resolved_at, archived_at)`), maintenance `COALESCE(completed_at, CASE WHEN status::text='skipped' THEN updated_at END, due_date)` (wie maintenance/archive.go:33), setup/downtime `ended_at`; HistoryRef wie `record_history.ref_type` der Art.
- `func Archived(ctx context.Context, q Querier, kind, id string) (bool, error)`.
- `func Due(ctx context.Context, tx pgx.Tx, kind string, days int, now time.Time, systemUser string) (int, error)` – setzt `archived_at = now, archived_by = systemUser`, schreibt je Zeile Verlauf „Automatisch archiviert“, nur `DoneCond AND archived_at IS NULL AND GREATEST(ClosedExpr, unarchived_at) < now - days`; `days <= 0` → 0.
- Migration 248: Rechte (6) + Vergabe; Spalte `unarchived_at timestamptz` an tickets, faults, tasks, maintenance_tasks, setup_times, downtimes; `maintenance_tasks.reopened boolean NOT NULL DEFAULT false`; `downtimes.archived_by uuid REFERENCES users(id) ON DELETE SET NULL`.

- [ ] **Step 1:** Migration schreiben, Checksumme anhängen.
- [ ] **Step 2: Failing tests** `TestDueArchivesAfterDays` (je Art ein erledigter Eintrag 11 Tage alt → archiviert, 9 Tage → nicht), `TestDueZeroNever`, `TestDueRespectsUnarchivedAt` (Abschluss vor 30 Tagen, zurückgeholt vor 2 Tagen → nicht), `TestDueSilent` (keine `record_change_queue`-Zeile), `TestDueKeepsUpdatedAt`, `TestDueSkipsOpen`, `TestMigration248Rights` (6 Rechte bei admin und manager).
- [ ] **Step 3:** `go test ./internal/core/archive -count=1` → FAIL; umsetzen; → PASS. `go test ./pkg/database -run TestMigrationsFrozen -count=1` → PASS.
- [ ] **Step 4: Commit** „Archiv 0.82.102: Grundlage, Rechte und Spalten (Migration 248)“.

### Task 2: Abschluss ohne Sofort-Archiv

**Files:** `internal/modules/faults/repository.go` (111, 198, 238), `faults/service_handler.go` (251, 252, 291, 403), `internal/modules/tickets/tickets.go` (229, 280, 415), `tickets/resolve.go` (225, 226, 254, 409), `internal/modules/tasks/resolve.go` (196, 244, 245, 263; `Discard` 389 bleibt), `internal/web/handler.go` (`RecordArchiveWeb` 2037), `internal/web/global_dashboard_actions.go` (246-258), `internal/modules/extsync/target.go` (`archiveTx` 883, `closedAtTx` 623, Create 292), `extsync/retro.go` (Zähler), `internal/core/recmove/recmove.go` (577) + Tests der Pakete.

**Interfaces:** `QuickResolve(ctx, id, resolution, rootCause, userID string, archive bool) error` für tickets und faults (alle Aufrufer anpassen: Archivieren-Taste und Leitstand-Verwerfen `true`, Abgleich `false`).

- [ ] **Step 1: Failing tests** je Paket: `TestResolveDoesNotArchive` (resolved_at gesetzt, archived_at leer) für Ticket, Störung, Aufgabe; `TestResolveTwiceRefused` (zweiter Abschluss eines erledigten, nicht archivierten Vorgangs → Fehler, keine zweite `stock_movements`-Zeile); `TestArchiveButtonArchives`; `TestDiscardArchives`; extsync `TestClosedAtDoesNotArchive`, `TestBackfillClosedNotArchived`; recmove `TestConvertFinalNotArchived`.
- [ ] **Step 2:** Abschlusswege ändern (Festlegungen 2, 3, 5); Zähler `Run.Archived` des Abgleichs zählt künftig „erledigt angelegt“ (Text im Protokoll anpassen).
- [ ] **Step 3:** `go test ./internal/modules/... ./internal/core/... -count=1` und `go test ./internal/web -run 'Archive|Resolve|Global|Completion' -count=1` → PASS.
- [ ] **Step 4: Commit** „Archiv 0.82.102: Abschluss archiviert nicht mehr sofort“.

### Task 3: Tageslauf und Einstellung der Tage

**Files:** Create `internal/web/archive_job.go`, `internal/web/archive_job_test.go`; Modify `cmd/server/main.go` (Start im `!mirrorOn`-Block), `internal/web/work_board.go` (`WorkSettingsWeb` 1030, `case "rules"` 403-412), `web/templates/widgets/work_board.gohtml` (`wa-rules` 277-310), `internal/web/maintenance_visits.go` (`MaintenanceRulesWeb` 127), `web/templates/maintenance.gohtml` (217-230), `internal/web/setup_catalog.go` (`SetupSettingsWeb` 428), `web/templates/core_settings.gohtml` (Rüstzeiten-Karte 183-201, neue Karte „Stillstände“ mit `downtime.edit`), `internal/web/core_settings.go`, `internal/web/perm_gate.go` (neue POST-Route der Stillstands-Karte mit `downtime.edit`).

**Interfaces:** `func (h *Handler) StartArchiveScheduler(ctx context.Context)`; `func (h *Handler) archiveRun(ctx context.Context) (map[string]int, error)` (je Art `archive.Due` mit `appsettings.GetInt(…, 10)`, eine Transaktion je Art).

- [ ] **Step 1: Failing tests** `TestArchiveRunAllKinds`, `TestArchiveRunSkipsInMaintenance` (`maintSkip`), `TestWorkSettingsArchiveDays` (0–3650, Recht), `TestMaintRulesArchiveDays`, `TestSetupSettingsArchiveDays` (`setup.edit`), `TestDowntimeSettingsArchiveDays` (`downtime.edit`, Gate-Regel).
- [ ] **Step 2:** umsetzen; Feld „Erledigte nach … Tagen archivieren (0 = nie)“ in den vier Formularen.
- [ ] **Step 3:** Tests → PASS; `TestPermissionGateRules` grün.
- [ ] **Step 4: Commit** „Archiv 0.82.102: Tageslauf und Tage je Art“.

### Task 4: Schreibschutz

**Files:** Create `internal/web/archive_guard.go`, `internal/web/archive_guard_test.go`; Modify `cmd/server/main.go` (Middleware nach `PermissionGateMiddleware` und vor dem `/api/v1`-Router), `internal/web/work_frame.go` (`workRecInput.Archived`, `buildWorkRecActs` 328: alle Tasten inkl. Bearbeiten 353, Material 387, Löschen 393-398 grau mit Sperrtext), `internal/web/work_tree.go` (`workSel.Archived`), Detailseiten (handler.go:3096, 3255, maintenance_web.go:689, setup_pages.go:192, tasks_handler.go:150: Bearbeiten-Reiter und Formulare bei archiviert nur lesend), `internal/modules/timetracking/timetracking.go` (`Start` 520: Prüfer per Feld injiziert), `internal/web/handler.go` (`TimeEditWeb` 4718, `TimeDeleteWeb` 4654, `readTimeEntryCur` ~4793 um ref_type/ref_id), `internal/modules/attachments/attachments.go` (DELETE per id), `internal/web/assignment_board.go` (69), `internal/web/calendar_board.go` (`CalendarMoveWeb` 731), `internal/web/completion.go` (`completionRecord` 136), `internal/modules/extsync/target.go` (`applyTx`), `extsync/target_setup.go` (`Apply` 476), `extsync/target_downtime.go` (Vermerk), Templates der Zeiterfassung (Grundfeld).

**Interfaces:**
- `func (h *Handler) ArchivedWriteGuard(next http.Handler) http.Handler` – für POST/PUT/PATCH/DELETE: `scopeTarget(path)` (bei `/api/v1` ohne Präfix), `archive.Archived` → 423 mit Sperrtext (HX: Meldung, JSON: `{"error":…}`); Ausnahme: `POST /records/{art}/{id}/reopen`.
- `func (h *Handler) recordWritable(ctx context.Context, refType, id string) error` – `ErrArchived` mit Sperrtext.
- Zeitbuchung an archiviertem Vorgang: Bearbeiten/Löschen nur mit `mayEditOtherTime` und Formularfeld `reason` (Pflicht) → Verlauf des Vorgangs „Zeitbuchung geändert: <Grund>“ bzw. „… gelöscht: <Grund>“.

- [ ] **Step 1: Failing tests** – je Weg einer: `TestGuardTicketForm`, `TestGuardRecordsActions`, `TestGuardRecordsComments`, `TestGuardFields`, `TestGuardCategories`, `TestGuardPeopleGroup`, `TestGuardCompletion`, `TestGuardAPITicketStatus`, `TestGuardAPIFaultActions`, `TestGuardAPITaskEdit`, `TestGuardAPIMaintenanceComplete`, `TestGuardSetupEdit`, `TestGuardAttachmentDelete`, `TestGuardAssignmentBoard`, `TestGuardCalendarMove`, `TestGuardTimeStart` (Web und API), `TestTimeEditArchivedNeedsReason`, `TestGuardExtsyncApply` (kein Schreiben, Vermerk), `TestGuardAllowsReopenRoute`, `TestGuardAllowsRead`, `TestRibbonArchivedGrey`, `TestMaterialReturnAfterArchive` (Rückgabe bis 90 Tage geht), `TestErledigtStillEditable`.
- [ ] **Step 2:** umsetzen; Klassischer Rahmen bleibt bei nicht archivierten Vorgängen zeichengleich (`TestClassicWorkContentUnchanged`).
- [ ] **Step 3:** gezielte Tests `go test ./internal/web ./internal/modules/... -run 'Guard|Time|Ribbon|Material|Erledigt' -count=1`, dann `-tags integration ./internal/web -run 'Guard|Time|Completion'` → PASS.
- [ ] **Step 4: Commit** „Archiv 0.82.102: archivierte Vorgänge sind schreibgeschützt“.

### Task 5: Auswertungen zählen Archiviertes

**Files:** `internal/web/setup_report.go` (322, 387), `internal/modules/stillstand/store.go` (500 `IntervalsSince`, 527 `StatsByReason`), `internal/web/terminal_stats.go` (224), `internal/web/infra_history.go` (203), `internal/modules/ruesten/store.go` (1002 `List`) + Tests. Offene/laufende Abfragen bleiben unverändert (Bestand: Listen offen, Board, Leitstand, „Meine Arbeit“, laufende Rüstzeit/Stillstand).

- [ ] **Step 1: Failing tests** `TestSetupReportCountsArchived`, `TestDowntimeStatsCountArchived`, `TestTerminalSetupSlideCountsArchived`, `TestInfraHistoryShowsArchivedSetup`, `TestRuestenListIncludesArchived`.
- [ ] **Step 2:** `archived_at IS NULL` an diesen Stellen entfernen.
- [ ] **Step 3:** Tests → PASS (`-tags integration` für Terminal).
- [ ] **Step 4: Commit** „Archiv 0.82.102: Auswertungen zählen archivierte Einträge“.

### Task 6: Liste „Erledigt“ / „Archiv“ und Archiv-Baum

**Files:** `internal/web/work_board.go` (`workRoute` 273-284, `buildChips` 597-628, `chipURL` 583, `buildWorkAreaFrame` 383-387, `workArchiveRows` 1065-1191, KPI-Verweise 907/935), `web/templates/widgets/work_board.gohtml` (27, 84, 188), `internal/web/work_frame.go` (`workTreeFor` 131-153, 115, 451-454), `internal/web/work_ribbon.go` (177), `internal/web/maintenance_web.go` (Archivansicht zeigt archiviert/erledigt unterscheidbar).

**Interfaces:** Chip `done` („Erledigt“, `ti-circle-check`) und `archive` („Archiv“); `workArchiveRows(r, area, archived bool)`; `func (h *Handler) workArchivedCards(r *http.Request, k workKind) []workCard` für den Baum.

- [ ] **Step 1: Failing tests** `TestChipDoneShowsResolvedNotArchived`, `TestChipArchiveOnlyArchived`, `TestArchiveTreeShowsArchivedUnderAsset`, `TestChipCounts`.
- [ ] **Step 2:** umsetzen (beide Rahmen).
- [ ] **Step 3:** Tests → PASS; `TestClassicWorkContentUnchanged` (Goldens nur bewusst anpassen, im Bericht nennen).
- [ ] **Step 4: Commit** „Archiv 0.82.102: Erledigt und Archiv getrennt, Archiv im Baum“.

### Task 7: Reiter „Vorgänge“ an der Anlage

**Files:** `web/templates/infra_detail.gohtml` (78-94, neues Pane), Create `internal/web/infra_records.go`, `web/templates/widgets/infra_records.gohtml`, `internal/web/infra_records_test.go`; Modify `internal/web/handler.go` (Route `GET /infrastructure/{id}/records`), `infra_web.go` (`InfraDetail` 347, Zähler).

**Interfaces:** `func (h *Handler) InfraRecordsWeb(w http.ResponseWriter, r *http.Request)` – Muster `InfraHistoryWeb` (infra_history.go:702): `canViewInfra`, Unteranlagen (`infraScopeCTE`), Filter Art, Zustand `offen|erledigt|archiviert`, von/bis, Suche; Sicht je Datensatz über `requestScope` + `recordInScope`; höchstens 200 Zeilen; Spalten Art, Titel (Verweis), Zustand, Abschluss, Zuständig; Reiter-Schlüssel `records`.

- [ ] **Step 1: Failing tests** `TestInfraRecordsTab`, `TestInfraRecordsStateFilter`, `TestInfraRecordsDeptScope`, `TestInfraRecordsChildren`.
- [ ] **Step 2–3:** umsetzen; Tests → PASS.
- [ ] **Step 4: Commit** „Archiv 0.82.102: Reiter Vorgänge an der Anlage“.

### Task 8: Zurückholen

**Files:** Create `internal/web/record_reopen.go`, `web/templates/widgets/record_reopen.gohtml`, `internal/web/record_reopen_test.go`; Modify `internal/web/handler.go` (Routen `GET /records/{art}/{id}/reopen` Fenster, `POST /records/{art}/{id}/reopen`), `internal/web/perm_gate.go` (Gate-Regel je Art mit `<art>.reopen` oder Bereichsadministrator), `internal/web/work_frame.go` + `work_ribbon.go` (Taste nur bei archiviert und Recht), `internal/modules/maintenance/schedule.go` (Kurzschluss bei `reopened`).

**Interfaces:** `func (h *Handler) RecordReopenWeb(w http.ResponseWriter, r *http.Request)`; Formular `mode=keep|open`, `status`, `reason`; je Art:
- keep: `UPDATE <t> SET archived_at = NULL, archived_by = NULL, unarchived_at = now()` (Status unverändert → Auslöser 108 feuert nicht).
- open (Ticket/Störung/Aufgabe): zusätzlich `status = <offener Status>` (Auslöser leert resolved_at); Wartung: `status='open', completed_at=NULL, reopened=true`; Rüstzeit/Stillstand: „läuft wieder“ = Ende leer, nur ohne laufenden Eintrag gleicher Art an der Anlage (23505 → Meldung), sonst nur keep.
- Verlauf „Aus dem Archiv zurückgeholt: <Grund>“ mit altem/neuem Status; nicht am Spiegel, nicht in der Wartung.

- [ ] **Step 1: Failing tests** `TestReopenKeepKeepsStatusAndResolvedAt`, `TestReopenOpenSetsStatus`, `TestReopenNeedsRightInDept` (403 ohne Recht, ok mit Recht in der Abteilung, ok als Bereichsadministrator), `TestReopenReasonRequired`, `TestReopenOnlyOpenStatuses`, `TestReopenWritesHistory`, `TestReopenMaintenanceNoReschedule` (erneuter Abschluss: `next_due_at` unverändert, kein neuer Termin), `TestReopenSetupRunningConflict`, `TestReopenThenArchiveAfterFullDays`, `TestReopenButtonOnlyArchivedWithRight`.
- [ ] **Step 2–3:** umsetzen; Tests → PASS.
- [ ] **Step 4: Commit** „Archiv 0.82.102: aus dem Archiv zurückholen“.

### Task 9: Handbuch, Änderungsprotokoll, Version

**Files:** `VERSION` (0.82.102), `CHANGELOG.md`, `web/templates/help.gohtml` (Vorgänge, Anlagen, Rüstzeiten, Stillstände, Administration/Rechte), `widgets/help_figures.gohtml` (falls Skizze), Kataloge, `AGENTS.md` Punkt 45, Checkliste.

- [ ] CHANGELOG: `### Neu` (Reiter Vorgänge, Archiv im Baum, Zurückholen, Tage je Art), `### Geändert` (Erledigtes wird erst nach X Tagen archiviert und bleibt bis dahin bearbeitbar; Archiviertes ist schreibgeschützt und zählt weiter in Auswertungen), `### Sicherheit` (neue Rechte „aus dem Archiv zurückholen“ an Admin und Manager).
- [ ] `go test ./internal/web -run 'TestHelp|TestChangelog|TestI18n|TestColorLiteralsRatchet' -count=1` → PASS; Commit.

### Abschluss
Voller Lauf (vet, test, Integration), Browserprüfung lokal (Detailseite archiviert grau, Zurückholen-Fenster, Chips, Archiv-Baum, Reiter Vorgänge, Einstellungen; beide Rahmen, Fiori/Fluent, hell/dunkel, 390/1366 px), Schlussprüfung Claude + Codex, Merge mit Dauerfreigabe, Testverbund.
