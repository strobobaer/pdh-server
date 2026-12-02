# Abgleich: Regel-Liste je Zielart, rückwirkend umwandeln, Beendigung, Zuständigkeit, Kommentare – Bauplan (0.82.101)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Der Abgleich entscheidet je Zeile per Regel-Liste zwischen Störung, Ticket, Rüstzeit, Ordnung & Sauberkeit und Stillstand, übernimmt „Beendet am“ aus dem Fremdsystem, setzt Zuständigkeiten nach Kategorie, ordnet Kommentare als Kommentar/Maßnahme/Ursache zu und kann all das rückwirkend auf bisherige Importe anwenden (mit Umwandeln und Weiterleitung).

**Architecture:** Die Regel-Liste ersetzt die Ja/Nein-Regel im Profil (`extsync.TargetRule`), alte Regeln werden beim Lesen umgedeutet. Neue Ziele `setup`/`clean`/`downtime` sind eigene `extsync.Target`-Umsetzungen auf `ruesten.Store` und `stillstand.Store`. Umwandeln ist ein eigenes Paket `internal/core/recmove` mit Tabelle `record_moved`; das rückwirkende Anwenden ist ein Lauf von `Inbound` mit Vorschau als Hintergrundauftrag am aktiven Server.

**Tech Stack:** Go (Repo-Stand), PostgreSQL (Migrationen 242–246), html/template + htmx, Sortable (mitgeliefert unter `web/static/vendor/sortablejs`), Labor-SQL-Server für Integrationstests.

**Spec:** `docs/superpowers/specs/2026-12-02-abgleich-zielart-design.md` (Abschnitte 1–7, vom Anwender entschieden). Bestand: `docs/superpowers/notes/2026-12-02-abgleich-zielart-bestand.md`.

## Global Constraints

- Version **0.82.101**, ein Eintrag in `CHANGELOG.md` (`## [0.82.101] – 2026-12-02`), `VERSION` gleichzeitig.
- Migrationen **242–246**, nur anhängen; Einträge in `migrations/checksums.txt` mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`. Bestehende Migrationen nie ändern. CHECK-Erweiterungen per `DROP CONSTRAINT IF EXISTS … ADD CONSTRAINT … NOT VALID` (Vorbild 235); die automatischen Namen (`sync_links_ref_type_check`, `sync_map_entries_kind_check`, `setup_times_origin_check`, `setup_reasons_grp_check`, `sync_runs_direction_check`) vorher in der Labor-DB mit `\d <tabelle>` bestätigen.
- Kein neues Recht: einrichten `sync.edit`, rückwirkend anwenden `sync.run` (je Profil über `h.syncCan(r, perm, id)`), Zuständigkeit an Kategorien `categories.manage`. Neue POST-Routen in `gateRules` (`perm_gate.go`) eintragen.
- Spiegel: kein Lauf, kein Rückwirkend-Auftrag (`h.syncRunner == nil` → Meldung „Auf diesem Server läuft der Abgleich nicht (Spiegel)“); Wartung: `ErrMaintenance` wie `RunNow`.
- Stille beim rückwirkenden Anwenden: `SET LOCAL pdh.sync_silent = '1'` und `SET LOCAL pdh.sync_origin = '1'` in jeder schreibenden Transaktion des Auftrags; keine Chat-, Mail- oder Broker-Hinweise.
- Texte: Deutsch, Anwendersprache; neue Oberflächentexte über `t` mit Einträgen in den vier Katalogen (en, ro, tr, mk). Zielart-Bezeichnungen: „Störmeldung“, „Ticket“, „Rüstzeit“, „Ordnung & Sauberkeit“, „Stillstand“.
- Neue Oberfläche in Fiori/Fluent × hell/dunkel; Farben nur aus `tokens.css` (`TestColorLiteralsRatchet`), keine Vorlagen-Syntax in `web/static/ui/`.
- Handbuch-Kapitel Abgleich, Kategorien und Rüstzeiten (`help.gohtml`) nachziehen.
- Tests in Git Bash mit `PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_test?sslmode=disable'`; Labor-SQL-Server-Tests zusätzlich mit `PDH_TEST_MSSQL_DSN` (siehe `deploy/lab/mssql/LIESMICH.md`).
- Bekannt rote Tests (nicht diesem Paket zurechnen): `TestUpdateRetryAfterPDHUpdate`, `TestUpdateForceRetries`, `TestUpdateNoSpaceForCandidate`, `TestUpdateSwitchOff`, `TestITNet*`, `TestTerminalGlobalSlidesJSON`, `TestTerminalPlan*`, `TestUUIDv7Policy`.

## Festlegungen dieses Plans (wo der Entwurf schweigt oder der Code anders ist)

1. **Keine Vorgangsnummern bei Tickets/Störungen** – sie haben nur eine UUID. „Neue Nummer“ heißt neue `pdh_uuid_v7()`; Verlaufstexte nennen den Titel: „Aus Ticket „<Titel>“ umgestellt“.
2. **`sync_links.ref_type` bekommt `setup`, `clean`, `downtime`** (statt `setup` + Spalte, wie der Entwurf vorschlägt): Zielart = `ref_type` überall; Umstellen Rüstzeit ↔ Ordnung & Sauberkeit ist ein `UPDATE setup_times SET kind` plus Link.
3. **`sync_profiles.target_type` bleibt `ticket|fault`** (Grundziel für Vorgaben). Profile nur für Rüstzeiten oder Stillstände: Regel-Modus mit leerer Liste und Vorgabe-Art `setup`/`clean`/`downtime`.
4. **Ordnung & Sauberkeit** = `setup_times.kind = 'clean'`; Grund optional über einen mitgelieferten Grund `clean_default` („Ordnung & Sauberkeit“, `grp = 'clean'`) statt `reason_id` nullable. Je Anlage läuft höchstens eine Rüstzeit **und** eine Ordnung & Sauberkeit (Index je `kind`). Ordnung & Sauberkeit zählt nirgends als Rüsten: Auswertung, Terminal-Folie, Anlagenzustand, Vorgangsbrett Rüstzeiten und Überwachung filtern `kind = 'setup'`; Seite Rüstzeiten und Auswertung haben den Umschalter „Rüsten | Ordnung & Sauberkeit“.
5. **Rüstzeiten aus dem Abgleich lösen keine „Störung durch Rüsten“ aus** (`origin = 'sync'` ist von der Überwachung ausgenommen) – das Fremdsystem führt sie.
6. **Fehlende Pflichtangaben** (Anlage, Beginn, bei Rüstzeit Grund) und „läuft schon an der Anlage“: die Zeile wird nicht angelegt, als Zeilenfehler mit Klartext gemeldet und beim nächsten Lauf erneut versucht.
7. **Umwandeln nur über „Auf alle bisherigen Importe anwenden“.** Normale Läufe behalten die Art und melden: „Zeile X: nach den Regeln jetzt <Art>, bleibt aber <Art> (schon verknüpft) – „Auf alle bisherigen Importe anwenden“ stellt um“.
8. **Umwandeln in/aus Rüstzeit, Ordnung & Sauberkeit, Stillstand:** Kommentare und Maßnahmen werden Verlaufseinträge des neuen Datensatzes; Kategorien, Feldwerte (nur gleiche Feldsätze), Anhänge und Verlauf ziehen mit. **Gesperrt** (bleibt, steht im Ergebnis) bei gebuchtem Material, Reservierungen oder Zeitbuchungen am alten Vorgang. Ticket ↔ Störung ist gesperrt bei Tickets mit App-Anfrage oder Alarmzustand (`app_request_id`, `energy_threshold_state`, `it_net_alarm_state`).
9. **„Beendet am“ wieder leer** öffnet nur, wenn ein zugeordneter Status nicht gleichzeitig „erledigt“ sagt; der vorige Status kommt aus dem letzten Verlaufseintrag `field_name='status'` vor dem Abschluss, sonst Grundstatus (`open`/`detected`).
10. **Zuständigkeit nach Kategorie:** Im Abgleich rechnet Go vor dem Anlegen (Zuordnungsliste vor Kategorie, nur leere Felder, ausdrücklich gesetzte bleiben); auf allen anderen Wegen füllt ein Auslöser `AFTER INSERT ON record_categories` (Module `ticket`, `fault`) leere Felder – auch wenn die Kategorie später per Chip kommt; überschrieben wird nie. „Im Fremdsystem gesetzte Person“ gibt es noch nicht als Zielfeld (kommt nicht mit).
11. **Kommentar-Ursache:** Das Feld „Ursache“ wird aus dem Teil vor der Trennzeile `— Aus dem Fremdsystem —` (von Hand) und den übernommenen Ursachen (zeitlich, je Zeile `<Verfasser>, <TT.MM.JJJJ HH:MM>: <Text>`) neu zusammengesetzt. Verfasser einer Maßnahme: `FindReporter`-Treffer, sonst Systembenutzer mit Vorsatz „<Name>: “. Geänderter Text wird nur bei Kommentaren mit echtem Schlüssel erkannt (ein Prüfwert-Schlüssel ändert sich mit dem Text).
12. **Fortschritt:** Karte „Rückwirkend anwenden“ mit Balken (Abfrage alle 2 s) und `pdhStatusProgress()` in der Statusleiste; Ergebnis im Protokoll des Profils (`sync_runs.direction = 'umstellen'`).
13. **Stille über den Kontext:** `extsync.WithSilent(ctx)` statt neuer Parameter an `Target.Apply`.
14. **Bestandsfehler mitbehoben:** Verlaufseinträge (`inbound.go` `HistoryNote`) und Hinausschreiben (`outbound.go`) nutzen `link.RefType` statt `p.TargetType`; neue Arten werden nie hinausgeschrieben.

## Review Focus

1. **Altprofile ändern sich nicht:** Profil mit `row_target_column`/`row_target_fault_value` oder `row_target_rule` liefert nach dem Update dieselben Zielarten (Test in Task 1).
2. **Umwandeln verliert nichts und bucht nichts doppelt:** reservierte Teile werden umgehängt, nicht zurück- und neu gebucht; keine Zeile mit alter ID in den Bezugstabellen (Test in Task 6).
3. **Vorschau = Ausführung:** dieselben Zahlen bei unveränderter Quelle (Test in Task 7).
4. **Stille:** rückwirkendes Anwenden erzeugt keine `record_change_queue`-Einträge, auch nicht für Kommentare (der Ticket-Kommentar-Auslöser kennt `sync_silent` bisher nicht) (Tests in Task 7 und 9).
5. **Fremddatum statt jetzt:** `resolved_at` = „Beendet am“, keine `stock_movements` außer der Freigabe der Reservierung, keine `time_entries` (Test in Task 5).

---

### Task 1: Regel-Liste im Modell, Speicher und Lauf (Migration 242)

**Files:**
- Create: `migrations/242_sync_target_rules.up.sql`
- Create: `internal/modules/extsync/targetrules.go`, `internal/modules/extsync/targetrules_test.go`, `internal/modules/extsync/targetrules_integration_test.go`
- Modify: `internal/modules/extsync/model.go` (Konstanten, `Profile`, `Preview`, `CheckFields`), `rowrule.go` (`refTypeLabel` → `TargetKindLabel`), `store.go` (`profileCols`, `scanProfile`, INSERT/UPDATE, `changed` 232-237), `inbound.go` (`exec` 676-692, `rowTarget` 462-470, Hinweis 1081-1087, `HistoryNote` 1639), `outbound.go` (146, 221, 242, 290, 465), `setup.go` (`CheckRowTarget`), `template_payload.go`, `profile_write.go` (Fingerprint)
- Test: `internal/modules/extsync/rowrule_integration_test.go` (Hinweistext)

**Interfaces:**
- Produces:
  - `const RefSetup = "setup"; RefClean = "clean"; RefDowntime = "downtime"`; `var TargetKinds = []string{RefFault, RefTicket, RefSetup, RefClean, RefDowntime}`; `func TargetKindLabel(kind string) string` (Texte siehe Global Constraints).
  - `type TargetRule struct { Kind string \`json:"kind"\`; Rule RowRule \`json:"rule"\` }`; `const MaxTargetRules = 10`.
  - `Profile.RowRules []TargetRule`, `Profile.RowDefault string` (leer = Regel-Modus aus).
  - `func (p *Profile) EffectiveRules() (rules []TargetRule, def string)` – `RowRules`/`RowDefault`, sonst Altregel → `[{fault, EffectiveRowRule()}]`, `"ticket"`; ohne beides `nil, ""`.
  - `func (p *Profile) PerRowTarget() bool` = `def != ""` aus `EffectiveRules`.
  - `func MatchTarget(rules []TargetRule, def string, row map[string]any) (kind string, rule, group int)` – erste passende Regel (1-basiert), sonst `def, 0, 0`.
  - `func ValidateTargetRules(rules []TargetRule, def string, known func(string) bool, name func(string) string) error`.
  - `func RuleKinds(rules []TargetRule, def string) []string` (benutzte Arten, Vorgabe zuerst, ohne Doppelte).
  - `Preview.Rule int` (neben `RuleGroup`).

- [ ] **Step 1: Migration 242 schreiben**

```sql
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_rules jsonb;
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_default text NOT NULL DEFAULT ''
  CHECK (row_target_default IN ('','ticket','fault','setup','clean','downtime'));
ALTER TABLE sync_links DROP CONSTRAINT IF EXISTS sync_links_ref_type_check;
ALTER TABLE sync_links ADD CONSTRAINT sync_links_ref_type_check
  CHECK (ref_type IN ('ticket','fault','setup','clean','downtime')) NOT VALID;
ALTER TABLE sync_map_entries DROP CONSTRAINT IF EXISTS sync_map_entries_kind_check;
ALTER TABLE sync_map_entries ADD CONSTRAINT sync_map_entries_kind_check
  CHECK (kind IN ('asset','asset_part','category','downtime_reason','setup_reason')) NOT VALID;
ALTER TABLE sync_runs DROP CONSTRAINT IF EXISTS sync_runs_direction_check;
ALTER TABLE sync_runs ADD CONSTRAINT sync_runs_direction_check
  CHECK (direction IN ('herein','hinaus','test','umstellen')) NOT VALID;
```
Danach Checksumme anhängen (Befehl aus Global Constraints).

- [ ] **Step 2: Failing Unit-Tests in `targetrules_test.go`**

```go
func TestMatchTargetFirstWins(t *testing.T) {
	rs := []TargetRule{
		{Kind: RefFault, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: []string{"S"}}}}}}},
		{Kind: RefSetup, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: []string{"S", "R"}}}}}}},
	}
	k, n, _ := MatchTarget(rs, RefTicket, map[string]any{"Art": "S"}); if k != RefFault || n != 1 { t.Fatal(k, n) }
	k, n, _ = MatchTarget(rs, RefTicket, map[string]any{"Art": "R"}); if k != RefSetup || n != 2 { t.Fatal(k, n) }
	k, n, _ = MatchTarget(rs, RefTicket, map[string]any{"Art": "X"}); if k != RefTicket || n != 0 { t.Fatal(k, n) }
}
func TestEffectiveRulesLegacy(t *testing.T) // RowTargetColumn="IstStoerung", RowTargetFaultValue="" → 1 Regel {fault, legacyRowRule}, def "ticket"; Profil mit RowRule → dieselbe Regel; ohne alles → nil, ""
func TestValidateTargetRules(t *testing.T)  // unbekannte Art → Fehler; > MaxTargetRules → Fehler; Regel ohne Bedingung → „Regel 2 hat keine Bedingung“; Regeln ohne Vorgabe-Art → Fehler; unbekannte Spalte → Meldung mit Spaltennamen
func TestRuleKinds(t *testing.T)            // Vorgabe zuerst, ohne Doppelte
```

- [ ] **Step 3: Testlauf, schlägt fehl**

Run: `go test ./internal/modules/extsync -run 'TestMatchTarget|TestEffectiveRules|TestValidateTargetRules|TestRuleKinds' -count=1`
Expected: FAIL (undefined: TargetRule …)

- [ ] **Step 4: `targetrules.go` umsetzen, Profil laden/speichern**

`scanProfile` liest `row_target_rules` (jsonb → `[]TargetRule`, unlesbar = leer) und `row_target_default`. Speichern schreibt beide und setzt `row_target_rule = NULL`, `row_target_column = ''`, `row_target_fault_value = ''`, sobald `RowRules` oder `RowDefault` gesetzt sind (Altspalten nur noch lesen). Beide neuen Spalten kommen in den `changed`-Vergleich und in `ProfileFingerprint`. `CheckFields(p)` vereinigt `Fields(k)` über `RuleKinds` (Profilziel zuerst, wenn es darunter ist). `TemplatePayload` bekommt optional `RowRules []TargetRule json:"row_rules,omitempty"` und `RowDefault string json:"row_default,omitempty"`; altes `row_rule` wird beim Anwenden zu `[{fault, row_rule}]`, `"ticket"` (Format bleibt 1).

- [ ] **Step 5: Lauf umstellen**

`exec`: `r.rules, r.def = p.EffectiveRules(); r.perRow = r.def != ""`; `fieldsByTarget`/`mapsByTarget` für alle `RuleKinds`. `rowTarget` ruft `MatchTarget` und füllt `c.target`, `c.rule`, `c.ruleGroup`. Hinweis bei verknüpfter Zeile mit anderer Art (Festlegung 7):
`fmt.Sprintf("Zeile %s: nach den Regeln jetzt %s, bleibt aber %s (schon verknüpft) – „Auf alle bisherigen Importe anwenden“ stellt um", fk, TargetKindLabel(c.target), TargetKindLabel(link.RefType))`.
`HistoryNote.RefType` = `link.RefType`. Outbound: Ziel über `o.Targets[link.RefType]`; Links mit `ref_type` außerhalb `ticket|fault` werden übersprungen.

- [ ] **Step 6: Integrationstests** (in `targetrules_integration_test.go`, Fixture `newInFix`)

```go
func TestInboundRuleListKinds(t *testing.T)      // 3 Zeilen, Regeln fault/ticket, Vorgabe ticket → Arten wie erwartet, Preview.Rule gesetzt
func TestInboundLegacyRuleUnchanged(t *testing.T) // Profil nur mit RowTargetColumn → gleiche Arten wie vor dem Umbau
func TestHistoryNoteUsesLinkType(t *testing.T)   // Ticket-Profil, Zeile wird Störung, Änderung → Verlaufseintrag mit ref_type 'fault'
```
`TestInboundRowRule` auf den neuen Hinweistext („nach den Regeln jetzt Störmeldung, bleibt aber Ticket“) umstellen.

- [ ] **Step 7: Tests grün**

Run: `go test ./internal/modules/extsync -count=1` (mit `PDH_TEST_DSN`) und `go test ./pkg/database -run TestMigrationsFrozen -count=1`
Expected: PASS

- [ ] **Step 8: Commit** – `git commit -m "Abgleich 0.82.101: Regel-Liste je Zielart im Profil und im Lauf (Migration 242)"`

---

### Task 2: Reiter „Ziel“ – Regel-Liste bearbeiten, Vorschau, Sperre fällt

**Files:**
- Modify: `internal/web/sync_rule.go` (`syncRuleEdit` → Liste, `syncRuleFromForm` → Liste), `internal/web/sync_actions.go` (`SyncTargetWeb` 221-290, Sperre 238-266), `internal/web/sync_pages.go` (`syncTargetView`, `syncTargetLabels` → `extsync.TargetKindLabel`), `web/templates/widgets/sync_target.gohtml`, `web/templates/widgets/sync_rule.gohtml`, `internal/web/handler.go` (Route), `internal/web/mcp_sync.go` (420-450, 506-540, 618-623)
- Create: `web/static/ui/pdh-sync-rules.js` (Reihenfolge per Ziehen mit Sortable und per Pfeiltasten), Einbindung auf der Abgleich-Seite
- Test: `internal/web/sync_rule_test.go`, `internal/web/sync_pages_test.go`

**Interfaces:**
- Consumes: Task 1 (`TargetRule`, `MatchTarget`, `ValidateTargetRules`, `TargetKindLabel`).
- Produces: Formularfelder `r<N>_kind`, `r<N>_g<G>_c<C>_{col,op,v,more}`, `r_order` (kommagetrennte Regelnummern), `row_default`; `func syncRulesFromForm(r *http.Request) ([]extsync.TargetRule, string)`; Route `GET /sync/{id}/rule-preview` (`sync.edit`) → Fragment `sync-rule-preview`.

- [ ] **Step 1: Failing Tests**

```go
func TestSyncRulesFromForm(t *testing.T)         // zwei Regeln, r_order="2,1" → Reihenfolge getauscht; Regel ohne Bedingung wird verworfen; row_default="ticket"
func TestSyncTargetSaveWithLinks(t *testing.T)   // Profil mit sync_links-Eintrag: Regel-Modus einschalten und Regeln ändern wird gespeichert (keine Meldung „kann nicht mehr …“)
func TestSyncRulePreviewFragment(t *testing.T)   // Beispielzeilen Art „S“/„X“ → Spalte „Diese Zeile wäre“: „Störmeldung (Regel 1)“ bzw. „Ticket (Vorgabe)“
func TestSyncTargetPageShowsRuleList(t *testing.T) // je Regel Auswahl der Zielart mit allen fünf Arten
```
`TestSyncPagesRequirePermission` um `/rule-preview` mit `sync.edit` erweitern.

- [ ] **Step 2: Testlauf, schlägt fehl** – `go test ./internal/web -run 'TestSyncRule|TestSyncTarget' -count=1` → FAIL

- [ ] **Step 3: Umsetzen**

Editor: je Regel eine Karte mit Nummer, Zielart-Auswahl, Gruppen/Bedingungen wie heute (Baustein `sync-rule-edit` je Regel mit Präfix `r<N>_`), Tasten „Nach oben“/„Nach unten“ (mit `aria-label`) und Ziehgriff; eine leere Regel zum Hinzufügen; darunter „Sonst (Vorgabe-Art)“. Auswahl `target_kind` bleibt für das Grundziel (Ticket/Störmeldung); „je nach Regel“ schaltet den Regel-Modus. Sperre bei Verknüpfungen bleibt nur für das Grundziel außerhalb des Regel-Modus (Text unverändert). Vorschau: Taste „Vorschau mit Beispielzeilen“ lädt `GET /sync/{id}/rule-preview` (bis 20 Zeilen über denselben Lesezugriff wie `/sync/{id}/sample`, Regeln aus dem Formular per `hx-include`), Tabelle Schlüssel | Diese Zeile wäre. MCP: Ausgabe `row_rules` (je Regel `kind`, `text`) und `row_default`; `mcpSyncHideRule` auf jede Regel anwenden.

- [ ] **Step 4: Tests grün** – derselbe Befehl, dazu `go test ./internal/web -run 'TestSync|TestMCPSync|TestColorLiteralsRatchet|TestUIFilesNoTemplateSyntax' -count=1` → PASS

- [ ] **Step 5: Commit** – `git commit -m "Abgleich 0.82.101: Regel-Liste im Reiter Ziel mit Reihenfolge und Vorschau"`

---

### Task 3: Rüstzeiten mit Art „Ordnung & Sauberkeit“ und Herkunft Abgleich (Migration 243)

**Files:**
- Create: `migrations/243_setup_kind.up.sql`
- Modify: `internal/modules/ruesten/model.go`, `store.go` (Create 598-645, Overdue 800, Running 407-417, List 736, laufende Abfrage beim Wechsel ~470), `internal/web/setup_report.go` (319, 347, 390, 433), `internal/web/terminal_stats.go` (224, 239), `internal/web/setup_easy.go` (175-198), `internal/web/app_work.go` (68), `internal/web/work_board.go` (110-120), `internal/web/setup_wire.go` (Titel), Vorlagen der Rüstzeiten-Liste und der Auswertung (Umschalter), `internal/web/setup_catalog.go` (Auswahlen nur `grp='setup'`)
- Test: `internal/modules/ruesten/store_integration_test.go`, `monitor_integration_test.go`, `internal/web/setup_report_test.go`, `setup_pages_test.go`

**Interfaces:**
- Produces:
  - `const KindSetup = "setup"; KindClean = "clean"; OriginSync = "sync"`; `Entry.Kind string`; `ManualInput.Kind string` (leer = setup); `Filter.Kind string`.
  - `func (s *Store) CreateTx(ctx context.Context, tx pgx.Tx, in ManualInput, userID string) (*Entry, error)` – wie `Create` in fremder Transaktion; erlaubt `Origin == OriginSync`; bei `Kind == KindClean` und leerem `ReasonID` der Grund `clean_default`.
  - `func (s *Store) SetEndTx(ctx context.Context, tx pgx.Tx, id string, end *time.Time, userID, note string) error` – `end != nil`: `status='done'`, `ended_at=end` (auch Ende ändern); `end == nil`: wieder laufend (`status='running'`, `ended_at=NULL`), Konflikt → `ErrAlreadyRunning`; Verlauf je Änderung.
  - `func (s *Store) SetKindTx(ctx context.Context, tx pgx.Tx, id, kind, userID string) error`.

- [ ] **Step 1: Migration 243**

```sql
ALTER TABLE setup_times ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'setup' CHECK (kind IN ('setup','clean'));
ALTER TABLE setup_times DROP CONSTRAINT IF EXISTS setup_times_origin_check;
ALTER TABLE setup_times ADD CONSTRAINT setup_times_origin_check CHECK (origin IN ('easy','manual','sync')) NOT VALID;
DROP INDEX IF EXISTS uq_setup_times_running;
CREATE UNIQUE INDEX IF NOT EXISTS uq_setup_times_running ON setup_times (infrastructure_id, kind) WHERE status = 'running';
ALTER TABLE setup_reasons DROP CONSTRAINT IF EXISTS setup_reasons_grp_check;
ALTER TABLE setup_reasons ADD CONSTRAINT setup_reasons_grp_check CHECK (grp IN ('setup','clean')) NOT VALID;
INSERT INTO setup_reasons (key, name, grp, sort) VALUES ('clean_default', 'Ordnung & Sauberkeit', 'clean', 900)
  ON CONFLICT (key) DO NOTHING;
```

- [ ] **Step 2: Failing Tests**

```go
func TestCleanAndSetupRunInParallel(t *testing.T)  // gleiche Anlage: laufende Rüstzeit + laufende Ordnung & Sauberkeit erlaubt; zweite laufende clean → ErrAlreadyRunning
func TestCleanDefaultReason(t *testing.T)          // CreateTx Kind clean ohne Grund → Grund clean_default
func TestOverdueIgnoresCleanAndSync(t *testing.T)  // überfällige clean- und sync-Einträge nicht in Overdue; Monitor legt keine Störung an
func TestSetEndTxReopenAndChange(t *testing.T)     // Ende setzen, ändern, leeren (laufend); Leeren bei schon laufender gleicher Art → ErrAlreadyRunning
func TestSetupReportOnlyKind(t *testing.T)         // Auswertung „Rüsten“ ohne clean-Minuten, „Ordnung & Sauberkeit“ nur clean
func TestPlantStateIgnoresClean(t *testing.T)      // laufende clean → Anlagenzustand nicht „Rüsten“
```

- [ ] **Step 3: Testlauf, schlägt fehl** – `go test ./internal/modules/ruesten ./internal/web -run 'Clean|OverdueIgnores|SetEndTx|SetupReportOnlyKind|PlantStateIgnoresClean' -count=1` → FAIL

- [ ] **Step 4: Umsetzen**

Alle Abfragen unter **Files** bekommen `kind = 'setup'`; Auswertung und Seite Rüstzeiten filtern `kind` nach Umschalter `?art=setup|clean` (Vorgabe `setup`); `Overdue` zusätzlich `AND s.origin <> 'sync'`. Auswahlen für Tasten und Gründe zeigen nur `grp = 'setup'`. Titel einer Ordnung & Sauberkeit: „Ordnung & Sauberkeit RZ-0012“ (gemeinsame Nummer). Ordnung & Sauberkeit erscheint nicht im Vorgangsbrett „Rüstzeiten“.

- [ ] **Step 5: Tests grün** – `go test ./internal/modules/ruesten ./internal/web -run 'Setup|Clean|Overdue|Monitor|PlantWatch|WorkKind' -count=1` und `go test -tags integration ./internal/web -run 'TerminalStats|TerminalSetup' -count=1` → PASS

- [ ] **Step 6: Commit** – `git commit -m "Rüstzeiten 0.82.101: Art Ordnung & Sauberkeit, Herkunft Abgleich (Migration 243)"`

---

### Task 4: Ziele Rüstzeit, Ordnung & Sauberkeit und Stillstand im Abgleich

**Files:**
- Create: `internal/modules/extsync/target_setup.go`, `internal/modules/extsync/target_downtime.go`, `target_setup_integration_test.go`, `target_downtime_integration_test.go`
- Modify: `internal/modules/extsync/model.go` (`Fields`), `mapentries.go` (`KindSetupReason`, `MapKinds`, Label „Rüstgrund“), `inbound.go` (`processNew`, `defaultStatusOf`, Pflichtfelder), `internal/modules/stillstand/store.go`, `internal/web/sync_wire.go` (`syncTargets`), `internal/web/sync_mapentries.go` (`syncMapTargets` für Rüstgrund), `internal/web/sync_ops.go` (Pfade/Anzeige je Art: `/setup/<id>`, Stillstand → Anlagen-Historie), `internal/web/record_origin.go` (`originTables` um setup/downtime)
- Test: `internal/modules/extsync/mapentries_test.go`

**Interfaces:**
- Consumes: Task 1 (Arten), Task 3 (`ruesten.Store.CreateTx`, `SetEndTx`, `KindClean`, `OriginSync`).
- Produces:
  - `func NewSetupTarget(db *pgxpool.Pool, st *ruesten.Store, kind string) Target` (`kind` = `setup` oder `clean`), `func NewDowntimeTarget(db *pgxpool.Pool, st *stillstand.Store) Target`.
  - Felder `Fields(kind)`: setup/clean: `title` + `description` (→ `note`, Titel davor, ≤ 1000), `reporter_name` (→ `operator_name`), `infrastructure_id`/`asset_part_id` (Pflicht), `setup_reason_id` (ref `KindSetupReason`, Pflicht nur bei setup), `started_at` („Beginn“, time, Pflicht), `category_id`; downtime: dieselben ohne Rüstgrund, mit `downtime_reason_id`, `reporter_name` → `actor_name`. `closed_at` kommt in Task 5.
  - `stillstand.OriginSync = "sync"`; `func (s *Store) CreateTx(ctx context.Context, tx pgx.Tx, in SyncInput) (string, error)` mit `SyncInput{InfraID string; ReasonID *string; ReasonName, Note, ActorName, ActorID string; Start time.Time; End *time.Time}`; `func (s *Store) SetEndTx(ctx context.Context, tx pgx.Tx, id string, end *time.Time, actorID string) error` (`nil` = wieder laufend, `uq_downtimes_running` → `ErrAlreadyRunning`).
  - Ohne zugeordneten Beginn: Rückfall auf die Anlagezeit der Zeile (`CreatedColumn`), sonst Zeilenfehler „Beginn fehlt“.

- [ ] **Step 1: Failing Tests**

```go
func TestInboundSetupTarget(t *testing.T)          // Regel Art=R → Rüstzeit: Anlage und Rüstgrund aus Zuordnungslisten, Beginn aus Spalte, origin 'sync', Link ref_type 'setup'
func TestInboundCleanTarget(t *testing.T)          // Art=O → kind 'clean', Grund clean_default, Link ref_type 'clean'
func TestInboundDowntimeTarget(t *testing.T)       // Art=D → downtimes-Zeile, origin 'sync', fault_id NULL, Link ref_type 'downtime'
func TestInboundSetupMissingRequired(t *testing.T) // ohne Anlage bzw. Rüstgrund: kein Datensatz, Zeilenfehler „Anlage fehlt“/„Rüstgrund fehlt“; nach Zuordnung legt der nächste Lauf an
func TestInboundSetupRunningConflict(t *testing.T) // laufende Rüstzeit an der Anlage → Zeilenfehler „läuft schon“, nach deren Ende im nächsten Lauf angelegt
func TestMapKindSetupReason(t *testing.T)          // MapKindLabel("setup_reason") == "Rüstgrund"; resolveRefs ersetzt setup_reason_id
```

- [ ] **Step 2: Testlauf, schlägt fehl** – `go test ./internal/modules/extsync -run 'Setup|Clean|Downtime|SetupReason' -count=1` → FAIL

- [ ] **Step 3: Umsetzen** – Beide Ziele erfüllen `Target`: `Create`, `Read`, `Apply`, `Note` (→ `record_history` mit `ref_type` `setup` bzw. `downtime`), `AddImportedComment` (→ Verlaufseintrag „Kommentar aus dem Fremdsystem: …“), `FindOrigin` (über `record_history` wie `recordTarget`). Schreiben immer mit `SET LOCAL pdh.sync_origin='1'`, still bei `CreateOptions.Silent` (ab Task 7 auch bei `IsSilent(ctx)`). Zuordnungsliste „Rüstgrund“ wählt aus `setup_reasons WHERE active AND grp='setup'`.

- [ ] **Step 4: Tests grün** – `go test ./internal/modules/extsync ./internal/modules/stillstand ./internal/web -run 'Setup|Clean|Downtime|SyncMaps|MapKind' -count=1` → PASS

- [ ] **Step 5: Commit** – `git commit -m "Abgleich 0.82.101: Rüstzeit, Ordnung & Sauberkeit und Stillstand als Ziel"`

---

### Task 5: Zielfeld „Beendet am“ für alle Arten

**Files:**
- Modify: `internal/modules/extsync/model.go` (Feld), `target.go` (`selectSQL`/`scan` 274-303, `applyTx`, `Create` `rest`-Liste 237, `archiveTx` 667-690), `target_setup.go`, `target_downtime.go`, `inbound.go` (`planApply` 1364, `planCreate` 1400), `internal/web/sync_ops.go` (`syncValuesText`), `internal/web/mcp_sync.go` (71, 965-974)
- Test: `internal/modules/extsync/closedat_integration_test.go`

**Interfaces:**
- Consumes: Task 3/4 (`SetEndTx`).
- Produces: Feld `{Key:"closed_at", Label:"Beendet am", Kind:"time"}` in `Fields(k)` aller fünf Arten; Lesesicht liefert `closed_at` = `resolved_at` (nur bei finalem Status) bzw. `ended_at`.

- [ ] **Step 1: Failing Tests**

```go
func TestClosedAtResolvesWithForeignDate(t *testing.T) // offenes Ticket mit reserviertem Teil; Beendet am = 2026-11-20 14:00 → status resolved, resolved_at = dieses Datum, resolution „Im Fremdsystem erledigt“, keine stock_movements außer 'unreserve', keine time_entries, Reservierung weg
func TestClosedAtNoRootCauseCheck(t *testing.T)        // Ticket mit requires_root_cause → trotzdem erledigt
func TestClosedAtChangedUpdatesTime(t *testing.T)      // Datum geändert → resolved_at neu, Status bleibt
func TestClosedAtClearedReopens(t *testing.T)          // Datum geleert → Status wie vor dem Abschluss (in_progress), Verlauf „im Fremdsystem wieder geöffnet“
func TestClosedAtClearedButStatusFinal(t *testing.T)   // Datum leer, zugeordneter Status „erledigt“ → bleibt erledigt
func TestClosedAtSetupAndDowntime(t *testing.T)        // Rüstzeit/Stillstand: Ende = Datum; geleert → Ende leer nur, wenn es aus dem Abgleich kam (written_values)
func TestClosedAtWinsOverStatusTime(t *testing.T)      // Status „erledigt“ und Beendet am → resolved_at = Beendet am
```

- [ ] **Step 2: Testlauf, schlägt fehl** – `go test ./internal/modules/extsync -run ClosedAt -count=1` → FAIL

- [ ] **Step 3: Umsetzen** – `applyTx` `case "closed_at"`: gesetzt und Vorgang offen → `archiveTx` mit `resolvedAt` = Datum (Lösung leer → „Im Fremdsystem erledigt“; keine Pflichtprüfung, kein `QuickResolve`; Reservierungen gibt Auslöser 091 frei); gesetzt und erledigt → nur `resolved_at`; geleert (vorher gesetzt) und kein finaler Status in den Werten → wieder öffnen nach Festlegung 9 (`UPDATE … SET status = $prev::<status_type>`; Auslöser 108 leert Archiv). Wenn `closed_at` den Abschluss setzt, entfällt `finishResolve`. Rüstzeit/Stillstand über `SetEndTx`.

- [ ] **Step 4: Tests grün** – `go test ./internal/modules/extsync -count=1` → PASS

- [ ] **Step 5: Commit** – `git commit -m "Abgleich 0.82.101: Beendet am aus dem Fremdsystem schließt und öffnet wieder"`

---

### Task 6: Umwandeln mit Weiterleitung (Migration 244)

**Files:**
- Create: `migrations/244_record_moved.up.sql`, `internal/core/recmove/recmove.go`, `internal/core/recmove/tables.go`, `internal/core/recmove/recmove_integration_test.go`, `internal/web/record_moved_test.go`
- Modify: `internal/core/synclink/synclink.go` (Statusumsetzung exportieren: `FaultToTicketStatus`, `TicketToFaultStatus`), `internal/web/handler.go` (`FaultDetail` ~2996, `TicketDetail` ~3156: vor dem Rücksprung `recmove.Resolve`), Rüstzeit-Detail (`/setup/{id}`), `internal/web/work_brief.go` und Detailwege `/work/{kind}/{id}`

**Interfaces:**
- Consumes: Task 3 (`ruesten.Store.CreateTx`, `SetKindTx`), Task 4 (`stillstand.Store.CreateTx`).
- Produces:
  - `type Request struct { FromKind, FromID, ToKind, ActorID string; Need map[string]string /* infrastructure_id, started_at, closed_at, setup_reason_id, downtime_reason_id für Ziele ohne Vorgangsfelder */ }`
  - `type Result struct { NewID string; Blocked string /* Grund, warum nicht umgewandelt */ }`
  - `func Convert(ctx context.Context, tx pgx.Tx, req Request) (Result, error)` – Aufrufer hält die Transaktion mit `sync_silent`/`sync_origin`.
  - `func Resolve(ctx context.Context, q interface{ QueryRow(context.Context, string, ...any) pgx.Row }, kind, id string) (newKind, newID string, ok bool, err error)` – folgt Ketten (höchstens 10 Schritte).
  - `func DetailURL(kind, id, infraID string) string` (`/tickets/…`, `/faults/…`, `/setup/…`, Stillstand → Anlagen-Historie).

- [ ] **Step 1: Migration 244**

```sql
CREATE TABLE IF NOT EXISTS record_moved (
  old_type text NOT NULL, old_id uuid NOT NULL,
  new_type text NOT NULL, new_id uuid NOT NULL,
  moved_at timestamptz NOT NULL DEFAULT now(), moved_by uuid REFERENCES users(id) ON DELETE SET NULL,
  PRIMARY KEY (old_type, old_id));
CREATE INDEX IF NOT EXISTS idx_record_moved_new ON record_moved (new_type, new_id);
```

- [ ] **Step 2: Failing Integrationstests**

```go
func TestConvertTicketToFaultMovesEverything(t *testing.T)
// Ticket mit Kommentar, Maßnahme, Anhang, Kategorie, Feldwert (Feldsatz für beide Module), Verlauf, Zeitbuchung (time_entries + work_sessions),
// reserviertem Teil (ticket_pending_parts reserved + stock_movements reserve), sync_links-, sync_comment_imports- und chat_message_links-Eintrag
// → neue Störung mit gleichem Titel/Beschreibung/Anlage/Zuständigkeit/Termin/Ersteller, Status in_progress;
// Kommentar in fault_comments (created_at gleich), Maßnahme in fault_actions, Reservierung in fault_pending_parts (Bestand unverändert),
// stock_movements.fault_id gesetzt, alle polymorphen Zeilen auf ('fault', neue ID), sync_links ref_type 'fault',
// sync_comment_imports.comment_id auf neue Kommentar-ID, record_moved-Zeile, altes Ticket weg, keine record_change_queue-Zeile
func TestConvertFaultToTicketStatusMap(t *testing.T) // detected→open, analyzing→in_progress, pending→pending, resolved→resolved; fault_analyses als Kommentar „Analyse aus der Störmeldung“
func TestConvertTicketToSetup(t *testing.T)          // Need mit Anlage/Beginn/Grund → setup_times-Zeile origin 'sync', Kommentare/Maßnahmen als Verlauf, Kategorien module 'setup'
func TestConvertBlockedWithBookedParts(t *testing.T) // Ticket→Rüstzeit mit stock_movements 'out' → Result.Blocked, nichts geändert
func TestConvertSetupToClean(t *testing.T)           // nur kind + Link
func TestResolveFollowsChain(t *testing.T)           // ticket A → fault B → ticket C: Resolve(ticket, A) = (ticket, C)
func TestMovedRecordRedirects(t *testing.T)          // GET /tickets/<alte ID> → 302 auf /faults/<neue ID>; unbekannte ID weiter auf /tickets; ohne Sicht auf den neuen → wie bisher
```

- [ ] **Step 3: Testlauf, schlägt fehl** – `go test ./internal/core/recmove ./internal/web -run 'Convert|Resolve|MovedRecord' -count=1` → FAIL

- [ ] **Step 4: Umsetzen**

`tables.go` hält die Liste der Bezüge: Fremdschlüssel (`ticket_comments`/`fault_comments`, `ticket_actions`/`fault_actions`, `ticket_pending_parts`/`fault_pending_parts`, `stock_movements.ticket_id`/`fault_id`, `fault_analyses`, `faults.linked_ticket_id`/`tickets.linked_fault_id`, `tasks.linked_fault_id`/`linked_ticket_id`, `setup_times.fault_id`, `downtimes.fault_id`) und polymorphe Spalten (`record_history`, `attachments`, `record_categories`, `record_field_sets`/`record_field_values` – nur gleiche Feldsätze, sonst Kommentar „Feldwerte aus <Art> …“ –, `time_entries`, `work_sessions`, `terminal_vorgang_people`, `push_alerts`, `global_dashboard_actions`, `record_external_parties`, `infrastructure_comments`, `chat_message_links`, `deck_sync_markers`, `microsoft_calendar_links`, `app_id_aliases`, `app_steps`, `deletion_requests`, `sync_links`). Ein Test prüft per `information_schema`, dass jede Spalte `fault_id`/`ticket_id` und jede Tabelle mit `ref_type`/`module`-Spalte in der Liste steht oder ausdrücklich ausgenommen ist. Reservierungen: neue Zeile einfügen, `stock_movements.reservation_id` umhängen, alte Zeile erst `reserved=false`, dann löschen (Muster `ConsumeReservations`). Ausstehende `record_change_queue`-Zeilen der alten ID löschen. Zum Schluss alte Zeile löschen und `record_moved` schreiben; Verlaufseintrag am neuen Datensatz `action 'moved'`: „Aus <Art> „<Titel>“ umgestellt“. Sperren nach Festlegung 8. Detailseiten fragen `recmove.Resolve` vor dem Rücksprung und leiten mit 302 weiter, wenn der Benutzer den neuen Datensatz sehen darf.

- [ ] **Step 5: Tests grün** – derselbe Befehl, dazu `go test ./internal/modules/faults ./internal/modules/tickets ./internal/core/synclink -count=1` → PASS

- [ ] **Step 6: Commit** – `git commit -m "Vorgänge 0.82.101: Umwandeln zwischen Arten mit Weiterleitung (Migration 244)"`

---

### Task 7: „Auf alle bisherigen Importe anwenden“ – Vorschau und Ausführung

**Files:**
- Create: `internal/modules/extsync/retro.go`, `retro_integration_test.go`, `internal/web/sync_retro.go`, `internal/web/sync_retro_test.go`, `web/templates/widgets/sync_retro.gohtml`
- Modify: `internal/modules/extsync/inbound.go` (Skip 1110-1118, Hinweis/Umwandeln 1081-1087, Zähler), `target.go` und neue Ziele (`IsSilent(ctx)` → `SET LOCAL pdh.sync_silent='1'`), `store.go` (Lauf-Art `umstellen`), `internal/web/handler.go` (Routen), `internal/web/perm_gate.go`, `sync_target.gohtml`, `sync_maps.gohtml` (Taste), `web/static/ui/pdh-sync-rules.js` (Fortschritt an `pdhStatusProgress`)

**Interfaces:**
- Consumes: Task 1–6 (`MatchTarget`, Ziele, `closed_at`, `recmove.Convert`).
- Produces:
  - `func WithSilent(ctx context.Context) context.Context`, `func IsSilent(ctx context.Context) bool`.
  - `type RetroSummary struct { To map[string]int /* neue Art → Anzahl */; Kept, Closed, Reopened, Reassigned, NotInSource int; Blocked []RetroBlocked }`, `type RetroBlocked struct { ForeignKey, Kind, Reason string }`; `Run.Retro *RetroSummary`.
  - `func (in *Inbound) Retro(ctx context.Context, p *Profile, maps []FieldMap, f Foreign, d Dialect, dry bool, progress func(done, total int)) (*Run, error)` – `dry` = Vorschau.
  - Web: `POST /sync/{id}/retro-preview-web` (`sync.run`), `POST /sync/{id}/retro-web` (`sync.run`), `GET /sync/{id}/retro-status` (`sync.view`, Fragment, `hx-trigger="every 2s"` solange läuft).

- [ ] **Step 1: Failing Tests**

```go
func TestRetroConvertsLinkedRows(t *testing.T)   // 3 Tickets verknüpft, Regel macht 2 zu Störungen → nach Retro 2 Störungen (recmove), Link ref_type fault, Status gleich
func TestRetroPreviewEqualsRun(t *testing.T)     // Vorschau-Zahlen (To, Kept, Closed, Blocked) == Ausführung bei unveränderter Quelle
func TestRetroIsSilent(t *testing.T)             // keine record_change_queue-Zeilen (auch kein 'comment'), keine sync_outbox-Zeilen
func TestRetroNotInSource(t *testing.T)          // Link, dessen Zeile die Quelle nicht mehr liefert → NotInSource=1, Datensatz unverändert
func TestRetroRereadsUnchangedRows(t *testing.T) // unveränderte seen_mark → trotzdem neu bewertet (Beendet am neu zugeordnet → Closed=1)
func TestRetroWritesRunProtocol(t *testing.T)    // sync_runs direction 'umstellen' mit Zählern
func TestSyncRetroNeedsRunPermission(t *testing.T) // ohne sync.run → 403
func TestSyncRetroRefusedOnMirror(t *testing.T)  // syncRunner == nil → Meldung Spiegel, kein Auftrag
func TestSyncRetroStatusFragment(t *testing.T)   // laufender Auftrag → Balken mit Prozent; fertig → Ergebnis
```
`TestSyncGateRules` um `retro-preview-web` und `retro-web` (`sync.run`) erweitern.

- [ ] **Step 2: Testlauf, schlägt fehl** – `go test ./internal/modules/extsync ./internal/web -run 'Retro' -count=1` → FAIL

- [ ] **Step 3: Umsetzen**

`Retro` nimmt die Profilsperre wie `Run` (Advisory-Lock), liest alle Seiten ab leerem Cursor im Zeitfenster, überspringt nie wegen `seen_mark`, wandelt bei anderer Art per `recmove.Convert` in einer Transaktion mit `sync_silent`/`sync_origin` um (Pflichtangaben aus den Zeilenwerten), wendet danach die Zeile mit `WithSilent(ctx)` an und zählt. Nicht besuchte Links des Profils → `NotInSource`. `dry` schreibt nichts und liefert dieselben Zähler aus demselben Code. Der Web-Auftrag läuft als Goroutine am aktiven Server (`h.syncRunner != nil`, nicht in Wartung), je Profil höchstens einer (`map[string]*syncRetroJob` unter Mutex: `Done, Total int; Result *extsync.Run; Err string; Started time.Time`). Vorschau-Karte: „X werden zu Störmeldungen, Y zu Rüstzeiten …, Z bleiben; W bekommen ein Beendigungsdatum; V bekommen eine neue Zuständigkeit“ mit aufklappbarer Liste der gesperrten Zeilen; Taste „Jetzt anwenden“ erst nach der Vorschau. Taste „Auf alle bisherigen Importe anwenden“ in den Reitern Ziel und Felder, nur mit `sync.run` sichtbar.

- [ ] **Step 4: Tests grün** – `go test ./internal/modules/extsync ./internal/web -run 'Retro|SyncGate|SyncPages' -count=1` → PASS

- [ ] **Step 5: Commit** – `git commit -m "Abgleich 0.82.101: rückwirkend anwenden mit Vorschau, still, mit Fortschritt"`

---

### Task 8: Zuständigkeit nach Kategorie (Migration 245)

**Files:**
- Create: `migrations/245_category_assignment.up.sql`, `internal/web/category_assign_test.go`, `internal/modules/extsync/assign_integration_test.go`
- Modify: `internal/web/categories.go` (`CategorySaveWeb` 200, `categoryView`), `web/templates/categories.gohtml` (Formular 56-61), `internal/modules/extsync/mapentries.go` (`MapEntry`, `MapTargets` → Struktur), `inbound.go` (`resolveRefs` 394-430, `processNew`), `target.go` (`Create`: Zuständigkeit vor dem INSERT), `internal/modules/faults/model.go` (`CreateFaultInput.AssignedGroupID`), `faults/repository.go` (`insertFault` 34-46 schreibt `assigned_group_id`), `internal/web/sync_mapentries.go` und `sync_maps.gohtml` (Zusatzspalten nur bei Kategorie), `template_payload.go` (`TemplateMapEntry` um die drei IDs)

**Interfaces:**
- Produces:
  - Spalten `categories.assign_group_id`, `assign_user_id`, `responsible_user_id` und dieselben an `sync_map_entries` (`uuid REFERENCES user_groups(id)` bzw. `users(id)` `ON DELETE SET NULL`).
  - `type MapTarget struct { ID string; GroupID, UserID, ResponsibleID *string }`; `MapTargets` liefert `map[string]map[string]MapTarget`.
  - `func (h *Handler) assignOptions(r *http.Request) (users []UserOption, groups []groupView)` – nur Personen/Gruppen aus Abteilungen, in denen der Benutzer `tickets.edit` oder `faults.edit` hat (`hasPermIn`, Muster `syncMapAssets`); mit Recht überall alle.
  - SQL-Funktion `pdh_category_assign()` + Auslöser `trg_record_categories_assign AFTER INSERT ON record_categories`.

- [ ] **Step 1: Migration 245** – Spalten wie oben; Funktion: für `NEW.module IN ('ticket','fault')` die Kategorie lesen; `UPDATE <tickets|faults> SET assigned_group_id = COALESCE(assigned_group_id, c.assign_group_id), assigned_to = COALESCE(assigned_to, c.assign_user_id), responsible_to = COALESCE(responsible_to, c.responsible_user_id) WHERE id = NEW.record_id` nur wenn dadurch mindestens ein Feld gefüllt wird; dann `record_history`-Zeile (`action 'assign'`, Meldung „Zuständigkeit aus Kategorie „<Name>““, `created_by = NEW.created_by`).

- [ ] **Step 2: Failing Tests**

```go
func TestCategoryAssignFillsEmpty(t *testing.T)      // Kategorie mit Gruppe G und Person P; Ticket ohne Zuständigkeit bekommt Kategorie → assigned_group_id=G, assigned_to=P, Verlauf
func TestCategoryAssignNeverOverwrites(t *testing.T) // Ticket mit assigned_to=X → bleibt X, Gruppe wird gesetzt
func TestCategoryAssignSilentInSync(t *testing.T)    // mit sync_silent keine record_change_queue-Zeile
func TestSyncAssignOrder(t *testing.T)               // Zuordnungsliste Kategorie mit Person Q, Kategorie mit Person P → Q; ohne Listen-Person → P; ohne beides → Anlagenverantwortlicher bleibt (responsible_to)
func TestFaultCreateWritesGroup(t *testing.T)        // CreateFaultInput.AssignedGroupID landet in faults.assigned_group_id
func TestCategoryFormOptionsByDept(t *testing.T)     // tickets.edit nur in Abteilung A → nur Personen/Gruppen aus A; Speichern mit fremder Gruppe → 403
func TestRetroReassigns(t *testing.T)                // verknüpftes Ticket ohne Zuständigkeit, Kategorie bekommt nachträglich Gruppe G → Retro setzt G still, RetroSummary.Reassigned=1; Vorschau zählt gleich; Ticket mit Zuständigkeit bleibt
```

- [ ] **Step 3: Testlauf, schlägt fehl** – `go test ./internal/web ./internal/modules/extsync ./internal/modules/faults -run 'CategoryAssign|SyncAssign|FaultCreateWritesGroup|CategoryForm|RetroReassigns' -count=1` → FAIL

- [ ] **Step 4: Umsetzen** – Im Abgleich setzt `Create` die Felder vor dem INSERT (`AssignedTo`, `AssignedGroupID`, `ResponsibleTo` der Create-Eingaben, nur wenn leer): Eintrag der Zuordnungsliste vor den Feldern der Kategorie; der Auslöser findet die Felder dann gefüllt und ändert nichts. Der Broker greift weiter nur ohne Zuweisung. Formular der Kategorie: drei Auswahlen (leer = keine). Zuordnungsliste „Kategorie“: drei Zusatzspalten je Zeile. `Retro` (Task 7) füllt bei bestehenden Ticket/Störungs-Links dieselben leeren Felder in derselben Reihenfolge (still) und zählt `Reassigned`; die Vorschau zählt mit demselben Code.

- [ ] **Step 5: Tests grün** – derselbe Befehl, dazu `go test ./internal/web -run 'TestBackupCleanupCategoryPagesRender|TestCategoryListFilter|TestSyncMaps' -count=1` → PASS

- [ ] **Step 6: Commit** – `git commit -m "Kategorien 0.82.101: Zuständigkeit an Kategorie und Zuordnungsliste (Migration 245)"`

---

### Task 9: Kommentare als Kommentar, Maßnahme oder Ursache (Migration 246)

**Files:**
- Create: `migrations/246_sync_comment_rules.up.sql`, `internal/modules/extsync/comment_rules.go`, `comment_rules_test.go`, `comment_rules_integration_test.go`, `web/templates/widgets/sync_comments.gohtml`, `internal/web/sync_comments_test.go`
- Modify: `internal/modules/extsync/model.go` (`Profile.CommentRules`), `store.go`, `comments_in.go` (`ImportedComment.Row map[string]any`), `dialect.go` + `dialect_mssql.go` (`SelectComments` mit Zusatzspalten, 850-898) + übrige Dialekte, `comments_run.go` (ab 134), `comments_store.go`, `target.go` (`AddImportedComment` → `AddImported`), `target_setup.go`, `target_downtime.go`, `internal/web/sync_pages.go` (`syncTabs` + `comments`), `sync_actions.go` (Kommentartabelle aus `SyncMapsWeb` 380 in neue `SyncCommentsWeb`), `perm_gate.go` (`comments-web` → `sync.edit`), `deploy/lab/mssql/seed.sql` (`dbo.MeldungKommentare` um Spalte `Art`), `internal/core/recmove/tables.go` (`sync_comment_imports.target` zieht mit)

**Interfaces:**
- Produces:
  - `type CommentRule struct { Target string \`json:"target"\` /* comment|action|cause */; Rule RowRule \`json:"rule"\` }`; `Profile.CommentRules []CommentRule`; `func MatchComment(rules []CommentRule, row map[string]any) string` (Vorgabe `comment`).
  - Im `Target`-Interface ersetzt `AddImported(ctx context.Context, id string, c ImportedComment, target, systemUser string) (entryID string, err error)` das bisherige `AddImportedComment`; neu `UpdateImported(ctx context.Context, id, entryID string, c ImportedComment, target, systemUser string) error` und `MoveImported(ctx context.Context, id, entryID, fromTarget, toTarget string, c ImportedComment, systemUser string) (newEntryID string, err error)`.
  - Migration 246:
```sql
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS comment_rules jsonb;
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS target text NOT NULL DEFAULT 'comment'
  CHECK (target IN ('comment','action','cause'));
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS text_hash text NOT NULL DEFAULT '';
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS body text NOT NULL DEFAULT '';
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS author text NOT NULL DEFAULT '';
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS commented_at timestamptz;
-- pdh_queue_ticket_comment() neu wie in 072, zusätzlich am Anfang:
--   IF current_setting('pdh.sync_silent', true) = '1' THEN RETURN NULL; END IF;
```

- [ ] **Step 1: Failing Tests**

```go
func TestMatchCommentRules(t *testing.T)           // Art=M → action, Art=U → cause, sonst comment
func TestImportCommentAsAction(t *testing.T)       // Art=M, Verfasser = bekannter Benutzer → fault_actions mit created_by = dieser Benutzer, created_at = Fremdzeit; unbekannter Verfasser → Systembenutzer, Text „Name: …“
func TestImportCommentAsCause(t *testing.T)        // zwei Ursache-Zeilen + von Hand „Lager defekt“ → root_cause = "Lager defekt\n\n— Aus dem Fremdsystem —\n<Verf.>, 20.11.2026 08:00: …\n…" zeitlich sortiert
func TestImportCommentOnceAllTargets(t *testing.T) // zweiter Lauf legt nichts doppelt an
func TestImportCommentTextChanged(t *testing.T)    // Text geändert (echter Schlüssel) → Eintrag geändert, Verlauf „Kommentar im Fremdsystem geändert“
func TestRetroMovesCommentTarget(t *testing.T)     // Regel ändert Ziel einer übernommenen Zeile → Retro verschiebt Kommentar → Maßnahme
func TestCommentForSetupIsHistory(t *testing.T)    // Rüstzeit: alles als Verlaufseintrag
func TestTicketCommentSilent(t *testing.T)         // ticket_comments-INSERT mit sync_silent → keine record_change_queue-Zeile
func TestSyncCommentsTab(t *testing.T)             // Reiter „Kommentare“ mit Tabelle, Spalten, Regel-Liste; Speichern über comments-web
```
`TestSyncGateRules` um `comments-web` (`sync.edit`) erweitern.

- [ ] **Step 2: Testlauf, schlägt fehl** – `go test ./internal/modules/extsync ./internal/web -run 'Comment' -count=1` → FAIL

- [ ] **Step 3: Umsetzen** – `SelectComments` liest zusätzlich die Spalten aus `CommentRules` (nur Spalten der Kommentartabelle; beim Speichern geprüft wie `CheckRowTarget`, ohne Nachschlage-Spalten). Maßnahme ohne Spiegel in verknüpfte Vorgänge (Direktweg, mit `created_at` = Fremdzeit). Ursache nach Festlegung 11. Retro (Task 7) ruft für bereits übernommene Kommentare `MoveImported`, wenn `MatchComment` ein anderes Ziel ergibt.

- [ ] **Step 4: Labor-Seed erweitern und Lab-Test** – `dbo.MeldungKommentare` um `Art nvarchar(1) NULL` (Werte `M`, `U`, NULL); `TestCommentRulesLab` gegen den Labor-SQL-Server (überspringt ohne `PDH_TEST_MSSQL_DSN`).

- [ ] **Step 5: Tests grün** – `go test ./internal/modules/extsync ./internal/web -run 'Comment|SyncGate' -count=1` (mit beiden DSN) → PASS

- [ ] **Step 6: Commit** – `git commit -m "Abgleich 0.82.101: Kommentare per Regel als Kommentar, Maßnahme oder Ursache (Migration 246)"`

---

### Task 10: Handbuch, Änderungsprotokoll, Übersetzungen, Version

**Files:**
- Modify: `VERSION` (`0.82.101`), `CHANGELOG.md`, `web/templates/help.gohtml` (Kapitel Abgleich: „So geht's“ für Regel-Liste, Rückwirkend anwenden, Beendet am, Kommentare; Kapitel Kategorien: Zuständigkeit; Kapitel Rüstzeiten: Ordnung & Sauberkeit), `web/templates/widgets/help_figures.gohtml` (Skizze Reiter Ziel mit Regel-Liste), vier Sprachkataloge, `AGENTS.md` Punkt 46, `docs/superpowers/notes/2026-11-30-checkliste-offene-punkte.md` (Abschnitt G)
- Test: vorhandene `TestHelp*`, `TestChangelogMatchesVersion`, `TestHelpChaptersMatch`

- [ ] **Step 1:** CHANGELOG `## [0.82.101] – 2026-12-02` mit `### Neu` (Regel-Liste mit fünf Zielarten; Ordnung & Sauberkeit; Beendet am; rückwirkend anwenden mit Umwandeln; Zuständigkeit an Kategorien; Kommentare als Maßnahme/Ursache), `### Geändert` (Ziel je Zeile auch mit bestehenden Verknüpfungen änderbar; alte Adressen umgestellter Vorgänge leiten weiter), `### Behoben` (Verlaufseinträge und Hinausschreiben bei Ziel je Zeile nutzen die Art des Vorgangs) – je ein Satz.
- [ ] **Step 2:** Handbuch und Skizze; Texte in allen vier Katalogen.
- [ ] **Step 3:** `go test ./internal/web -run 'TestHelp|TestChangelog|TestColorLiteralsRatchet|TestUIFilesNoTemplateSyntax' -count=1` → PASS
- [ ] **Step 4: Commit** – `git commit -m "Abgleich 0.82.101: Handbuch, Änderungsprotokoll, Übersetzungen"`

---

### Abschluss (nach Task 10, durch den Steuernden)

- `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...`, `go test -tags integration ./internal/web ./pkg/database -timeout 50m` – nur bekannte rote Tests.
- Browserprüfung lokal (Prüfdatenbank, Abgleich-Profil gegen den Labor-SQL-Server): Reiter Ziel, Vorschau, Rückwirkend anwenden mit Fortschritt, Reiter Kommentare, Kategorien-Formular, Rüstzeiten mit Umschalter; Fiori/Fluent, hell/dunkel, 390/1366 px.
- Schlussprüfung Claude + Codex, danach Merge mit Dauerfreigabe und Testverbund.
