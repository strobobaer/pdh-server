# Teil A: Cybersecurity und Pflichtenhefte je Anlage – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Im Reiter „Prüfungen & Nachweise“ jeder Anlage gibt es zusätzlich die Arten **Cybersecurity** und **Pflichtenheft** (mit Status, Fassung, Freigabe, Lieferant, Anhängen) – erinnert und im Kalender wie die Prüfpflichten –, und die Lücken der Prüfpflichten im Bestand sind geschlossen (Abteilung beim Schreiben, Kalender/Planer/Überblick nach Abteilung, Löschen nur Bereichsadministrator).

**Architecture:** Weg 1c des Entwurfs: Die Tabelle `infra_obligations` (Migration 109) bekommt zwei Arten und wenige allgemeine Spalten; alle Arten laufen durch denselben Code in `internal/web/infra_obligations.go`. Rechte je Anlage werden an einer Stelle (`obligationRightsAt`, fail-closed) entschieden, Sichtbarkeit in Listen über einen SQL-Baustein (`obligationSight`). Anhänge nutzen die Tabelle `attachments` mit eigenen, geprüften Wegen an der Anlage; `/uploads/` und die allgemeine Anhang-Schnittstelle liefern diese Arten nicht aus.

**Tech Stack:** Go, chi, pgx (PostgreSQL), html/template + htmx, Rechte über `internal/core/rbac`.

**Spec:** `docs/superpowers/specs/2026-12-05-projektmodus-pflichtenhefte-design.md` (Abschnitte 2, 3 Teil 1, 4.1 Migration 254, 4.2, 4.5 „Teil 1 im Reiter“, 4.6, 4.7, 4.8, 5 Punkt A, 6 Entscheidungen 6 und 7)

## Global Constraints

- Version: nächste freie Korrekturversion beim Merge (heute vorläufig **0.82.111**; `main` 0.82.108, 0.82.109 und 0.82.110 sind unterwegs). Nebenversionen vergibt nur der Anwender.
- Migration: vorläufig **254** `254_infra_obligation_kinds.up.sql`; 253 ist vergeben, ein anderes Paket plant ebenfalls 254 – vor dem Merge prüfen und umstellen (Task 8). Neue Migration in `migrations/checksums.txt` mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- Neues Recht `infrastructure.cyber`, Bezeichnung „Cybersecurity-Einträge ansehen und pflegen“, Kategorie **„Infrastruktur & Anlagen“**; per Migration an alle Rollen mit `infrastructure.edit` und alle Rollen mit `it.edit`, jeweils mit deren Abteilungsebene („überall“ gewinnt, Muster Migration 199, je Quellrecht ein eigenes `INSERT`). `infrastructure.admin` schließt es ein (`rbac.AreaAdminKey`).
- Arten (Schlüssel → Anzeige): `inspection` → „Prüfpflicht“, `risk_assessment` → „Gefährdungsbeurteilung“, `cybersecurity` → „Cybersecurity“, `specification` → „Pflichtenheft“. Die Art `acceptance` („Abnahme“) gehört **nicht** in diese Migration (Teil C).
- Status nur bei `specification`: `draft` „Entwurf“, `released` „Freigegeben“, `accepted` „Abgenommen“, `superseded` „Ersetzt“; andere Arten haben `''`.
- Rechte je Eintrag: ansehen = Seite der Anlage (`canViewInfra`, Bestand), Cybersecurity zusätzlich `infrastructure.cyber` an der Anlage; pflegen/erledigen = `infrastructure.obligations` oder `infrastructure.edit` an der Anlage, Cybersecurity stattdessen `infrastructure.cyber`; freigeben/abnehmen = `infrastructure.edit` an der Anlage; endgültig löschen = `infrastructure.admin` an der Anlage. „An der Anlage“ heißt mit Abteilung; Datenbankfehler ⇒ **verweigert**.
- Cybersecurity ohne Recht ist **ganz unsichtbar** (Reiter, Überblick auf `/infrastructure`, Kalender, Planer, „Mein Kalender“) und zählt in der Anlagen-Schnellübersicht nie mit.
- Anhänge: `ref_type` `obligation` (Eintrag) und `obligation_log` (Nachweis); nur über `/infrastructure/{id}/obligations/{oid}/files…`.
- Texte in Anwendersprache, kurze Sätze, Deutsch. Farben, Abstände, Schriftgrößen nur aus `web/static/ui/tokens.css`; `TestColorLiteralsRatchet` darf nicht steigen. Klassischer und neuer Rahmen zeigen denselben Reiter (`web/templates/infra_detail.gohtml`).
- Kennungen neuer Zeilen mit `pdh_uuid_v7()`.
- Tests in Git Bash; Integrationstests mit `-tags integration` und `PDH_TEST_DSN` (Labor-Datenbank).

## Review Focus

- Bearbeiten ändert die Art eines Eintrags **in** oder **aus** Cybersecurity ohne `infrastructure.cyber` → abgelehnt, nichts gespeichert (Test in Task 3).
- Abteilung der Anlage lässt sich nicht lesen (Datenbankfehler) → jede Schreibaktion abgelehnt, nicht erlaubt (Test in Task 3).
- Datei-Abruf mit einer Anhang-Kennung, die zu einem anderen Eintrag oder einer anderen Anlage gehört → 404, keine Datei (Test in Task 6).
- `/uploads/Obligation/…`, `/uploads/obligation./…`, `/uploads/x/../obligation_log/…` → 404 wie bei `esppdh` (Test in Task 6).
- „Neue Fassung“ doppelt abgeschickt (Doppelklick, zwei Sitzungen) → genau eine neue Fassung, die alte genau einmal „Ersetzt“ (Test in Task 3).

---

### Task 1: Migration 254 und Recht `infrastructure.cyber`

**Files:**
- Create: `migrations/254_infra_obligation_kinds.up.sql`
- Modify: `migrations/checksums.txt`
- Test: `internal/web/obligation_kinds_integration_test.go`

**Interfaces:**
- Consumes: Tabellen `infra_obligations`, `infra_obligation_log` (Migration 109), `business_partners` (064), `role_permissions.department_id` (147).
- Produces: Spalten `infra_obligations.status VARCHAR(20) NOT NULL DEFAULT ''` (CHECK `status IN ('', 'draft', 'released', 'accepted', 'superseded')`), `version VARCHAR(40) NOT NULL DEFAULT ''`, `partner_id UUID REFERENCES business_partners(id) ON DELETE SET NULL`, `details JSONB NOT NULL DEFAULT '{}'`, `released_by UUID REFERENCES users(id) ON DELETE SET NULL`, `released_at TIMESTAMPTZ`; CHECK `kind IN ('inspection', 'risk_assessment', 'cybersecurity', 'specification')` (alten Constraint per Name aus `pg_constraint` entfernen, neuen `infra_obligations_kind_check` anlegen); `DEFAULT pdh_uuid_v7()` für `infra_obligations.id` und `infra_obligation_log.id`; Recht `infrastructure.cyber`.

- [ ] **Step 1: Write the failing test** `TestObligationKindsMigration` (Build-Tag `integration`, Umgebung `newATEnv`):
  - `INSERT … kind='cybersecurity'` und `kind='specification', status='draft', version='1.0', details='{"doc_type":"pflichtenheft"}'` gelingen; `kind='acceptance'` und `status='foo'` scheitern mit SQLSTATE `23514`.
  - `SELECT category FROM permissions WHERE key='infrastructure.cyber'` = `Infrastruktur & Anlagen`.
  - Eine Testrolle mit `infrastructure.edit` in Abteilung D bekommt nach erneutem `RunMigrations` – wie die Migration es tut, mit dem SQL der Migration auf die Testrolle angewandt – `infrastructure.cyber` mit `department_id = D`; eine Rolle mit `it.edit` überall bekommt es mit `department_id IS NULL`; Rolle `admin` hat es.
- [ ] **Step 2: Run test to verify it fails**
  Run: `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestObligationKindsMigration`
  Expected: FAIL (`kind` CHECK verletzt bei `cybersecurity`).
- [ ] **Step 3: Write `migrations/254_infra_obligation_kinds.up.sql`** mit Kopfkommentar (Zweck, Version, Entscheidung 6 vom 05.12.2026, „rein hinzufügend“). Rechte-Vergabe als zwei getrennte `INSERT … SELECT rp.role_id, p.id, rp.department_id … ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL` (Quelle `infrastructure.edit`, dann `it.edit`). Für den Test die Rechte-Vergabe zusätzlich als wiederholbares SQL im Test nachstellen (die Migration läuft nur einmal).
- [ ] **Step 4: Checksumme eintragen**
  Run: `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`, danach ohne Variable.
  Expected: PASS, `migrations/checksums.txt` hat eine Zeile für 254.
- [ ] **Step 5: Run test to verify it passes**
  Run: `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestObligationKindsMigration`
  Expected: PASS
- [ ] **Step 6: Commit** – `git add migrations/254_infra_obligation_kinds.up.sql migrations/checksums.txt internal/web/obligation_kinds_integration_test.go` · `git commit -m "Prüfpflichten: Arten Cybersecurity und Pflichtenheft, Recht infrastructure.cyber (Migration 254)"`

### Task 2: Arten-Verzeichnis und Formular

**Files:**
- Modify: `internal/web/infra_obligations.go` (Typen, `obligationKinds`, `readObligationForm`, `obligationSelect`, `scanObligations`)
- Test: `internal/web/infra_obligations_test.go`

**Interfaces:**
- Consumes: Spalten aus Task 1.
- Produces:
  - `type obligationKindDef struct { Key, Label, Plural, Icon, Empty string; Cyber, HasStatus bool }` und `var obligationKindDefs = []obligationKindDef` in der Reihenfolge inspection, risk_assessment, cybersecurity, specification (Symbole `ti-clipboard-check`, `ti-shield-check`, `ti-shield-lock`, `ti-file-description`; `Empty` = Leertext je Art, für Cybersecurity „Noch keine Cybersecurity-Bewertung – z. B. nach IEC 62443 oder NIS-2: Fernzugang, Netz, Patchstand.“, für Pflichtenheft „Noch kein Pflichtenheft – Lastenheft oder Pflichtenheft der Anlage (z. B. nach VDI 2519) hier ablegen.“).
  - `obligationKinds map[string]string` bleibt (Schlüssel → `Label`), aus `obligationKindDefs` gebaut.
  - `func obligationKindDefOf(key string) (obligationKindDef, bool)`.
  - `const permInfraCyber = "infrastructure.cyber"`.
  - `var obligationStatusLabels = map[string]string{"draft": "Entwurf", "released": "Freigegeben", "accepted": "Abgenommen", "superseded": "Ersetzt"}`.
  - `obligationInput` zusätzlich `version, partnerID string; details map[string]string` (Status wird nie aus dem Formular gelesen).
  - `func readObligationDetails(kind string, r *http.Request) (map[string]string, error)`: Cybersecurity – `protection` ∈ {`normal`, `high`, `very_high`}, `remote` ∈ {`none`, `vpn`, `vendor`, `other`}, `remote_note`, `network`, `firmware` (je höchstens 200 Zeichen, getrimmt, leer erlaubt); Pflichtenheft – `doc_type` ∈ {`lastenheft`, `pflichtenheft`} (Pflicht); andere Arten – leere Map.
  - `obligationView` zusätzlich `Status, StatusLabel, Version, PartnerID, PartnerName, ReleasedBy, ReleasedOn string; Details map[string]string; Files []obligationFile` (`obligationFile` siehe Task 6, hier nur der Typ `type obligationFile struct{ ID, Name, Size string }`), `obligationLog` zusätzlich `ID string; Files []obligationFile`.

- [ ] **Step 1: Write the failing tests**
  - `TestObligationKindDefs`: vier Arten in obiger Reihenfolge; `obligationKinds["specification"] == "Pflichtenheft"`; nur `cybersecurity` hat `Cyber`, nur `specification` hat `HasStatus`.
  - `TestReadObligationDetails`: Cybersecurity mit `protection=high&remote=vpn&network=VLAN 30` → Map mit genau diesen Werten plus leeren übrigen Schlüsseln; `protection=geheim` → Fehler „Schutzbedarf: bitte aus der Liste wählen“; 201 Zeichen in `firmware` → Fehler; Pflichtenheft ohne `doc_type` → Fehler „Bitte Lastenheft oder Pflichtenheft wählen“; Prüfpflicht → leere Map.
  - `TestReadObligationFormVersion`: `version` mit 41 Zeichen → Fehler „Fassung: höchstens 40 Zeichen“; `partner_id=kein-uuid` → Fehler „Ungültiger Lieferant“; `kind=acceptance` → „Bitte die Art wählen“.
- [ ] **Step 2: Run tests to verify they fail**
  Run: `go test ./internal/web -run 'TestObligationKindDefs|TestReadObligation'`
  Expected: FAIL (undefined: obligationKindDefs).
- [ ] **Step 3: Implement** Typen und Funktionen oben; `obligationSelect` liest zusätzlich `o.status, o.version, COALESCE(o.partner_id::text,''), COALESCE(bp.name,''), o.details, COALESCE(NULLIF(TRIM(ru.first_name||' '||ru.last_name),''),''), o.released_at` (Joins `business_partners bp`, `users ru` auf `released_by`); `StatusLabel` aus `obligationStatusLabels`.
- [ ] **Step 4: Run tests to verify they pass**
  Run: `go test ./internal/web -run 'TestObligation|TestReadObligation'`
  Expected: PASS (auch die vorhandenen `TestObligationDueAndState`, `TestObligationReminderText`).
- [ ] **Step 5: Commit** – `git commit -m "Prüfpflichten: Verzeichnis der Arten, Angaben je Art im Formular"`

### Task 3: Rechte je Anlage, Schreibwege, Freigabe und neue Fassung

**Files:**
- Modify: `internal/web/infra_obligations.go` (Save/Done/Delete), `internal/web/handler.go:790-794` (Routen)
- Create: `internal/web/infra_obligation_rights.go`
- Test: `internal/web/infra_obligation_rights_test.go`, `internal/web/infra_obligation_rights_integration_test.go`

**Interfaces:**
- Consumes: `obligationKindDefOf`, `permInfraCyber` (Task 2); `h.recordDepartmentsErr`, `h.hasPerm`, `h.hasPermIn` (Bestand).
- Produces:
  - `type obligationRights struct { View, Edit, Release, Delete bool }`.
  - `func (h *Handler) obligationRightsAt(r *http.Request, infraID, kind string) obligationRights` – einmal `recordDepartmentsErr(ctx, "infrastructure", infraID)`; bei Fehler alles `false`. `View`: nicht Cybersecurity → `true` (Seite prüft `canViewInfra`), Cybersecurity → `permInfraCyber` dort. `Edit`: Cybersecurity → `permInfraCyber`, sonst `infrastructure.obligations` oder `infrastructure.edit`. `Release`: `infrastructure.edit` und `View`. `Delete`: `infrastructure.admin` und `View`.
  - `func (h *Handler) obligationKindOf(ctx context.Context, infraID, oid string) (string, error)` (`pgx.ErrNoRows` → nicht gefunden).
  - `func (h *Handler) InfraObligationStatusWeb(w, r)` – `POST /infrastructure/{id}/obligations/{oid}/status`, Feld `status` ∈ {`draft`, `released`, `accepted`}; nur Art `specification`; Recht `Release`; `released`/`accepted` setzen `released_by`, `released_at`; `draft` leert sie. Historie „Pflichtenheft freigegeben/abgenommen/zurück auf Entwurf“.
  - `func (h *Handler) InfraObligationNewVersionWeb(w, r)` – `POST /infrastructure/{id}/obligations/{oid}/new-version`, Feld `version` (Pflicht, ≤ 40); Recht `Edit`; in **einer** Transaktion: alte Zeile `FOR UPDATE`, nur wenn `status <> 'superseded'`, dann Kopie mit neuer Fassung, `status='draft'`, ohne Nachweise und Anhänge, alte auf `superseded`. Ist die alte schon ersetzt: Meldung „Diese Fassung wurde inzwischen ersetzt – bitte neu laden“, nichts angelegt.
  - Save: neu anlegen prüft `Edit` für die gewählte Art; ändern prüft `Edit` für die **alte und** die neue Art; Pflichtenheft neu startet mit `status='draft'`. Done prüft `Edit`. Delete prüft `Delete`. Ablehnung: Weiterleitung `obligationBack(…, err)` mit „Keine Berechtigung für diesen Eintrag“ (Status 303, wie die übrigen Fehler).

- [ ] **Step 1: Write the failing tests**
  - Unit `TestObligationRightsMatrix` über die reine Funktion `obligationRightsFrom(has func(perm string) bool, deptErr error, kind string) obligationRights`, die `obligationRightsAt` nach dem Lesen der Abteilungen aufruft: Tabelle mit (Rechte, Art) → erwartete `obligationRights`, u. a. nur `infrastructure.obligations` + Cybersecurity → alles `false`; `infrastructure.cyber` + Cybersecurity → `View, Edit`; `infrastructure.edit` + Pflichtenheft → `View, Edit, Release`; `infrastructure.admin` → alles `true`; `deptErr != nil` → alles `false`.
  - Integration `TestObligationWritesUseRecordPerm`: Anlage in Abteilung A, Person mit `infrastructure.obligations` nur in Abteilung B → anlegen, erledigen, ändern an A abgelehnt (Zeilen unverändert); dieselbe Person in A → erlaubt; Löschen mit `infrastructure.obligations` überall abgelehnt, mit `infrastructure.admin` in A erlaubt.
  - Integration `TestObligationKindSwitchNeedsCyber`: Person mit `infrastructure.obligations` überall ändert eine Prüfpflicht auf `kind=cybersecurity` → abgelehnt; einen Cybersecurity-Eintrag auf `inspection` → abgelehnt; beide Zeilen unverändert.
  - Integration `TestObligationSpecStatus`: neues Pflichtenheft hat `status='draft'`; `status=released` mit nur `infrastructure.obligations` → abgelehnt; mit `infrastructure.edit` → `released`, `released_by` gesetzt; `status=released` an einer Prüfpflicht → abgelehnt.
  - Integration `TestObligationNewVersionOnce`: zwei gleichzeitige `new-version`-Anfragen (zwei Goroutinen) → genau eine neue Zeile mit `status='draft'`, alte genau einmal `superseded`.
- [ ] **Step 2: Run tests to verify they fail**
  Run: `go test ./internal/web -run TestObligationRightsMatrix` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestObligationWrites|TestObligationKindSwitch|TestObligationSpecStatus|TestObligationNewVersion'`
  Expected: FAIL.
- [ ] **Step 3: Implement** `infra_obligation_rights.go` (Rechte, Status, neue Fassung) und die Prüfungen in Save/Done/Delete; Routen `r.Post("/infrastructure/{id}/obligations/{oid}/status", h.InfraObligationStatusWeb)` und `…/new-version` neben den vorhandenen in `handler.go`. `canInfraObligations` bleibt nur für die Anzeige der Benutzerliste.
- [ ] **Step 4: Run tests to verify they pass** (Befehle wie Step 2) – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Prüfpflichten: Rechte je Anlage mit Abteilung, Freigabe und neue Fassung von Pflichtenheften, Löschen nur Bereichsadministrator"`

### Task 4: Reiter „Prüfungen & Nachweise“

**Files:**
- Modify: `internal/web/infra_web.go:299-412` (`InfraDetailData`, `InfraDetail`), `web/templates/infra_detail.gohtml:81` (Reiter) und `:219-262`, `:528-575` (Liste, Formular)
- Test: `internal/web/infra_obligations_test.go` (`TestObligationPagesRender` erweitern)

**Interfaces:**
- Consumes: `obligationKindDefs`, `obligationRightsAt`, Felder aus Task 2.
- Produces: `InfraDetailData.ObKinds []obligationKindView` mit `type obligationKindView struct { Def obligationKindDef; Rights obligationRights; Items []obligationView }`; Arten mit `Rights.View == false` fehlen ganz. `InfraDetailData.Partners []partnerOption` (aktive `business_partners`, nur wenn eine Art `Edit` hat). `ObligationDue` zählt nur sichtbare Einträge.

- [ ] **Step 1: Write the failing test** – `TestObligationPagesRender` erweitert:
  - Reiter heißt `Prüfungen &amp; Nachweise`; vier Karten in der Reihenfolge der Arten, wenn alle sichtbar; Cybersecurity-Eintrag zeigt „Schutzbedarf: hoch“, „Fernzugang: VPN“; Pflichtenheft zeigt Badge „Entwurf“, „Fassung 1.0“, Lieferant, und `action="/infrastructure/n1/obligations/o3/status"` nur mit `Rights.Release`, `…/new-version` nur mit `Rights.Edit`.
  - Ohne `View` für Cybersecurity: weder Karte noch Titel des Cybersecurity-Eintrags im HTML, `ObligationDue` ohne ihn.
  - Löschen-Formular nur mit `Rights.Delete`.
  - Formular: Felder `protection`, `remote`, `remote_note`, `network`, `firmware` nur bei Art Cybersecurity, `doc_type`, `version`, `partner_id` nur bei Pflichtenheft; kein Feld `status`.
  - `checkScripts(t, "infra_detail", out)` bleibt grün.
- [ ] **Step 2: Run test to verify it fails**
  Run: `go test ./internal/web -run TestObligationPagesRender` – Expected: FAIL.
- [ ] **Step 3: Implement** – Vorlage iteriert `.ObKinds` statt `(list "inspection" "risk_assessment")`; Formular-Vorlage `obligation-form` bekommt `Partners` und zeigt die Felder je Art (`<select name="kind">` mit allen Arten, für die `Rights.Edit` gilt). Nur Klassen und Variablen aus `tokens.css`; Badge-Klassen wie vorhanden (`b-gray` Entwurf, `b-green` Freigegeben/Abgenommen, `b-gray` Ersetzt). Ersetzte Fassungen stehen eingeklappt unter „Frühere Fassungen“. Hinweistext unten: „Erinnerung … Cybersecurity sehen nur Personen mit dem Recht dafür.“
- [ ] **Step 4: Run tests to verify they pass**
  Run: `go test ./internal/web -run 'TestObligation|TestColorLiteralsRatchet|TestBaseInlineBudget'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Anlage: Reiter Prüfungen & Nachweise mit Cybersecurity und Pflichtenheften"`

### Task 5: Überblick, Kalender, Planer, Mein Kalender, Schnellübersicht nach Abteilung

**Files:**
- Modify: `internal/web/infra_obligations.go` (`dueObligations`), `internal/web/infra_web.go:193`, `internal/web/calendar_board.go:551-563`, `internal/web/planner_maint.go:183-204`, `internal/web/dashboard_widgets_calendar.go:145-160`, `internal/web/plant_watch.go:193`
- Create: `internal/web/infra_obligation_sight.go`
- Test: `internal/web/infra_obligation_sight_integration_test.go`

**Interfaces:**
- Consumes: `h.refPermScope(r, perms...) (all bool, deps []string, ok bool, err error)` (Bestand, `stock_movements_list.go:453`), `permInfraCyber`.
- Produces: `func (h *Handler) obligationSight(r *http.Request, alias string, n int) (cond string, args []any, ok bool)` – Bedingung mit Platzhaltern ab `$n+1` für `infra_obligations <alias>`: Anlage in einer Abteilung, in der die Person `infrastructure.view`, `infrastructure.edit` oder `infrastructure.obligations` hat (Anlagen ohne Abteilung: wer eines der Rechte irgendwo hat), **und** `kind <> 'cybersecurity'` oder Anlage in einer Abteilung mit `infrastructure.cyber`. `ok == false` (kein Recht oder Fehler) ⇒ Aufrufer zeigt keine Einträge. `func (h *Handler) dueObligationsFor(r *http.Request) []obligationView` ersetzt `dueObligations` auf `/infrastructure`; `runObligationReminders` nutzt weiter die ungefilterte `dueObligations(ctx)`.

- [ ] **Step 1: Write the failing test** `TestObligationSightLists` (Integration): Anlagen in Abteilung A und B, je eine fällige Prüfpflicht und ein fälliger Cybersecurity-Eintrag. Person mit `infrastructure.view` nur in A: Überblick, Kalender (`/calendar`-Daten), Planer und „Mein Kalender“ (als verantwortliche Person beider) zeigen genau die Prüfpflicht in A. Mit zusätzlich `infrastructure.cyber` in A: auch Cybersecurity in A, nie B. Rolle `admin`: alle vier. Schnellübersicht: ein überfälliger Cybersecurity-Eintrag macht den Kasten nicht gelb.
- [ ] **Step 2: Run test to verify it fails**
  Run: `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestObligationSightLists` – Expected: FAIL.
- [ ] **Step 3: Implement** `obligationSight` und die Einbindung an den fünf Stellen; in `plant_watch.go` die Teilabfrage um `AND kind <> 'cybersecurity'` ergänzen; Kalenderzeile „Prüfpflicht: …“ nennt die Art (`obligationKinds[kind]`).
- [ ] **Step 4: Run tests to verify they pass** – Befehl wie Step 2, dazu `go test ./internal/web -run 'TestCalendar|TestPlanner|TestPlantWatch'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Prüfpflichten: Überblick, Kalender und Planer nur aus eigenen Abteilungen, Cybersecurity nur mit Recht"`

### Task 6: Anhänge an Einträgen und Nachweisen

**Files:**
- Create: `internal/web/infra_obligation_files.go`
- Modify: `internal/web/uploads.go` (`uploadsHidden`, `uploadsInFirmware`), `internal/modules/attachments/attachments.go:310-365` (`Handler.ListAllowed`), `internal/web/api_guard.go:27-32` (Hook setzen), `internal/web/handler.go` (Routen), `internal/web/infra_obligations.go` (Done nimmt Datei an, `infraObligations` lädt `Files`), `web/templates/infra_detail.gohtml`
- Test: `internal/web/uploads_test.go`, `internal/web/infra_obligation_files_integration_test.go`

**Interfaces:**
- Consumes: `obligationRightsAt`, `obligationKindOf` (Task 3); `attachments.NewService(attachments.NewRepository(h.db)).Upload(ctx, refType, refID, uid, r)` (Bestand, Muster `completion.go:787`).
- Produces:
  - `const refObligation = "obligation"`, `const refObligationLog = "obligation_log"`.
  - `func (h *Handler) InfraObligationFileUploadWeb(w, r)` – `POST /infrastructure/{id}/obligations/{oid}/files` (Recht `Edit`); `func (h *Handler) InfraObligationFileWeb(w, r)` – `GET /infrastructure/{id}/obligations/{oid}/files/{aid}` (Recht `View`; der Anhang muss zu `oid` oder einem Nachweis von `oid` gehören und `oid` zu `{id}`, sonst 404; Antwort mit `Content-Disposition: attachment; filename*=UTF-8''…`, `X-Content-Type-Options: nosniff`); `func (h *Handler) InfraObligationFileDeleteWeb(w, r)` – `POST …/files/{aid}/delete` (Recht `Edit`).
  - `InfraObligationDoneWeb` speichert eine mitgeschickte Datei (Feld `file`, optional) als `obligation_log` am neuen Nachweis; das Formular wird `multipart/form-data`.
  - `var uploadsPrivateDirs = []string{"esppdh", refObligation, refObligationLog}`; `uploadsHidden` und `uploadsInFirmware` (umbenannt in `uploadsInPrivate`) prüfen alle Einträge.
  - `attachments.Handler.ListAllowed func(r *http.Request, refType, refID string) (status int, msg string)`; `List` antwortet bei `status != 0` mit diesem Fehler; ohne Prüfer wie bisher. `func (h *Handler) apiAttachmentList(r *http.Request, refType, refID string) (int, string)` liefert 404 für `obligation`/`obligation_log`, sonst 0. `apiAttachmentWrite` lehnt beide Arten weiter über `default` ab (Test sichert das).
  - Löschen eines Eintrags entfernt seine Anhänge und die der Nachweise (Datensätze und Dateien), in derselben Aktion nach dem `DELETE`.

- [ ] **Step 1: Write the failing tests**
  - `TestUploadsHidesObligationFiles` (Unit, Muster `TestUploadsHiddenWindowsNames`): `/uploads/obligation/x/1.pdf`, `/uploads/Obligation/x/1.pdf`, `/uploads/obligation./x/1.pdf`, `/uploads/obligation_log/y/2.pdf`, `/uploads/a/../obligation/x/1.pdf` → 404; `/uploads/ticket/x/1.jpg` weiter 200; die vorhandenen `esppdh`-Tests bleiben grün.
  - `TestObligationFilesRoutes` (Integration): hochladen mit `Edit` → Datei liegt unter `uploads/obligation/<oid>/`; abrufen mit `View` → 200 und Dateiinhalt; abrufen über eine andere Anlage-Kennung oder mit `aid` eines anderen Eintrags → 404; Cybersecurity-Anhang ohne `infrastructure.cyber` → 404 (nicht 403, verrät nichts); löschen ohne `Edit` → abgelehnt; Eintrag löschen entfernt Anhänge.
  - `TestAttachmentAPIRefusesObligation` (Integration oder Unit mit Hook): `GET /api/v1/attachments/obligation/<oid>` → 404; `POST /api/v1/attachments/obligation/<oid>` → 400.
- [ ] **Step 2: Run tests to verify they fail**
  Run: `go test ./internal/web -run TestUploadsHidesObligationFiles` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestObligationFilesRoutes|TestAttachmentAPIRefusesObligation'` – Expected: FAIL.
- [ ] **Step 3: Implement** wie in Interfaces; Anzeige im Reiter: Dateien als Liste mit Symbol und Größe, Verweis auf die geprüfte Route, Hochladen-Feld nur mit `Edit`. Handbuch-Hinweis zur Dokumentenablage kommt in Task 7.
- [ ] **Step 4: Run tests to verify they pass** – Befehle wie Step 2, dazu `go test ./internal/web -run 'TestUploads|TestApiV1|TestAPIV1'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Prüfungen & Nachweise: Anhänge nur über geprüfte Wege an der Anlage"`

### Task 7: Handbuch, Änderungsprotokoll, Version, offene Punkte

**Files:**
- Modify: `web/templates/help.gohtml:895-1000` (Kapitel `infrastructure`, Abschnitt `#obligations`, Rechte-Liste Zeile 901–902), `CHANGELOG.md`, `VERSION`, `AGENTS.md` (Liste „Offene Punkte“: neuer Punkt für dieses Paket)
- Test: vorhandene `TestHelpChaptersMatch`, `TestHelpPageRenders`, `TestChangelogMatchesVersion`

**Interfaces:**
- Consumes: Texte und Rechte aus Tasks 1–6.
- Produces: Abschnitt „Prüfungen &amp; Nachweise“ (Anker `obligations` bleibt), So-geht's `.hb-howto`: „So legst du ein Pflichtenheft an und gibst es frei“ und „So erfasst du eine Cybersecurity-Bewertung“; Satz zu Löschen nur durch den Bereichsadministrator; Satz zu Anhängen und Dokumentenablage; Rechte-Liste mit „Cybersecurity-Einträge ansehen und pflegen“.

- [ ] **Step 1: Handbuch schreiben** (kurze Sätze, Betriebssprache; Reiter-Name überall „Prüfungen & Nachweise“; Kontexthilfe-Seiten unverändert).
- [ ] **Step 2: `CHANGELOG.md`** neuer Eintrag `## [0.82.111] – 2026-12-05` (vorläufig, Task 8) mit `### Neu` (Cybersecurity und Pflichtenhefte je Anlage; Anhänge an Prüfungen und Nachweisen) und `### Sicherheit` (Prüfpflichten nur noch in der eigenen Abteilung bearbeiten; Kalender und Planer zeigen Prüfpflichten nur aus eigenen Abteilungen; Löschen nur noch Bereichsadministrator Infrastruktur; neues Recht „Cybersecurity-Einträge ansehen und pflegen“); `VERSION` = `0.82.111`.
- [ ] **Step 3: AGENTS.md** Punkt „Teil A Cybersecurity und Pflichtenhefte“ mit Entwurf, Plan, Branch, Migration, Recht; Stand und Datum der Liste anpassen.
- [ ] **Step 4: Run tests**
  Run: `go test ./internal/web -run 'TestHelp|TestChangelog'` – Expected: PASS.
- [ ] **Step 5: Commit** – `git commit -m "Handbuch und Änderungsprotokoll: Cybersecurity und Pflichtenhefte (0.82.111)"`

### Task 8: Prüfung vor dem Merge

**Files:**
- Modify (nur bei Abweichung): `migrations/254_infra_obligation_kinds.up.sql` (Dateiname/Nummer), `migrations/checksums.txt`, `VERSION`, `CHANGELOG.md`, Testdateien mit Migrationsnummer im Kommentar

**Interfaces:**
- Consumes: alles Vorherige.
- Produces: Branch auf dem Stand von `origin/main`, Nummern frei, alle Prüfungen grün.

- [ ] **Step 1: Stand holen** – `git fetch origin main && git merge origin/main`; Konflikte zugunsten von `main`.
- [ ] **Step 2: Nummern prüfen** – `git ls-tree --name-only origin/main migrations/ | sort | tail -5` und `git show origin/main:VERSION`. Ist 254 auf `main` vergeben: Datei auf die nächste freie Nummer umbenennen, Zeile in `checksums.txt` entfernen und mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen` neu eintragen; in der Labor-Datenbank `schema_migrations` den alten Eintrag auf die neue Nummer umschreiben (Schema ist schon da). Liegt `VERSION` auf `main` bei oder über 0.82.111: nächste Korrekturversion, Eintrag in `CHANGELOG.md` nach oben.
- [ ] **Step 3: Dopplungen suchen** – `git diff origin/main...HEAD --stat`; `grep -rn "infrastructure.cyber\|obligation_log\|uploadsPrivateDirs" --include=*.go --include=*.sql` gegen `main`; gleiches Recht, gleiche Route oder gleicher Handbuch-Abschnitt auf `main` → Vorhandenes nutzen.
- [ ] **Step 4: Prüfen** – `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestObligation|TestAttachmentAPI'` – Expected: grün bis auf die bekannten roten Tests aus AGENTS.md.
- [ ] **Step 5: Browser (lokal gerendert)** – Anlage mit allen vier Arten in Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, klassischer und neuer Rahmen: kein Überlauf, keine Konsolenfehler; Konto ohne `infrastructure.cyber` sieht keine Cybersecurity.
- [ ] **Step 6: Commit** – `git commit -m "Abgleich mit main: Nummern geprüft (Ergebnis im Text)"`; Schlussprüfung (Claude und Codex) vor dem Merge nach AGENTS.md.

---

## Selbstprüfung

1. **Abdeckung des Entwurfs (Teil A):** Arten und Spalten → Task 1/2; Recht und Vergabe → Task 1; Rechte je Eintrag, Freigabe, Fassung, Löschen nur Bereichsadministrator → Task 3; Reiter, unsichtbares Cybersecurity → Task 4/5; Kalender/Planer/Überblick nach Abteilung, Schnellübersicht → Task 5; Anhänge und `/uploads/` (4.6) → Task 6; Handbuch/CHANGELOG (4.7) → Task 7; Nummern beim Merge → Task 8. Bewusst nicht hier: Feld „Grundlage“ als Auswahl (Rechtskataster), Netz/VLAN als Auswahl, Art „Abnahme“ (Teil C).
2. **Schrittprüfung:** Jede Code-Stufe nennt Datei, Signatur und die festen Werte; Funktionskörper nur dort, wo nichts anderes folgt (keiner).
3. **Namen:** `obligationKindDefs`, `obligationKindDefOf`, `obligationRightsAt`, `obligationKindOf`, `obligationSight`, `dueObligationsFor`, `refObligation`, `refObligationLog`, `uploadsPrivateDirs`, `apiAttachmentList` – in allen Tasks gleich.
4. **Review Focus:** fünf Punkte, je mit Test in Task 3 bzw. 6.
5. **Umfang:** Plan kürzer als der zu schreibende Code; keine Funktionskörper.

---

## Gliederung der folgenden Teilpakete (je eigener Plan nach Bestätigung)

**B1 – Projektmodus: Grundlage und Weboberfläche** (Migration 255 vorläufig, Rechte `infrastructure.construction` (Sonderrecht) und `infrastructure.invest` (Investitionen), beide per Migration an `admin`)
- Ziel: Anlagen im Bau, Mitglieder am Projekt, zentrale Sperre und Abteilungs-Aufhebung, alle Web-Wege (Baum mit Wasserzeichen, nur oberster Knoten, Hinweisseite, QR, Strg+K, Auswahl, Vorgangslisten, Kalender, Planer, Widgets, Benachrichtigungen). Schalter zum Einschalten bleibt verborgen.
- Dateien: `migrations/255_infra_construction.up.sql`, neu `internal/web/construction_sight.go`, `internal/web/project_members.go`; geändert `perm_gate.go` (`hasPermRec`, `recordDepartmentsErr`), `dept_scope.go` (`sightSQL` statt `scopeSQL`), `tree_frame.go`, `infra_web.go`, `asset_info.go`, `palette.go`, `projects_handler.go`, Vorlagen `infra_detail.gohtml`, `project_detail.gohtml`, `widgets/work_tree.gohtml`, `web/static/ui/pdh.css`.
- Abhängigkeiten: keine zu Teil A (läuft parallel möglich); Wächter `TestSightSQLEverywhere`, `TestConstructionSightCoverage`.

**B2 – Projektmodus: übrige Wege, Schalter frei**
- Ziel: Sperre an `/api/v1` (Paket `internal/core/infrastructure` über eingehängte Prüfung), App (`app_assets.go`, Schreibwege), Copilot/KI-Zugang (`copilot_data.go`, `mcp_*.go`), Leitstand, Anlagen- und Kiosk-Terminals, Lager (`movement_ref.go`, `reservations.go`), Messwerte/Zuordnungen, Statistik, Abgleich; danach Schalter sichtbar.
- Dateien: `cmd/server/main.go` (Hooks), `internal/core/infrastructure/infrastructure.go`, genannte Web-Dateien.
- Abhängigkeiten: B1.

**C – Übergabe und Komfort**
- Ziel: Übergabe-Assistent mit Prüfliste (warnen, Grund in der Historie), Wartungspläne ruhen bis zur Übergabe, „Jahresplan erzeugen“ beim Übergeben, Menüband-Gruppe „Projekt“, Warnung beim Zuweisen an Nicht-Mitglieder, Art `acceptance` („Abnahme“) in eigener Migration.
- Dateien: neue Migration (Art `acceptance`), `infra_obligations.go` (Art), neu `internal/web/construction_handover.go`, `maintenance`-Planlauf, `ribbon.go`/`page_actions.go`.
- Abhängigkeiten: A (Arten, Pflichtenheft-Status) und B2.
