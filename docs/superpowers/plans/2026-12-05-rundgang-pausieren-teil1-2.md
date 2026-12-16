# Rundgang und Wartung unterbrechen – Bauplan Teil 1 und 2

> **Für die bauende Sitzung:** Aufgabe für Aufgabe abarbeiten (superpowers:executing-plans oder
> superpowers:subagent-driven-development). Jede Aufgabe: Test zuerst, ROT sehen, bauen, GRÜN sehen, committen.

**Goal:** Wartungen mit Checkliste (Rundgänge und normale Wartungen) lassen sich jederzeit unterbrechen und an jedem
Gerät von jeder berechtigten Person fortsetzen – ohne doppelte oder verschwundene Prüfpunkte, ohne still überschriebene
Werte und ohne doppelt gebuchte Zeit.

**Architecture:** Teil 1 macht die Prüfpunkte stabil: Ansehen liest nur (Vorschau aus dem Plan mit Vorschau-Kennungen),
angelegt und abgeglichen wird nur auf Schreibwegen unter einer Sperre je Auftrag in der Datenbank; ein eindeutiger
Index verhindert Doppel; ein Zähler `version` je Punkt macht Überschreiben sichtbar (409). Teil 2 legt Abschnitte
(`maintenance_task_sessions`) an: der erste gespeicherte Punkt öffnet den Abschnitt der Person, **Unterbrechen**
schließt ihn mit Zeit (über die Schreibstelle von „Zeit 1“), Notiz und Station und setzt den Auftrag auf „wartet“ mit
Schild „unterbrochen“; **Fertig** schließt alle Abschnitte; ein Hintergrundlauf schließt vergessene Abschnitte nach
2 Stunden mit einem gelben Zeiteintrag.

**Tech Stack:** Go (chi, pgx v5), PostgreSQL, html/template + htmx, Skripte unter `web/static/ui/`, Tests mit
`-tags integration` gegen die Labor-Datenbank (`PDH_TEST_DSN`), Skripttests mit Node.

**Spec:** `docs/superpowers/specs/2026-12-05-rundgang-pausieren-design.md` (mit den Entscheidungen des Anwenders vom
05.12.2026). Gebaut wird nach dem 12.12.2026.

## Voraussetzungen

- **„Zeit 1“ ist auf `main`** (Plan `docs/superpowers/plans/2026-12-05-zeit1-harte-regeln.md` im Arbeitsordner von
  „Zeit 1“): Paket `internal/core/timecheck` (`Lock`, `StaleAfter`, `Writer` mit `InTx`, `Create`, `Stop`, `Delete`,
  `Confirm`, `Check`; `Entry`, `Opts`, `Result`, `Mode` = `Strict`/`FitGap`), Auslöser gegen Überschneidungen,
  `h.timeWriter()`, `timeWriteStatus(err)`, `timeNote(lang, res)`, `insertTimeEntryID(…, pendingFrom, actor)`.
  Vor Aufgabe 9 prüfen, ob die Namen auf `main` so heißen; Abweichungen in Aufgabe 9 nachziehen, nicht umgehen.
- Branch ab dem dann aktuellen `main`. Migrationen: **nächste freie Nummer, beim Bau gegen `main` prüfen** (am
  05.12.2026: `main` bei 255, 256 bis 258 auf anderen Branches in Arbeit). Versionen: **Teil 1 und Teil 2 je die
  nächste Korrekturversion** (eigener Eintrag in `CHANGELOG.md`).
- Neue Migrationen in `migrations/checksums.txt` eintragen:
  `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.

## Global Constraints

- **Ansehen schreibt nie.** Kein `GET` (Assistent, Auftragsseite, Rundgänge, Board, Leitstand, App, `/api/v1`) legt
  Punkte oder Abschnitte an oder ändert sie – auch nicht „nur wenn leer“. Gilt besonders am Spiegel (Lesezugriff,
  SQLSTATE 25006).
- **Sperr-Reihenfolge:** erst `maintenance.LockTask` (Auftrag), dann `timecheck.Lock` (Person), dann Zeilen
  `FOR UPDATE`. Nie umgekehrt. Die Schreibstelle von „Zeit 1“ sperrt die Person selbst noch einmal – das ist in
  derselben Transaktion unschädlich.
- **Zeit nur über `timecheck.Writer`** (bzw. die von „Zeit 1“ umgestellten Helfer `insertTimeEntryID`, `workStopTx`).
  Kein eigenes `INSERT`/`UPDATE` auf `time_entries` in diesem Paket.
- **Rechte am Datensatz:** jede neue Aktion prüft über `completionKind` bzw. `h.hasPermRec(r, recht,
  "maintenance_task", id)` (Abteilung). Keine neue Prüfung mit `h.hasPerm`.
- **Fehlertexte** an die Oberfläche nur über `database.UserError` / `h.errText` / `h.closeErrText` /
  `response.Fail`; Ablehnungen von Auslösern (`*database.Refusal`) behalten ihren Satz, alles Technische wird zum
  allgemeinen Satz.
- **Neue IDs** mit `pdh_uuid_v7()` (`TestUUIDv7Policy`). Neue Verlaufs-Aktionen bekommen eine Beschriftung in
  `historyActionLabels` (`TestHistoryActionsCovered`).
- **Oberfläche:** Farben, Abstände, Ecken nur aus `tokens.css` (`--warn`, `--warn-soft`, `--sp-*`, `--r-*`), beide
  Stile, hell und dunkel; kein neuer fester Farbwert (`TestColorLiteralsRatchet`). Neue Skripte nach
  `web/static/ui/`, ohne Vorlagen-Syntax (`TestUIFilesNoTemplateSyntax`). Neue Texte über `{{t "…"}}` und in
  `web/i18n/{en,mk,ro,tr}.json` nur **anhängen** (`TestI18nCatalogsComplete`).
- Neu-anlegen- und Fertigstellen-Assistent bleiben in beiden Rahmen erreichbar (`TestFrameHasWizards`); die Kopfzeile
  des neuen Rahmens bekommt keine Knöpfe – neue Funktionen ins Menüband.
- Tests räumen ihre Daten selbst auf (`t.Cleanup`, Namen mit Zeitsuffix `sfx`). In Dokumenten und Tests keine internen
  Adressen und keine Zugangsdaten (Testadressen aus `192.0.2.0/24` bzw. die vorhandenen Helfer).

## Review Focus

Die fünf wahrscheinlichsten Fehler. Jeder hat einen Test in der Aufgabe, die den Code baut.

1. **Ansehen schreibt doch** (ein übersehener `GET`-Weg ruft noch den Aufbau auf, z. B. `/api/v1/maintenance/tasks/
   {id}/steps` in `maintenance/api.go`) → `TestStepsViewReadOnly`, `TestCompletionViewsReadOnly` (Aufgabe 3) mit einem
   Pool `default_transaction_read_only=on`.
2. **Doppelte Punkte oder wechselnde Kennungen** bei gleichzeitigem Öffnen/Speichern → `TestEnsureStepsConcurrent`,
   `TestEnsureStepsKeepsIDs` (Aufgabe 2), `TestMigrationStepsStable` (Aufgabe 1).
3. **Still überschriebener Wert** (Version nicht geprüft, oder Prüfung auf dem Vorschau-Weg vergessen) →
   `TestSaveStepVersionConflict` (Aufgabe 4), Web- und App-409.
4. **Doppelt gebuchte Zeit** (Doppelklick, zweites Gerät, laufende Uhr plus Minuten, Terminal-Arbeit plus Minuten,
   Fertig nach Unterbrechen) → `TestPauseBooksOnce`, `TestPauseStopsClock`, `TestPauseStopsTerminalWork`,
   `TestPauseSecondDevice` (Aufgabe 9), `TestFinishClosesSessions` (Aufgabe 10).
5. **Rechte zu weit** (Erweiterung um `maintenance.complete` öffnet fremde Abteilungen, Betrachter, oder ein
   Leitstand-Token für Auftrag A unterbricht Auftrag B) → `TestMaintCompleteRightContinues` (Aufgabe 8),
   `TestPauseTokenScope` (Aufgabe 9).

---

## Teil 1 – Punkte stabil

### Aufgabe 1: Migration „Punkte stabil“ – Doppel aufräumen, eindeutige Indizes, Version je Punkt

**Files:**
- Create: `migrations/<nächste freie Nummer>_maintenance_steps_stable.up.sql` (und `.down.sql` nach dem Muster der
  Nachbarn, falls dort üblich)
- Modify: `migrations/checksums.txt`
- Test: `internal/modules/maintenance/migration_steps_stable_integration_test.go`

**Interfaces:**
- Consumes: Tabelle `maintenance_task_steps` (Migration 101/102), `attachments (ref_type, ref_id)`,
  `RefChecklistResultImage = "maint_check_result"`, Testhelfer `testPool`, `mustT`, `copyMigrations`
  (`migration_integration_test.go`), `database.RunMigrations`.
- Produces (Schema):
  - `maintenance_task_steps.version int NOT NULL DEFAULT 0`
  - `maintenance_task_steps.updated_by uuid NULL REFERENCES users(id) ON DELETE SET NULL`
  - `UNIQUE INDEX idx_mts_plan_item ON maintenance_task_steps (task_id, plan_checklist_id, template_item_id)
    WHERE plan_checklist_id IS NOT NULL AND template_item_id IS NOT NULL`
  - `UNIQUE INDEX idx_mts_extra_item ON maintenance_task_steps (task_id, template_id, template_item_id)
    WHERE plan_checklist_id IS NULL AND template_id IS NOT NULL AND template_item_id IS NOT NULL`
  - Testhelfer `migNumber(t, suffix string) int` (liest die Nummer aus dem Dateinamen in `migrations/`).

- [ ] **Step 1: Test schreiben** – `TestMigrationStepsStable`: eigene Datenbank wie `TestMigration101WithOldData`
  (anlegen, `copyMigrations(t, dir, migNumber(t, "maintenance_steps_stable")-1)`, migrieren), dann Doppel einfügen:
  - Fall A: zwei Zeilen `(task, pcl, item)`, die jüngere mit Wert `"7,8"` → bleibt die mit Wert.
  - Fall B: zwei leere Zeilen, an der jüngeren ein Foto (`attachments` mit `ref_type='maint_check_result'`) → bleibt
    die mit Foto.
  - Fall C: zwei leere Zeilen ohne Foto → bleibt die älteste (`created_at`, dann `id`).
  - Fall D: beide mit Wert, beide mit Foto → bleibt die mit dem jüngsten `checked_at`; das Foto der anderen hängt danach
    an der verbleibenden (`ref_id` umgehängt), nichts gelöscht.
  - Fall E: Doppel bei `plan_checklist_id IS NULL` (Zusatz-Checkliste) → wie A bis D.
  - Dann die neue Migration einspielen und prüfen: je Schlüssel genau eine Zeile, Fotos vollständig, `version = 0`;
    ein zweites `INSERT` desselben Schlüssels scheitert mit 23505.
  - Datenbank am Ende mit `DROP DATABASE … WITH (FORCE)` entfernen (wie im Vorbild).
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/modules/maintenance -run TestMigrationStepsStable`
  (scheitert: Datei fehlt).
- [ ] **Step 3: Migration schreiben** – Reihenfolge in einer Transaktion: Spalten anlegen; Gewinner je Schlüssel mit
  `ROW_NUMBER() OVER (PARTITION BY … ORDER BY (value<>'' OR done) DESC, has_photo DESC, checked_at DESC NULLS LAST,
  created_at, id)`; Fotos der Verlierer per `UPDATE attachments SET ref_id = <Gewinner>` umhängen; Verlierer löschen;
  beide Indizes anlegen. Kein `CONCURRENTLY` (läuft in der Transaktion der Migration).
- [ ] **Step 4: Prüfsumme eintragen** – `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- [ ] **Step 5: GRÜN** – Test aus Step 2 und `go test ./pkg/database`.
- [ ] **Step 6: Commit** – „Wartung: Prüfpunkte je Auftrag eindeutig, Doppel aufgeräumt (Migration)“.

### Aufgabe 2: Sperre je Auftrag und Abgleich statt Löschen und Neuanlegen

**Files:**
- Create: `internal/modules/maintenance/steps_sync.go`
- Modify: `internal/modules/maintenance/steps.go` (`BuildSteps` entfällt; `AddTemplateSteps` unter der Sperre),
  `internal/modules/maintenance/repo_plans.go` (`UpdatePlan` Zeile mit `BuildSteps(ctx, taskID, true)`),
  `internal/modules/maintenance/service.go` (`Complete`: `BuildSteps(…, false)`),
  `internal/web/completion.go` (`completionChecklistDone`)
- Test: `internal/modules/maintenance/steps_sync_integration_test.go`; bestehende Tests mit `BuildSteps`
  (`service_integration_test.go` Zeile mit `repo.BuildSteps(ctx, task.ID, true)`, `migration_integration_test.go`
  mit `repo.BuildSteps(ctx, open, false)`) auf `EnsureSteps` umstellen.

**Interfaces:**
- Consumes: `Repository.dueChecklists(ctx, planID, due)`, `Repository.stepsTouched(ctx, taskID)` (wird zu einer
  Variante mit `pgx.Tx`), Indizes aus Aufgabe 1.
- Produces:
  ```go
  // TaskLockPrefix: Vorsatz der Sperre je Wartungsauftrag (neben timecheck.LockPrefix "zeit:").
  const TaskLockPrefix = "wartung:"
  // LockTask sperrt den Auftrag bis zum Ende der Transaktion – auf beiden Servern (Datenbank, nicht Prozess).
  func LockTask(ctx context.Context, tx pgx.Tx, taskID string) error
  // EnsureStepsTx gleicht die Punkte eines offenen Plan-Auftrags mit dem Plan ab (unter LockTask):
  // fehlende dazu, entfallene unberührte weg, vorhandene behalten Kennung und Werte. Ist schon etwas
  // erfasst (Wert, Haken, Foto), bleibt die Liste wie sie ist. Zusatz-Checklisten (plan_checklist_id NULL)
  // bleiben unberührt. Ohne Plan oder abgeschlossen: nichts.
  func (r *Repository) EnsureStepsTx(ctx context.Context, tx pgx.Tx, taskID string) error
  // EnsureSteps: eigene Transaktion mit LockTask + EnsureStepsTx.
  func (r *Repository) EnsureSteps(ctx context.Context, taskID string) error
  ```

- [ ] **Step 1: Tests schreiben**
  - `TestEnsureStepsConcurrent`: Plan mit zwei Stationen und je drei Punkten; zwei Goroutinen rufen gleichzeitig
    `EnsureSteps` auf dem frischen Auftrag (zehn Durchläufe) → je `(pcl, item)` genau eine Zeile, kein Fehler.
  - `TestEnsureStepsKeepsIDs`: `EnsureSteps`, Kennungen merken; Punkt an der Checkliste dazu, ein anderer entfernt
    (`DeleteTemplateItem`), `EnsureSteps` → alte Kennungen unverändert, neuer Punkt da, entfernter weg; eine
    Zusatz-Checkliste (`AddTemplateSteps`) bleibt in jedem Fall stehen.
  - `TestEnsureStepsTouchedStable`: ein Punkt erfasst, Planänderung, `EnsureSteps` → Liste unverändert.
  - `TestEnsureStepsDueChange`: Station mit Monatsrhythmus, Fälligkeit verschoben (`UpdateDueDate`), unberührt →
    `EnsureSteps` nimmt die Station dazu bzw. weg wie heute `BuildSteps`.
  - `TestAddTemplateStepsTwice`: zweimal gleichzeitig `AddTemplateSteps` derselben Checkliste → eine gelingt, die
    andere meldet „Diese Checkliste ist schon am Auftrag“ (kein 23505 an der Oberfläche).
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/modules/maintenance -run 'TestEnsureSteps|TestAddTemplateStepsTwice'`.
- [ ] **Step 3: Bauen** – `LockTask` mit `SELECT pg_advisory_xact_lock(hashtextextended($1 || $2::text, 0))`
  (Muster `timecheck.Lock`). `EnsureStepsTx`: Auftrag lesen (`plan_id`, `due_date`, `status`); Sollliste aus
  `dueChecklists` und den aktiven Punkten der Vorlagen, Reihenfolge wie heute (`(k+1)*1000 + ROW_NUMBER()`);
  `INSERT … ON CONFLICT (task_id, plan_checklist_id, template_item_id) WHERE … DO UPDATE SET sort_order, label,
  description, item_type, required, unit, target/min/max, checklist_name, station_infra_id, station_name` (nur
  solange unberührt), `DELETE` der Plan-Punkte, die nicht mehr in der Sollliste sind. `AddTemplateSteps` nimmt
  `LockTask` und prüft „schon am Auftrag“ in derselben Transaktion. `UpdatePlan`, `Service.Complete`,
  `completionChecklistDone` rufen `EnsureSteps` statt `BuildSteps`. `BuildSteps` löschen.
- [ ] **Step 4: GRÜN** – Tests aus Step 2, dazu `TestRoundIntegration`, `TestServiceFlowIntegration`,
  `TestMigration101WithOldData`, `TestBoardMaintenanceFlowIntegration`.
- [ ] **Step 5: Commit** – „Wartung: Prüfpunkte abgleichen statt neu aufbauen, Sperre je Auftrag“.

### Aufgabe 3: Nur lesendes Ansehen mit Vorschau-Kennungen

**Files:**
- Modify: `internal/modules/maintenance/steps.go` (neu `StepsView`, `ResolveStepTx`), `service.go` (`Steps` liest
  nur), `api.go` (`GetSteps` nutzt den lesenden Weg),
  `internal/web/completion.go` (`CompletionInfoWeb`, `CompletionStepPhotoWeb`),
  `internal/web/maintenance_web.go` (`MaintenanceTaskDetail`), `internal/web/app_work.go` (Einzelansicht),
  `internal/web/app_work_actions.go` (`AppWorkStepAPI`)
- Test: `internal/modules/maintenance/steps_view_integration_test.go`,
  `internal/web/maint_steps_readonly_integration_test.go`

**Interfaces:**
- Produces:
  ```go
  // StepRef: Vorschau-Kennung eines Punkts, der noch nicht angelegt ist: "<plan_checklist_id>.<template_item_id>".
  func StepRef(planChecklistID, templateItemID string) string
  func ParseStepRef(ref string) (planChecklistID, templateItemID string, ok bool)
  // StepsView: wie der Auftrag jetzt aussieht – ohne zu schreiben. Ist etwas erfasst, oder ist der Auftrag
  // ohne Plan oder abgeschlossen: die gespeicherten Punkte (Repository.Steps). Sonst die Sollliste aus dem Plan;
  // vorhandene Zeilen behalten ihre Kennung, fehlende bekommen StepRef. Zusatz-Checklisten gespeichert dazu.
  func (r *Repository) StepsView(ctx context.Context, taskID string) ([]*TaskStep, error)
  // ResolveStepTx: aus Kennung oder StepRef die gespeicherte Kennung (vorher EnsureStepsTx).
  func (r *Repository) ResolveStepTx(ctx context.Context, tx pgx.Tx, taskID, ref string) (string, error)
  func (r *Repository) ResolveStep(ctx context.Context, taskID, ref string) (string, error) // eigene Transaktion
  var ErrStepNotFound = inputErr("Punkt nicht gefunden")                                         // → 404
  var ErrStepGone = errors.New("Die Checkliste wurde inzwischen geändert – bitte neu laden.")     // → 409
  ```
  `Repository.Steps` bleibt „nur gespeicherte Zeilen“ (Protokoll `maintenance_protocol.go`). `Service.Steps` ruft
  `StepsView`. `ErrStepNotFound` als Wächter mit `errors.Is` (Muster `inputErr` beibehalten).
- Consumes: `EnsureStepsTx`, `LockTask` (Aufgabe 2).

- [ ] **Step 1: Tests schreiben**
  - `TestStepsViewReadOnly`: frischer Plan-Auftrag; zweiter Pool mit `RuntimeParams["default_transaction_read_only"]
    = "on"` (wie am Spiegel); `NewService(NewRepository(roPool)).Steps` liefert alle Punkte mit `StepRef`-Kennungen,
    kein Fehler, Zeilenzahl in `maintenance_task_steps` vorher = nachher = 0.
  - `TestStepRefResolve`: `SaveStep` mit `StepRef` → Zeilen angelegt, Antwort trägt die echte Kennung; zweites Gerät
    speichert mit derselben `StepRef` → dieselbe Zeile; `StepRef` eines inzwischen entfernten Punkts → `ErrStepGone`;
    fremde UUID → `ErrStepNotFound`.
  - `TestCompletionViewsReadOnly` (web): Handler mit dem Lese-Pool; `CompletionInfoWeb`,
    `MaintenanceTaskDetail`, App-Einzelansicht und `GET /api/v1/maintenance/tasks/{id}/steps` → 200, keine
    Zeile angelegt, kein Eintrag mit 25006 im Protokoll.
  - `TestStepPhotoWithRef` (web): Foto an eine `StepRef` → Punkt angelegt, Foto hängt an der echten Kennung.
  - `TestAppStepAcceptsRef` (web): `POST /api/app/v1/work/maintenance/{id}/steps/<StepRef>` → 200 (ältere App-Stände,
    die die Vorschau-Kennung aus der Einzelansicht zurückschicken, funktionieren weiter).
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/modules/maintenance ./internal/web -run 'StepsView|StepRef|ViewsReadOnly|PhotoWithRef|AppStepAcceptsRef'`.
- [ ] **Step 3: Bauen** – `StepsView` rechnet die Sollliste mit denselben Abfragen wie `EnsureStepsTx` (eine
  gemeinsame Funktion `wantedSteps(ctx, q, taskID)`, damit beide nie auseinanderlaufen). `Service.SaveStep` und das
  Foto lösen zuerst auf (`ResolveStep`). `AppWorkStepAPI`: statt `bareUUIDRe` allein auch `ParseStepRef`; die
  `EXISTS`-Abfrage entfällt, die Auflösung macht der Dienst (`ErrStepNotFound` → `appNotFoundErr`, `ErrStepGone` →
  409 `app_conflict`). Assistent (`completion_wizard.gohtml`, `ckSave`): nach dem Speichern `c.id = d.data.id`.
- [ ] **Step 4: GRÜN** – Tests aus Step 2 und die Wartungs-Tests aus Aufgabe 2.
- [ ] **Step 5: Commit** – „Wartung: Ansehen schreibt nicht mehr, Vorschau-Kennungen bis zum ersten Punkt“.

### Aufgabe 4: Prüfung je Punkt – Version, 409 in Web, App und Schnittstelle

**Files:**
- Modify: `internal/modules/maintenance/steps.go` (`SaveStepTx`), `model.go` (`TaskStep.Version`,
  `TaskStep.UpdatedBy`), `service.go` (`SaveStepWith`), `api.go` (`SaveStep`: 409),
  `internal/web/completion.go` (`CompletionStepWeb`), `internal/web/app_work_actions.go`, `internal/web/app_work.go`
  (`version` je Punkt), `web/templates/widgets/completion_wizard.gohtml` (`ckSave`, Rückfrage)
- Test: `internal/modules/maintenance/step_version_integration_test.go`,
  `internal/web/maint_step_conflict_integration_test.go`, `internal/web/completion_wizard_stale_test.go` (ergänzen)

**Interfaces:**
- Produces:
  ```go
  type StepSave struct {
      TaskID, StepRef, Value string
      Done                   bool
      UserID                 string
      Version                *int // Stand, auf dem die Eingabe beruht; nil = ohne Prüfung (ältere App, /api/v1)
  }
  // StepConflict: der Punkt wurde inzwischen mit einem anderen Wert gespeichert.
  type StepConflict struct {
      Current *TaskStep // jetziger Stand samt Version
      By      string    // Name (updated_by, sonst checked_by)
      At      time.Time // updated_at
  }
  func (e *StepConflict) Error() string // "Inzwischen von <By> erfasst: <Wert> (<HH:MM>)."
  func (r *Repository) SaveStepTx(ctx context.Context, tx pgx.Tx, in StepSave) (*TaskStep, error)
  func (s *Service) SaveStepWith(ctx context.Context, in StepSave) (*TaskStep, error) // Transaktion, LockTask, Resolve
  // bleibt (Version nil): func (s *Service) SaveStep(ctx, taskID, stepID, value string, done bool, userID string)
  ```
  Antwort `POST /complete/maintenance/{id}/steps/{stepID}` bei Konflikt: `409 {"success":false,"conflict":true,
  "error":"<Satz>","data":<TaskStep>}`; App: `409 app_conflict` mit dem Satz. JSON je Punkt: `"version"`.
- Consumes: `ResolveStepTx` (Aufgabe 3).

- [ ] **Step 1: Tests schreiben**
  - `TestSaveStepVersionConflict`: Version 0 speichern → Version 1; mit Version 0 und anderem Wert → `*StepConflict`
    (Wert, Name, Zeit), Zeile unverändert; mit Version 0 und **gleichem** Wert → kein Fehler, Version bleibt 1;
    ohne Version → überschreibt (heutiges Verhalten), Version 2; Foto ändert die Version nicht; Zurücksetzen
    (leer) zählt als Wert, `updated_by` bleibt die Person, die zurückgesetzt hat.
  - `TestCompletionStepConflict409` (web): wie oben über `CompletionStepWeb` → 409 mit `conflict:true` und dem
    jetzigen Punkt.
  - `TestAppStepConflict` (web): App mit veralteter `version` → 409 `app_conflict`; ohne `version` → 200.
  - `TestRESTStepConflict`: `POST /api/v1/maintenance/tasks/{id}/steps/{stepID}` (`maintenance/api.go`, `SaveStep`)
    mit `version` → 409; ohne `version` → 200 wie heute.
  - `completion_wizard_stale_test.go`: die Vorlage enthält die Behandlung von 409 mit `conflict` (Knöpfe
    „Übernehmen“ und „Meinen Wert speichern“), und `ckSave` schickt `version` mit.
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/modules/maintenance ./internal/web -run 'Conflict|Version'`
  und `go test ./internal/web -run TestCompletionWizard`.
- [ ] **Step 3: Bauen** – `SaveStepTx`: `SELECT … FOR UPDATE`; Wert wie heute normalisieren (Abhaken → „erledigt“,
  Zahl prüfen); `Version != nil && *Version != row.version && (wert, done) != gespeichert` → `StepConflict`;
  gleicher Wert → gespeicherten Punkt zurück, nichts schreiben; sonst `UPDATE … version = version + 1,
  updated_by = $user`. Assistent: bei 409 mit `conflict` unter dem Punkt „Inzwischen von Eva Muster erfasst: 12,4 bar
  (10:42)“ mit **Übernehmen** (fremden Wert in die Eingabe, Version übernehmen) und **Meinen Wert speichern**
  (erneut mit der neuen Version). Weitergehen im Assistenten wartet, bis entschieden ist.
- [ ] **Step 4: GRÜN** – Tests aus Step 2.
- [ ] **Step 5: Commit** – „Wartung: geänderte Prüfpunkte werden gemeldet statt still überschrieben“.

### Aufgabe 5: Teil 1 abschließen – Version, Änderungsprotokoll, Handbuch-Satz, Prüfung

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `web/templates/help.gohtml` (Kapitel `maintenance`, Kasten
  „Kontrollrundgang“: ein Satz zur Rückfrage bei gleichzeitig geändertem Punkt), `web/i18n/{en,mk,ro,tr}.json`
  (neue Texte aus Aufgabe 3 und 4 anhängen)

- [ ] **Step 1:** `git show origin/main:VERSION` lesen; nächste Korrekturversion in `VERSION`, Eintrag
  `## [x.y.z] – JJJJ-MM-TT` oben in `CHANGELOG.md`:
  - `### Behoben`: Öffnen zwei Geräte dieselbe Wartung, entstehen keine doppelten Prüfpunkte mehr, und gespeicherte
    Werte gehen nicht mehr verloren.
  - `### Behoben`: Das bloße Ansehen einer Wartung ändert nichts mehr (auch nicht am Spiegel).
  - `### Neu`: Hat jemand einen Prüfpunkt inzwischen geändert, zeigt das PDH dessen Wert und fragt, welcher gilt.
- [ ] **Step 2:** `go vet ./...`, `go vet -tags integration ./...`, `go test ./...`, Integrationstests der Pakete
  `internal/modules/maintenance` und `internal/web` (`-run 'Maint|Round|Step|Completion|Board'`),
  `TestChangelogMatchesVersion`, `TestI18nCatalogsComplete`, `TestHelpChaptersMatch`.
- [ ] **Step 3: Browser** (lokal gegen die Labor-Datenbank): Assistent einer Rundgang-Wartung in zwei Fenstern
  derselben Person, ein Punkt in beiden ändern → Rückfrage erscheint; neuer und klassischer Rahmen; Fiori/Fluent,
  hell/dunkel, 390 und 1366 px.
- [ ] **Step 4: Commit** – „Version x.y.z: Wartung – Prüfpunkte stabil“.

---

## Teil 2 – Unterbrechen und Weitermachen in der Weboberfläche

### Aufgabe 6: Migration und Speicher der Abschnitte

**Files:**
- Create: `migrations/<nächste freie Nummer>_maintenance_task_sessions.up.sql`,
  `internal/modules/maintenance/sessions.go`
- Modify: `migrations/checksums.txt`
- Test: `internal/modules/maintenance/sessions_integration_test.go`

**Interfaces:**
- Produces (Schema): Tabelle `maintenance_task_sessions` wie im Entwurf: `id uuid PRIMARY KEY DEFAULT
  pdh_uuid_v7()`, `task_id uuid NOT NULL REFERENCES maintenance_tasks(id) ON DELETE CASCADE`, `user_id uuid NOT NULL
  REFERENCES users(id) ON DELETE CASCADE`, `started_at`, `last_step_at timestamptz NOT NULL`, `ended_at timestamptz`,
  `end_kind text CHECK (end_kind IN ('paused','finished','auto','closed_by_other'))`, `station_infra_id uuid
  REFERENCES infrastructure(id) ON DELETE SET NULL`, `station_name text NOT NULL DEFAULT ''`, `note text NOT NULL
  DEFAULT '' CHECK (char_length(note) <= 500)`, `origin_via text NOT NULL DEFAULT 'pdh'`, `time_entry_id uuid
  REFERENCES time_entries(id) ON DELETE SET NULL`, `created_at`; `CHECK ((ended_at IS NULL) = (end_kind IS NULL))`;
  `UNIQUE (task_id, user_id) WHERE ended_at IS NULL`; Index `(task_id, ended_at DESC)`; Index `(last_step_at) WHERE
  ended_at IS NULL` (für Aufgabe 13).
- Produces (Go):
  ```go
  const (EndPaused = "paused"; EndFinished = "finished"; EndAuto = "auto"; EndClosedByOther = "closed_by_other")
  type Session struct {
      ID, TaskID, UserID, UserName           string
      StartedAt, LastStepAt                  time.Time
      EndedAt                                *time.Time
      EndKind, StationInfraID, StationName   string
      Note, OriginVia, TimeEntryID           string
  }
  // TouchSessionTx: offenen Abschnitt der Person anlegen oder last_step_at fortschreiben (ein Abschnitt je
  // Person und Auftrag). opened = neu angelegt. startedAt gilt nur beim Anlegen.
  func TouchSessionTx(ctx context.Context, tx pgx.Tx, taskID, userID, via string, startedAt, now time.Time) (s *Session, opened bool, err error)
  func OpenSessionTx(ctx context.Context, tx pgx.Tx, taskID, userID string) (*Session, error) // FOR UPDATE, nil = keiner
  func OpenSessionsTx(ctx context.Context, tx pgx.Tx, taskID string) ([]*Session, error)      // FOR UPDATE
  type SessionEnd struct {
      Kind, StationInfraID, StationName, Note, TimeEntryID string
      At time.Time
  }
  func EndSessionTx(ctx context.Context, tx pgx.Tx, id string, e SessionEnd) error // nur offene, sonst ErrSessionClosed
  var ErrSessionClosed = errors.New("Der Abschnitt ist schon beendet.")
  func (r *Repository) Sessions(ctx context.Context, taskID string) ([]*Session, error) // alle, neueste zuerst
  type PauseInfo struct {
      Paused, Auto               bool   // Schild „unterbrochen“ bzw. „(automatisch)“
      By, StationName, Note      string
      At                         time.Time
      StationNo, StationCount    int
      Filled, Total              int
      Working                    []Session // offene Abschnitte (wer arbeitet gerade)
  }
  // PauseInfos: je Auftrag der Stand für Listen, Board, Leitstand (eine Abfrage für alle Kennungen).
  // Paused = Status 'pending' UND kein offener Abschnitt UND letzter beendeter Abschnitt paused/auto.
  func (r *Repository) PauseInfos(ctx context.Context, taskIDs []string) (map[string]PauseInfo, error)
  ```
- Consumes: `LockTask` (Aufgabe 2), `StepSummaries` (Fortschritt).

- [ ] **Step 1: Tests schreiben** – `TestSessionOnePerPerson` (zweimal `TouchSessionTx` → dieselbe Kennung,
  `opened` nur beim ersten; zweite Person → zweite Zeile), `TestSessionEndOnce` (zweites `EndSessionTx` →
  `ErrSessionClosed`), `TestSessionCascade` (Auftrag löschen → Abschnitte weg), `TestPauseInfos` (Regel „Paused“ in
  allen vier Fällen: offen/pending ohne Abschnitt/pending mit offenem Abschnitt/letzter `finished`),
  `TestSessionNoteLimit` (501 Zeichen → Fehler der Datenbank, in Go vorher abgewiesen).
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/modules/maintenance -run 'TestSession|TestPauseInfos'`.
- [ ] **Step 3: Bauen** – Migration, Prüfsumme (`PDH_MIGRATIONS_APPEND=1 …`), `sessions.go`. `PauseInfos` mit
  `DISTINCT ON (task_id)` für den letzten beendeten Abschnitt und `StepSummaries` für den Fortschritt.
- [ ] **Step 4: GRÜN** – Tests aus Step 2, `TestUUIDv7Policy`, `TestMigrationsFrozen`.
- [ ] **Step 5: Commit** – „Wartung: Abschnitte je Person (Migration)“.

### Aufgabe 7: Erster Punkt öffnet den Abschnitt und setzt „in Arbeit“

**Files:**
- Modify: `internal/modules/maintenance/steps.go` (`SaveStepTx`), `service.go` (`StepSave` um `Via`, `OpenedAt`),
  `internal/web/completion.go` (`CompletionStepWeb`, neu `completionVia`), `internal/web/app_work_actions.go`
  (`Via: "app"`), `maintenance/api.go` (`Via: "api"`), `web/templates/widgets/completion_wizard.gohtml`
  (`opened_at` beim Öffnen merken und mitschicken)
- Test: `internal/modules/maintenance/sessions_step_integration_test.go`, `internal/web/maint_session_via_integration_test.go`

> **Hinweis (Schlussprüfung Teil 1):** Die Auftragszeile in `SaveStepTx` gleich mit `FOR NO KEY UPDATE` statt
> `FOR SHARE` sperren (der Statuswechsel auf `in_progress` schreibt sie), Test gegen ein gleichzeitiges `markDone`
> (Fertig im selben Augenblick wie der erste Punkt → kein 40P01, der Auftrag bleibt erledigt).

**Interfaces:**
- Produces:
  ```go
  // StepSave bekommt dazu:
  //   Via      string     // origin_via des Abschnitts: "pdh", "terminal_karte", "terminal_gewaehlt", "leitstand", "app", "api"
  //   OpenedAt *time.Time // Öffnen des Assistenten = Beginn eines neuen Abschnitts; nil, älter als 12 h oder in der Zukunft = jetzt
  // completionVia: Herkunft einer Anfrage an /complete/… (Leitstand- oder Terminal-Token, sonst "pdh").
  func (h *Handler) completionVia(r *http.Request) string
  ```
  Regel in `SaveStepTx`: nach dem Schreiben `TouchSessionTx` (auch beim Zurücksetzen eines Werts – die Person
  arbeitet); ist der Auftrag `open` oder `pending`: `status = 'in_progress', started_at = COALESCE(started_at, now())`
  (Verlaufseintrag „Status“ wie beim Starten). Ein Konflikt (Aufgabe 4) öffnet keinen Abschnitt.
- Consumes: `TouchSessionTx` (Aufgabe 6), `boardCompleteClaims(r)` mit `claims["tv"]` (`vorgViaKarte`,
  `vorgViaGewaehlt`), `zeitViaPDH`.

- [ ] **Step 1: Tests schreiben** – `TestFirstStepOpensSession` (offener Auftrag, erster Punkt → Abschnitt mit
  `started_at = OpenedAt`, Status `in_progress`; zweiter Punkt → derselbe Abschnitt, `last_step_at` weiter; Gerät
  gewechselt, dieselbe Person → derselbe Abschnitt; zweite Person → eigener Abschnitt; Status `pending` nach
  „Warten“ → erster Punkt setzt `in_progress`), `TestOpenedAtClamped` (zukünftig oder älter als 12 h → jetzt),
  `TestCompletionViaToken` (web: ohne Token `pdh`, Leitstand-Token `leitstand`, Terminal-Token mit Karte
  `terminal_karte`).
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/modules/maintenance ./internal/web -run 'FirstStepOpensSession|OpenedAt|CompletionVia'`.
- [ ] **Step 3: Bauen** – wie oben; Assistent merkt `opened_at` beim Öffnen (`pdhComplete`) und schickt es mit
  jedem Punkt.
- [ ] **Step 4: GRÜN** – Tests aus Step 2, `TestBoardMaintenanceFlowIntegration`, Terminal-Tests
  `TestTerminalVorgaenge*`.
- [ ] **Step 5: Commit** – „Wartung: erster erfasster Punkt beginnt den Abschnitt der Person“.

### Aufgabe 8: Weitermachen darf, wer Wartungen der Abteilung abschließen darf

**Files:**
- Modify: `internal/web/completion.go` (`completionKind`, Prüfung um `hasPermRec(DonePerm)` für `maintenance`),
  `internal/web/work_frame.go` (`buildWorkRecActs`: Durchführen auch mit `maintenance.complete`),
  `internal/web/app_work.go` (`p.Step` auch mit `maintenance.complete`)
- Test: `internal/web/maint_continue_rights_integration_test.go`, `internal/web/work_frame_test.go` (ergänzen)

**Interfaces:**
- Consumes: `completionKinds["maintenance"]` (`EditPerm maintenance.edit`, `DonePerm maintenance.complete`),
  `h.hasPermRec(r, perm, "maintenance_task", id)`, `completionInvolved`, Testumgebung `newWFEnv(t)` mit `roleUser`,
  `grant`, `warm`.
- Produces: keine neue Signatur; Regel „Assistent öffnen, Punkte, Unterbrechen = `maintenance.edit` ODER
  `maintenance.complete` (je Abteilung des Auftrags) ODER beteiligt“ – nur für die Art `maintenance`.

- [ ] **Step 1: Tests schreiben** – `TestMaintCompleteRightContinues`: Rolle nur mit `maintenance.complete` in
  Abteilung A, nicht zugewiesen → `GET /complete/maintenance/{id}` 200, Punkt 200; Auftrag in Abteilung B → 403;
  Betrachter (`maintenance.view`) → 403; Ticket mit `tickets.resolve` ohne Beteiligung → unverändert wie heute
  (keine Ausweitung auf andere Arten). `work_frame_test.go`: `buildWorkRecActs` mit nur `maintenance.complete` →
  `Complete.OK`.
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/web -run 'MaintCompleteRightContinues|WorkRecActs'`.
- [ ] **Step 3: Bauen** – drei Stellen wie oben, je eine Zeile; keine anderen Arten berühren.
- [ ] **Step 4: GRÜN** – dazu `TestWorkFrame*`, `TestApp*Work*`.
- [ ] **Step 5: Commit** – „Wartung: weitermachen auch mit ‚Wartung abschließen‘ in der Abteilung“.

### Aufgabe 9: Unterbrechen am Server – Zeit über „Zeit 1“, genau einmal

**Files:**
- Create: `internal/web/maint_pause.go`
- Modify: `internal/web/handler.go` (Route `POST /complete/{type}/{id}/pause` neben den Routen des Assistenten),
  `internal/web/global_dashboard_complete.go` (`boardCompleteClaims`: Pfad `base+"/pause"` zulassen),
  `internal/web/record_links.go` (`historyActionLabels["paused"] = "Unterbrochen"`)
- Test: `internal/web/maint_pause_integration_test.go`

**Interfaces:**
- Produces:
  ```go
  type maintPauseRequest struct {
      Once       string   `json:"once"`       // Einmal-Kennung des Fensters (Pflicht)
      Start      string   `json:"start"`      // YYYY-MM-DDTHH:MM (Ortszeit), wie completionRequest
      Minutes    int      `json:"minutes"`    // Pflicht, außer eine Uhr oder Terminal-Arbeit an diesem Auftrag läuft
      Colleagues []string `json:"colleagues"` // gelbe Einträge wie im Assistenten
      Note       string   `json:"note"`       // freiwillig, höchstens 500 Zeichen
      StationID  string   `json:"station_id"` // vorbelegt mit der Station des letzten eigenen Punkts
      OpenedAt   string   `json:"opened_at"`  // Öffnen des Assistenten (RFC 3339)
  }
  // MaintPauseWeb: POST /complete/maintenance/{id}/pause – Antwort {success, data:{minutes, note_text, already}}.
  func (h *Handler) MaintPauseWeb(w http.ResponseWriter, r *http.Request)
  // maintPauseTx: alles in einer Transaktion (Reihenfolge siehe Step 3).
  func (h *Handler) maintPauseTx(ctx context.Context, tx pgx.Tx, k completionKind, taskID string, u *users.User, in maintPauseRequest, via string, now time.Time) (maintPauseResult, error)
  type maintPauseResult struct {
      Minutes int
      Stopped string // "clock", "work" oder ""
      Note    string // timeNote (gekürzt/keine Lücke) für die Statusleiste
  }
  ```
- Consumes: `completionKind` (Aufgabe 8), `LockTask`, `OpenSessionTx`, `TouchSessionTx`, `EndSessionTx`,
  `OpenSessionsTx` (Aufgabe 6), `timecheck.Lock`, `h.timeWriter().Create(ctx, tx, timecheck.Entry{…},
  timecheck.Opts{Mode: timecheck.Strict, ActorID: u.ID})`, `Writer.Stop(ctx, tx, id, owner, at)`, `h.workStopTx(ctx,
  tx, uid, now)`, `timeWriteStatus`, `timeNote`, `pageOnceClaimTx("maint_pause", "/complete/maintenance/pause",
  u.ID, in.Once)`, `errBookDone`, `h.addHistory`, `h.completionVia(r)`, `mirrorGate`/`MirrorMiddleware`.

- [ ] **Step 0:** Auf `main` nachsehen, ob `timecheck` und die Helfer von „Zeit 1“ so heißen wie unter
  „Voraussetzungen“; Abweichungen hier in den Plan-Signaturen nachziehen.
- [ ] **Step 1: Tests schreiben** (Umgebung `newWFEnv`, Rolle mit `maintenance.complete` in Abteilung A, Rundgang mit
  zwei Stationen):
  - `TestPauseBooksOnce`: Punkt speichern, Unterbrechen mit 30 min → Abschnitt `paused` mit `time_entry_id`, genau ein
    Zeiteintrag (30 min, `ref_type='maintenance'`), Status `pending`, Verlauf „Unterbrochen bei Station 1 von 2 –
    1 von 4 Punkten“, keine Maßnahme. Gleiche `once` noch einmal → 200 `already:true`, nichts Neues.
  - `TestPauseSecondDevice`: zweites Gerät mit anderer `once` und `opened_at` vor dem ersten Unterbrechen → 409
    „Schon unterbrochen um …“, kein zweiter Eintrag.
  - `TestPauseStopsClock`: eigene laufende Uhr an diesem Auftrag → gestoppt (`Writer.Stop`), mit dem Abschnitt
    verknüpft, `minutes` ignoriert, genau ein Eintrag.
  - `TestPauseStopsTerminalWork`: laufende `work_sessions` der Person an diesem Auftrag → über `workStopTx` beendet,
    deren Zeiteintrag am Abschnitt, kein zweiter Eintrag.
  - `TestPauseRequiresTime`: `minutes = 0` ohne laufende Uhr → 400 „Bitte die Zeit angeben.“, nichts geändert.
  - `TestPauseOverlapRefused`: eigene Buchung im selben Zeitraum → 409 mit dem Satz von „Zeit 1“; Abschnitt offen,
    Status unverändert, `request_once` nicht verbraucht (Transaktion zurückgerollt).
  - `TestPauseOthersWorking`: zweite Person hat einen offenen Abschnitt → nach dem Unterbrechen bleibt der Auftrag
    `in_progress`.
  - `TestPauseWithoutSession`: noch kein Punkt gespeichert → Abschnitt wird angelegt und sofort beendet
    (`started_at = opened_at`), Zeit gebucht.
  - `TestPauseTokenScope`: Leitstand-Token für Auftrag A an `/complete/maintenance/B/pause` → `boardCompleteClaims`
    nil (401/403); an `…/A/pause` → erlaubt.
  - `TestPauseLockOrder`: gleichzeitig Unterbrechen und „Arbeit beenden“ am Terminal derselben Person (zehn
    Durchläufe) → beide enden ohne 40P01 innerhalb von 10 s.
  - `TestPauseMirror`: am Spiegel `POST …/pause` → 409 `mirrorReadOnlyMsg` (über `MirrorMiddleware`).
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/web -run 'TestPause'`.
- [ ] **Step 3: Bauen** – `MaintPauseWeb`: `completionKind` (nur `maintenance`, sonst 404); Eingaben prüfen (Notiz
  ≤ 500 Zeichen, Station gehört zum Auftrag); eine Transaktion:
  1. `pageOnceClaimTx` → `errBookDone` heißt 200 `already:true`;
  2. `LockTask`; Auftrag offen? sonst 409 „Der Auftrag ist nicht mehr offen.“;
  3. `timecheck.Lock(person)`;
  4. eigener offener Abschnitt (`OpenSessionTx`), sonst: letzter eigener beendeter Abschnitt nach `opened_at` → 409
     „Schon unterbrochen um HH:MM.“; sonst `TouchSessionTx` mit `opened_at`;
  5. Zeit: laufende eigene Uhr an diesem Auftrag (`time_entries` ohne Ende, `ref_type='maintenance'`) → `Stop`;
     sonst laufende `work_sessions` an diesem Auftrag → `workStopTx`, deren `time_entry_id`; sonst `minutes ≥ 1`
     Pflicht → `Create` (Strict, Beginn aus `start`, sonst Vorschlag); Mitwirkende wie im Assistenten
     (`Pending: true`, `PendingFrom: u.ID`, Strict);
  6. `EndSessionTx` (`paused`, Station, Notiz, `time_entry_id`);
  7. keine anderen offenen Abschnitte → Status `pending` (`SetStatusFrom`-Logik in der Transaktion); Verlauf
     `paused` mit Satz „Unterbrochen bei Station n von m – x von y Punkten. Notiz: …“ und `origin_via`.
  Ablehnungen (`*database.Refusal`) → 409 mit Satz (`timeWriteStatus`), alles andere über `h.closeErrText`.
- [ ] **Step 4: GRÜN** – Tests aus Step 2, dazu `TestCompletion*`, `TestTerminalZeit*`.
- [ ] **Step 5: Commit** – „Wartung: Unterbrechen mit Zeit, Notiz und Station (Server)“.

### Aufgabe 10: Fertig schließt die Abschnitte

**Files:**
- Modify: `internal/web/completion.go` (`CompletionWeb`: Rückfrage und Schließen nach erfolgreichem Abschluss;
  „Geht noch weiter“ bei Wartungen mit Checkliste weg), `internal/web/maint_pause.go` (neu
  `maintCloseSessions`), `internal/web/record_links.go` (`historyActionLabels["session_closed"]`)
- Test: `internal/web/maint_finish_sessions_integration_test.go`

**Interfaces:**
- Produces:
  ```go
  // completionRequest bekommt: CloseOthers bool `json:"close_others"`
  // Antwort ohne CloseOthers, wenn andere offen sind: 409 {"success":false,"others_open":["Eva Muster (Station 4)"],"error":"…"}
  // maintCloseSessions: nach erfolgreichem Fertig. Eigener Abschnitt → finished mit ownEntryID; Abschnitte
  // anderer → closed_by_other, für jede Person ein gelber Eintrag started_at..last_step_at (FitGap, Pending,
  // PendingFrom = finisher) – eigene Transaktion mit LockTask, danach je Person timecheck.Lock.
  func (h *Handler) maintCloseSessions(ctx context.Context, taskID, finisherID, ownEntryID string, now time.Time) error
  ```
- Consumes: `OpenSessionsTx`, `EndSessionTx` (Aufgabe 6), `Writer.Create` (FitGap), die von „Zeit 1“ gelieferte
  Kennung des eigenen Eintrags (`insertTimeEntryID` bzw. `Result.ID` von `Stop`).

- [ ] **Step 1: Tests schreiben** – `TestFinishClosesSessions`: Max und Eva haben offene Abschnitte; Max „Fertig“
  ohne `close_others` → 409 `others_open` mit „Eva Muster (Station 2)“, nichts geschlossen, nichts gebucht; mit
  `close_others` → Max `finished` mit seinem Eintrag, Eva `closed_by_other` mit gelbem Eintrag (pending,
  `pending_from` = Max); Eva hat in dem Zeitraum schon gebucht → ihr gelber Eintrag gekürzt (FitGap), kein Fehler;
  Abschluss scheitert (Pflichtpunkt fehlt) → alle Abschnitte bleiben offen. `TestFinishAfterPause`: Max unterbricht
  (30 min), Eva macht weiter und schließt ab (20 min) → zwei Einträge, keiner doppelt. `TestNoMoreOnChecklist`:
  Wartung mit Checkliste ohne `finish` → 400 „Bitte ‚Unterbrechen‘ nutzen.“; ohne Checkliste wie heute.
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/web -run 'TestFinish|TestNoMoreOnChecklist'`.
- [ ] **Step 3: Bauen** – Prüfung „andere offen“ vor dem Buchen (lesend); Schließen nach `completionFinish`
  (Fehler dort: protokollieren, Abschluss bleibt gültig, der Hintergrundlauf aus Aufgabe 13 schließt Reste).
  Wer `close_others` setzen darf: siehe offene Frage 1 – gebaut wird bis zur Antwort nach Empfehlung A (jede Person,
  die abschließen darf); Umstellung auf B ist eine Zeile (`hasPermRec(EditPerm)`).
- [ ] **Step 3a (Schlussprüfung Teil 1):** Abgleich (`EnsureStepsTx`), Pflichtprüfung und Statuswechsel beim
  Abschluss in **einer** Transaktion unter `LockTask`. Test: eine zweite Sitzung leert einen Pflichtpunkt zwischen
  Prüfung und Abschluss → der Abschluss wird abgelehnt. Sperrreihenfolge wie in `UpdatePlan` und beim
  Deaktivieren: erst `lockPlan`, dann `LockTask` – wer `LockTask` hält, nimmt danach kein `lockPlan` mehr.
  Die Folgeplanung (`ScheduleNext` → `RecalcVisits`/`ensureTaskForPlan`) läuft deshalb erst **nach** dem Commit
  der Abschluss-Transaktion; solange `LockTask` gehalten wird, kein `lockPlan` – auch nicht über eine zweite
  Verbindung aus dem Pool (die Datenbank erkennt dieses Warten aufeinander nicht).
- [ ] **Step 4: GRÜN** – Tests aus Step 2, `TestCompletion*`, `TestBoardMaintenanceFlowIntegration`.
- [ ] **Step 5: Commit** – „Wartung: Fertig schließt alle Abschnitte, andere bekommen einen Zeitvorschlag“.

### Aufgabe 11: Assistent – Fenster „Unterbrechen“, Übergabe-Kasten, wer ist wo

**Files:**
- Create: `web/static/ui/pdh-pause.js`, `internal/web/testdata/pause_dom.js`
- Modify: `web/templates/widgets/completion_wizard.gohtml` (Knopf **Unterbrechen** in jedem Schritt bei Wartungen mit
  Checkliste, Fenster-Markup mit `{{t}}`-Texten in `data-`Attributen, Kasten oben, Hinweis je Station),
  `web/templates/widgets/frame_shared.gohtml`, `web/templates/global_dashboard.gohtml`,
  `web/templates/terminal.gohtml` (Skript über `uiURL "pdh-pause.js"` überall, wo `completion-wizard` steht),
  `internal/web/completion.go` (`completionInfo` um `Pause`, `Working`, `PauseSuggestStart`, `OwnSession`)
- Test: `internal/web/pause_script_test.go` (Node, Muster `material_script_test.go`),
  `internal/web/maint_pause_info_integration_test.go`

**Interfaces:**
- Produces (JSON im `GET /complete/maintenance/{id}`):
  ```go
  // completionInfo bekommt:
  //   Pause             *maintPauseView   `json:"pause,omitempty"`   // letzte Unterbrechung: by, at, station, station_no, station_count, note, auto
  //   Working           []maintWorkingView `json:"working,omitempty"` // andere mit Punkt in den letzten 15 min: name, station
  //   PauseSuggestStart string            `json:"pause_suggest_start,omitempty"` // YYYY-MM-DDTHH:MM, nie vor dem Ende des letzten eigenen Eintrags
  //   OwnSession        bool              `json:"own_session"`
  ```
  Skript: `window.pdhPause(type, id, opts)` öffnet das Fenster (Zeit mit Vorschlag oder „wird gestoppt“, Mitwirkende,
  Notiz, Station), erzeugt die Einmal-Kennung beim Öffnen und behält sie bis zum Erfolg oder Verwerfen; schickt mit
  dem Token des Assistenten (`opts.token`).
- Consumes: `PauseInfos`, `Sessions` (Aufgabe 6), `StepsView` (`CheckedBy`, `CheckedAt` je Punkt für „wer ist wo“),
  Route aus Aufgabe 9.

- [ ] **Step 1: Tests schreiben** – `TestPauseScriptBehaviour` (Node: Vorschlag „08:10 – 10:42 (2:32 h)“, laufende
  Uhr → Feld weg, Text „wird gestoppt“; Doppelklick schickt einmal; 409 zeigt den Satz und lässt das Fenster offen;
  Erfolg schließt den Assistenten und meldet in der Statusleiste); `TestCompletionInfoPauseBlock` (web: nach einer
  Unterbrechung liefert die Info `pause` mit Notiz, `working` nur für fremde Punkte der letzten 15 min, Vorschlag nie
  vor dem eigenen letzten Eintrag); `TestFrameHasWizards` bleibt grün; `TestUIFilesNoTemplateSyntax`.
- [ ] **Step 2: ROT** – `go test ./internal/web -run 'PauseScript|TestFrameHasWizards|TestUIFiles'` und
  `go test -tags integration ./internal/web -run TestCompletionInfoPauseBlock`.
- [ ] **Step 3: Bauen** – Kasten „Unterbrochen von Max Muster, 10:42, Station 3 von 5. Notiz: …“ oben im Assistenten;
  Fortschritt je Station (✓/○) in der Checkliste; „Eva gerade bei Station 4“ an der Station. Farben `--warn`,
  `--warn-soft`. „Geht noch weiter“ bei Wartungen mit Checkliste ausgeblendet (Aufgabe 10). Texte mit `{{t}}`.
- [ ] **Step 4: GRÜN** – Tests aus Step 2.
- [ ] **Step 5: Commit** – „Wartung: Unterbrechen im Assistenten, Übergabe-Notiz für den Nächsten“.

### Aufgabe 12: Anzeige – Rundgänge, Auftrag, Board, Leitstand, Menüband, Verlauf

**Files:**
- Modify: `internal/web/maintenance_web.go` (`maintPlanRow` um `Pause`; `MaintenanceTaskDetail` um `Sessions`,
  `Pause`), `web/templates/maintenance.gohtml` (Schild in der Liste Rundgänge), `web/templates/maintenance_detail.gohtml`
  (Kasten „Unterbrochen …“, Karte „Abschnitte“: wer, von–bis, Station, Zeit, Notiz; Knopf **Unterbrechen** im
  klassischen Rahmen bei eigenem offenem Abschnitt), `internal/web/work_board.go` (`workCard` um `Paused`,
  `PausedAuto bool`, `PauseText string`; `workCards` füllt für Wartungen über `PauseInfos`),
  `web/templates/widgets/work_board.gohtml` (Schild neben `Origin` in Liste und Karte),
  `internal/web/global_dashboard.go` (`GlobalBoardItem` um `Paused bool json:"paused"`, `Progress string
  json:"progress"`), `web/templates/global_dashboard.gohtml` (Schild),
  `internal/web/work_tree.go` (`workRecActs` um `Pause workAct`), `internal/web/work_frame.go`
  (`workRecInput` um `OwnSession`, `HasChecklist bool`; `buildWorkRecActs`), `internal/web/work_ribbon.go`
  (`workEditItems`: Eintrag `rec-pause` „Unterbrechen“, Symbol `ti-player-pause`, Aktion ruft `pdhPause`)
- Test: `internal/web/maint_pause_display_integration_test.go`, `internal/web/work_frame_test.go`,
  `internal/web/global_dashboard_*_test.go` (ergänzen)

**Interfaces:**
- Consumes: `PauseInfos`, `Sessions` (Aufgabe 6), `pdhPause` (Aufgabe 11), `gate(it, rec.Pause)`.
- Produces: Regel für `rec.Pause`: nur Wartung mit Checkliste und offenem Auftrag; OK mit eigenem offenem Abschnitt
  und Recht wie `Complete`; sonst grau mit Grund „Du hast an diesem Auftrag noch nichts erfasst.“ bzw. dem
  Rechte-Grund.

- [ ] **Step 1: Tests schreiben** – `TestWorkCardPausedBadge` (unterbrochener Auftrag in Spalte „Wartet“ mit
  `Paused`, Text „unterbrochen · Station 1/2“; automatisch geschlossen → „unterbrochen (automatisch)“);
  `TestGlobalBoardPaused` (JSON des Leitstands: `paused:true`, `progress:"1/4"`, **keine** Notiz, kein Name des
  Unterbrechenden – siehe offene Frage 2); `TestRibbonPauseGrey` (ohne eigenen Abschnitt grau mit Grund, mit
  Abschnitt aktiv, ohne Checkliste fehlt der Eintrag); Rendertest der Auftragsseite mit Karte „Abschnitte“ und der
  Liste Rundgänge mit Schild; `TestHistoryActionsCovered`.
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/web -run 'Paused|RibbonPause|MaintDetail'` und
  `go test ./internal/web -run 'TestWorkFrame|TestHistoryActionsCovered'`.
- [ ] **Step 3: Bauen** – wie oben; eine Abfrage `PauseInfos` je Seite (nicht je Karte).
- [ ] **Step 4: GRÜN** – Tests aus Step 2, `TestClassicWorkContentUnchanged` (Goldens nur bewusst ändern, falls das
  Schild in der klassischen Liste erscheint; Änderung im Commit nennen), `TestClassicTopbarUnchanged`.
- [ ] **Step 5: Commit** – „Wartung: unterbrochene Aufträge in Rundgängen, Board, Leitstand und Menüband sichtbar“.

### Aufgabe 13: Vergessen zu unterbrechen – automatisch schließen nach 2 Stunden

**Files:**
- Create: `internal/web/maint_session_job.go`
- Modify: `cmd/server/main.go` (Start im Block `if !mirrorOn { … }` neben `StartArchiveScheduler`)
- Test: `internal/web/maint_session_job_integration_test.go`, `internal/web/maint_session_job_test.go`

**Interfaces:**
- Produces:
  ```go
  const maintSessionIdle = 2 * time.Hour      // Entscheidung des Anwenders vom 05.12.2026
  const maintSessionEvery = 5 * time.Minute
  func (h *Handler) StartMaintSessionCloser(ctx context.Context)
  // maintSessionTick: schließt alle offenen Abschnitte mit last_step_at < now - maintSessionIdle (je Abschnitt eine
  // Transaktion: LockTask, timecheck.Lock, gelber Eintrag started_at..last_step_at mit FitGap, Pending, PendingFrom ""
  // und Beschreibung „<Auftrag> – bitte bestätigen“, EndSessionTx auto; keine anderen offenen → Status pending;
  // Verlauf session_closed). Gibt die Zahl der geschlossenen Abschnitte zurück.
  func (h *Handler) maintSessionTick(ctx context.Context, now time.Time) (int, error)
  ```
- Consumes: `h.maintSkip("rundgang")`, `OpenSessionsTx`/eine Abfrage über den Index aus Aufgabe 6, `Writer.Create`
  (FitGap), `EndSessionTx`.

- [ ] **Step 1: Tests schreiben** – `TestMaintSessionAutoClose`: Abschnitt mit `last_step_at = now − 2 h − 1 min` →
  `auto`, gelber Eintrag (pending, ohne `pending_from`) über `started_at..last_step_at`, Status `pending`, Schild
  „(automatisch)“; Abschnitt mit `now − 1 h 59 min` bleibt offen; zwei Personen, eine vergessen → Status bleibt
  `in_progress`; Beginn = letzter Punkt → kein Eintrag (0 min), Abschnitt trotzdem `auto`; Person hat den Zeitraum
  schon gebucht → gekürzt bzw. kein Eintrag, kein Fehler; zweiter Lauf schließt nichts doppelt. `maintSkip` aktiv →
  nichts. `TestMaintSessionCloserOnlyActive` (ohne Datenbank): `cmd/server/main.go` startet
  `StartMaintSessionCloser` nur innerhalb von `if !mirrorOn {`.
- [ ] **Step 2: ROT** – `go test -tags integration ./internal/web -run TestMaintSessionAutoClose` und
  `go test ./internal/web -run TestMaintSessionCloserOnlyActive`.
- [ ] **Step 3: Bauen** – Muster `StartArchiveScheduler`/`archiveTick` (Zeitgeber, `context.WithTimeout`,
  `componentLog("wartung")`).
- [ ] **Step 4: GRÜN** – Tests aus Step 2.
- [ ] **Step 5: Commit** – „Wartung: vergessene Abschnitte nach 2 Stunden schließen, Zeit zum Bestätigen“.

### Aufgabe 14: Abschluss

**Files:**
- Modify: `web/templates/help.gohtml`, `web/templates/widgets/help_figures.gohtml`, `CHANGELOG.md`, `VERSION`,
  `AGENTS.md` (Punkt 29), `web/i18n/en.json`, `web/i18n/mk.json`, `web/i18n/ro.json`, `web/i18n/tr.json`

- [ ] **Step 1: Handbuch** (`help.gohtml`):
  - Kapitel `maintenance`, Kasten „Kontrollrundgang“: Schritt „Unterbrochen?“ ersetzen durch ein „So geht's“
    (`.hb-howto`/`.hb-steps`) **„Rundgang unterbrechen und woanders weitermachen“**: Unterbrechen tippen → Zeit
    prüfen → Notiz (freiwillig) → Speichern; Weitermachen an PDH, Handy, Leitstand; Schichtwechsel; zu zweit
    (wer ist wo, Rückfrage bei demselben Punkt); Fertig schließt alle Abschnitte. Gilt für jede Wartung mit
    Checkliste.
  - Kapitel `time`: gelber Eintrag nach vergessenem Unterbrechen (2 Stunden) und nach „Trotzdem abschließen“.
  - Kapitel `admin`: Weitermachen mit „Wartung abschließen“ in der Abteilung, ohne Zuweisung.
  - Kapitel `terminal` und `pdh-app` erst mit Teil 3 und 4 (hier nichts versprechen).
  - Skizze in `help_figures.gohtml`: Assistent mit Knopf „Unterbrechen“ und Kasten „Unterbrochen von …“.
- [ ] **Step 2: Änderungsprotokoll** – `git show origin/main:VERSION`; nächste Korrekturversion in `VERSION`, Eintrag
  oben in `CHANGELOG.md`:
  - `### Neu`: Wartungen mit Checkliste lassen sich jederzeit unterbrechen – mit Zeit und Übergabe-Notiz – und an
    jedem Gerät von jeder berechtigten Person fortsetzen.
  - `### Neu`: Unterbrochene Wartungen zeigen, wer wann bei welcher Station aufgehört hat.
  - `### Neu`: Vergessen zu unterbrechen? Nach 2 Stunden kommt die Zeit als gelber Eintrag zum Bestätigen.
  - `### Sicherheit`: Wartungen weiterführen darf auch, wer „Wartung abschließen“ in der Abteilung hat, ohne
    zugewiesen zu sein.
- [ ] **Step 3: AGENTS.md Punkt 29** – Stand, Version, Migrationen, Rechte (kein neues), offene Fragen, Teil 3 und 4
  offen.
- [ ] **Step 4: Übersetzungen** – alle neuen `{{t}}`-Texte in `en`, `mk`, `ro`, `tr` **anhängen**
  (`TestI18nCatalogsComplete`).
- [ ] **Step 5: Prüfen** – `go vet ./...`, `go vet -tags integration ./...`, `go test ./...`, Integrationstests
  `internal/modules/maintenance` und `internal/web` (bekannte rote Tests aus AGENTS.md benennen, nicht verschweigen),
  `TestHelpCoversAllPages`, `TestHelpChaptersMatch`, `TestChangelogMatchesVersion`, `TestColorLiteralsRatchet`.
- [ ] **Step 6: Browserprüfung** (lokal, Labor-Datenbank; danach auf dem Testverbund nach AGENTS.md):
  Fiori/Fluent, hell/dunkel, 320, 390, 768, 1024, 1366 px; neuer und klassischer Rahmen. Den
  Fertigstellen-Assistenten in **beiden** Rahmen öffnen; Unterbrechen-Fenster, Kasten, Schild in Rundgänge, Board,
  Leitstand; Menüband „Unterbrechen“ grau/aktiv; Kopfzeile: Uhr und Benutzerknopf ganz sichtbar. Testdaten danach
  entfernen, Prüfkonto wieder sperren.
- [ ] **Step 7: Commit** – „Version x.y.z: Wartung unterbrechen und woanders weitermachen“.

---

## Festlegungen des Planers

1. **Vorschau-Kennung `<plan_checklist_id>.<template_item_id>` statt fester UUIDs.** Grund: Ansehen darf nicht
   schreiben, und abgeleitete UUIDs würden `TestUUIDv7Policy` und die zeitliche Sortierung von v7 brechen. Die
   Auflösung (`ResolveStepTx`) legt beim ersten Schreiben an und findet auch eine inzwischen von einem anderen Gerät
   angelegte Zeile.
2. **`Repository.Steps` bleibt „nur gespeicherte Zeilen“, neu `StepsView` für das Ansehen.** Grund: Protokoll und
   Tests lesen abgeschlossene Aufträge und brauchen keine Vorschau.
3. **Zweiter eindeutiger Index für Zusatz-Checklisten** (`plan_checklist_id IS NULL`). Grund: Der Entwurf nennt nur
   Plan-Punkte; `AddTemplateSteps` prüft „schon am Auftrag“ heute ohne Sperre und kann ebenfalls doppeln.
4. **`updated_by` neben `version`.** Grund: Beim Zurücksetzen löscht `SaveStep` heute `checked_by`; die Rückfrage
   „Inzwischen von … geändert“ braucht trotzdem einen Namen.
5. **Ein Foto ändert die Version nicht.** Grund: Die Version schützt den Wert; Fotos werden angehängt, nie ersetzt.
6. **Sperre je Auftrag in der Datenbank (`pg_advisory_xact_lock`, Vorsatz `wartung:`).** Grund: `workMoveLock` gilt
   nur je Prozess; im Verbund und nach einem Rollentausch muss die Sperre auf beiden Servern gelten.
7. **Sperr-Reihenfolge Auftrag vor Person.** Grund: „Zeit 1“ sperrt die Person; die Terminal-Wege sperren nie einen
   Auftrag. So kann es keine Verklemmung geben (`TestPauseLockOrder`).
8. **Der Abschnitt öffnet beim Speichern eines Punkts im Dienst (`SaveStepTx`), nicht in der Weboberfläche.** Grund:
   Assistent, Leitstand, Terminal, App und `/api/v1` gehen alle über den Dienst – so fehlt kein Weg.
9. **Unterbrechen liegt in der Weboberfläche (`maint_pause.go`).** Grund: Es braucht `workStopTx` (Terminal-Arbeit)
   und die Zeit-Helfer von „Zeit 1“, die dort liegen.
10. **Einmal-Kennung über `request_once` (`pageOnceClaimTx`) und zusätzlich die Regel „schon unterbrochen nach dem
    Öffnen“.** Grund: Ein zweites Gerät hat eine andere Kennung; die Überschneidungsprüfung von „Zeit 1“ würde es
    zwar auch ablehnen, aber mit einem missverständlichen Satz.
11. **Doppeltes Absenden derselben Kennung antwortet 200 `already:true`, nicht 409.** Grund: Doppelklick ist kein
    Fehler; die Person soll „unterbrochen“ sehen.
12. **Unterbrechen ohne eigenen offenen Abschnitt ist erlaubt** (Abschnitt wird angelegt und gleich beendet). Grund:
    Wer zur ersten Station gelaufen ist und noch nichts erfasst hat, hat trotzdem Zeit gebraucht (Zeit ist Pflicht).
    Im Menüband bleibt der Eintrag ohne eigenen Abschnitt grau (wie im Entwurf), im Assistenten ist er immer da.
13. **Status `pending` nur, wenn kein anderer Abschnitt offen ist.** Grund: Arbeitet Eva noch, ist der Auftrag nicht
    „wartet“ (Entscheidung 1 meint „niemand ist dran“).
14. **Erster Punkt setzt `in_progress` auch bei „wartet“ nach „Warten“ am Terminal.** Grund: Entwurf Ablauf
    „Weitermachen“ Schritt 4; wer erfasst, arbeitet.
15. **„Geht noch weiter“ entfällt bei Wartungen mit Checkliste, „Unterbrechen“ ersetzt es.** Grund: Der Entwurf lässt
    es nur „für Wartungen ohne Checkliste“; zwei Wege mit unterschiedlicher Wirkung (Maßnahme ja/nein) verwirren.
    Board-Verschieben mit Ziel (`target`) bleibt unverändert.
16. **Zeit beim Unterbrechen: Strict** (wie die eigenen Minuten im Assistenten nach „Zeit 1“); **gelbe Einträge
    nach „Trotzdem abschließen“ und nach 2 Stunden: FitGap.** Grund: Was die Person eintippt, wird geprüft und
    abgelehnt; was das PDH ableitet, passt sich in die freie Lücke ein und scheitert nie.
17. **Leitstand-JSON ohne Notiz.** Grund: Der Leitstand ist ohne Anmeldung sichtbar; Notizen können Interna
    enthalten. Ob der Name des Unterbrechenden erscheint: offene Frage 2.
18. **Skript `pdh-pause.js` statt Ausbau des eingebetteten Skripts im Assistenten.** Grund: Regel
    „Gestaltungsgrundlage“ (Skripte nach `web/static/ui/`), testbar mit Node; Texte als `{{t}}` im Markup, damit es
    auch auf Leitstand und Terminal ohne `pdh-boot` geht.
19. **Teil 1 und Teil 2 je eigene Korrekturversion und eigene Migration.** Grund: Teil 1 behebt Fehler und kann vor
    Teil 2 auf `main`.

## Entschieden vom Anwender (05.12.2026, abends) – geht den Texten unten und in den Aufgaben vor

- **Bau sofort** („Rundgang und Wartung unterbrechen gleich mitbauen“), nicht erst nach dem 12.12.2026.
- **Frage 1: A.** Jede Person, die abschließen darf, darf mit offenem Abschnitt anderer abschließen (mit Rückfrage);
  die andere Person bekommt ihre Zeit als gelben Eintrag (Aufgabe 10 wie gebaut nach Empfehlung).
- **Frage 2: A.** Leitstand ohne Anmeldung: Schild „unterbrochen“ und Fortschritt, ohne Namen und ohne Notiz
  (Aufgabe 12).
- **Frage 3: B – weicht von der Empfehlung ab.** Läuft beim Unterbrechen eine Uhr der Person an einem **anderen**
  Vorgang, wird sie beim Unterbrechen **automatisch beendet** (`timecheck.Opts.StopRunning`), und das Fenster
  „Unterbrechen“ zeigt das **vorher** an („Deine laufende Zeit an … seit … wird dabei beendet.“). Betrifft
  Aufgabe 9 (Server: `StopRunning: true` statt Ablehnung; Test `TestPauseStopsOtherClock` – die andere Zeit endet zum
  Zeitpunkt des Unterbrechens bzw. am Beginn der gebuchten Strecke, nichts überschneidet sich, genau einmal) und
  Aufgabe 11 (Fenster: Hinweiszeile, wenn eine andere Uhr läuft; die Angabe kommt vom Server beim Öffnen des Fensters).
  Terminal-Arbeit (`work_sessions`) bleibt wie geplant (`workStopTx`). Beim **Fertigstellen** ändert sich nichts
  (dort lehnt „Zeit 1“ weiter ab).

## Offene Fragen an den Anwender (beantwortet, siehe oben)

1. **Wer darf bei „Fertig“ die offenen Abschnitte anderer mitschließen („Eva arbeitet noch – trotzdem
   abschließen?“)?** Der Entwurf nennt dafür `maintenance.edit`, zugleich darf „Fertig“ heute jede Person mit
   „Wartung abschließen“ oder Beteiligung.
   - A Jede Person, die abschließen darf – Eva bekommt ihre Zeit als gelben Eintrag.
   - B Nur mit „Wartungen bearbeiten“ (`maintenance.edit`); alle anderen müssen warten, bis Eva unterbricht.
   - Empfehlung: **A** (Schichtende darf nicht an einer vergessenen Sitzung hängen; die Zeit geht nicht verloren).
     Gebaut wird zunächst A; B ist eine Zeile.
2. **Was zeigt der Leitstand ohne Anmeldung zu einem unterbrochenen Auftrag?**
   - A Schild „unterbrochen“ und Fortschritt (14/32), ohne Namen und ohne Notiz.
   - B Wie A, dazu Name und Station („Max Muster, Station 3“) – der Leitstand zeigt Zuständige heute schon mit Namen.
   - C Nichts Neues ohne Anmeldung; Schild erst nach Anmelden mit Karte.
   - Empfehlung: **A**.
3. **Läuft beim Unterbrechen eine Uhr an einem anderen Vorgang?** (Die gebuchte Zeit würde sich mit ihr überschneiden;
   „Zeit 1“ lehnt das ab.)
   - A Ablehnen mit dem Satz von „Zeit 1“ („… mit deiner laufenden Zeit seit … – bitte sie zuerst beenden“), wie beim
     Fertigstellen.
   - B Die andere Uhr beim Unterbrechen automatisch beenden (`StopRunning`) und das im Fenster vorher anzeigen.
   - Empfehlung: **A** (gleich wie Fertig; nichts wird ungefragt beendet).

## Was Teil 3 (Terminal und Leitstand) und Teil 4 (App) von hier brauchen

- **Teil 3 Terminal/Leitstand:** `completionVia(r)` (Herkunft im Abschnitt), Route `POST /complete/maintenance/{id}/
  pause` samt Freigabe im Token (`boardCompleteClaims`), `pdhPause(type, id, {token})`, `PauseInfos` (Schild,
  Station n von m) für Kachel „Wartungen“ und Vorgangsleiste, `StepsView` (Stationen auch vor dem Aufbau – für
  „Rundgang an der Station finden“ und `?station=`), `OpenSessionTx` (Angebot „Unterbrechen“ vor dem Kartenwechsel).
  „Warten“ in der Vorgangsleiste wird für Wartungen mit Checkliste zum Fenster „Unterbrechen“.
- **Teil 4 App:** `StepsView` mit `version` je Punkt (Teil 1 liefert `version` schon), `StepRef` in der Auflösung,
  `StepConflict` → `409 app_conflict`, `maintPauseTx` als gemeinsamer Kern für `POST /api/app/v1/work/maintenance/
  {id}/pause` (mit `X-PDH-Once` statt `once` im Körper, `Via: "app"`), `PauseInfos` und `Sessions` für die Felder
  `pause` und `sessions_open`, `maintCloseSessions` für `finish` mit Zeit.
