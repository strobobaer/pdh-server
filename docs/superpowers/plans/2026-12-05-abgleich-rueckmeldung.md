# Abgleich: Beenden und Maßnahmen zurückmelden (0.82.107) – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Erledigt jemand im PDH einen Vorgang aus dem Fremdsystem, steht er auch dort als erledigt – mit Name, Zeitpunkt und Lösung; Maßnahmen gehen als Kommentar hinaus.

**Architecture:** Auslöser in der Datenbank stellen „Beendet“, „Wieder geöffnet“ und neue Maßnahmen in die vorhandene Warteliste `sync_outbox` (neue Arten `close`, `reopen`). Der vorhandene Ausgang (`outbound.go`) verarbeitet sie in einer neuen Datei mit dem **aktuellen** Stand des Vorgangs, liest die Fremdzeile vorher, schreibt nur über `Dialect.UpdateRow` und `InsertChild` und merkt sich an der Verknüpfung (`close_state`), was das PDH selbst geschrieben hat. Der hereinkommende Lauf lässt Status und „Beendet am“ in Ruhe, solange eine Rückmeldung wartet.

**Tech Stack:** Go, PostgreSQL (pgx, plpgsql-Auslöser), SQL Server als Fremdsystem, html/template, Labor-Datenbanken in Docker.

**Spec:** `docs/superpowers/specs/2026-12-04-abgleich-rueckmeldung-design.md`, **Teil A**. „Entwurf A4“ meint dort Punkt 4. Teil B ist ein eigenes Paket (0.82.108).

## Global Constraints

- Version **0.82.107**, Migration **253** (`253_sync_feedback.up.sql`, Prüfsumme mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`); kein neues Recht, Einrichten mit `sync.edit` am Profil. Hat `main` beim Bau schon 253 oder 0.82.107: nächste freie Nummer.
- **Ohne gespeicherten Schritt „Rückmeldung“ ändert sich nichts**: kein neuer Eintrag in der Warteliste, kein neuer Befehl, gleicher `ProfileFingerprint`.
- Ins Fremdsystem schreibt nur `Dialect.UpdateRow` (eine Zeile über den Schlüssel der Verknüpfung) und `Dialect.InsertChild` (Kommentartabelle). Nie löschen, nie in die Meldungstabelle einfügen.
- Nie hinaus: was der Abgleich selbst setzt (auch über `finishResolve`/`QuickResolve` – dieser Weg läuft **ohne** `pdh.sync_origin`, erkennbar am Systembenutzer), „Auf alle bisherigen Importe anwenden“, der Nachtlauf ins Archiv, alles vor dem Einschalten Erledigte.
- Ein Auslöser bricht nie das Speichern eines Vorgangs ab (Prüfung „verknüpft und eingeschaltet“ als eine Indexabfrage vor dem Block mit `EXCEPTION WHEN OTHERS`, wie Migration 158).
- Kommentare höchstens einmal (`OutboxBeginSend`), Änderungen wiederholbar; Hängendes wird nach fünf Fehlversuchen einmal am Vorgang gemeldet (`ReportStuck`).
- Texte wörtlich: „Rückmeldung“ · „Beenden zurückmelden“ · „Maßnahmen als Kommentar übertragen“ · „Nur wenn …“ · „Im PDH erledigt“ (Lösung ohne Text) · „PDH“ (Person nicht bekannt).
- Arten: `ticket`, `fault`, `setup`, `clean`, `downtime` (`linkRefType`). Aufgaben und Wartung werden nicht abgeglichen.
- Oberfläche: Farben, Abstände, Ecken nur aus `tokens.css`; neue Texte in `web/i18n/{en,ro,tr,mk}.json`; Handbuch und `CHANGELOG.md` im selben Paket.
- Tests in Git Bash mit eigener Labor-Datenbank (`PDH_TEST_DSN`) und Labor-SQL-Server (`PDH_TEST_MSSQL_DSN`). Nie gegen 10.10.0.202.

## Review Focus

1. **Verbindung bricht nach dem Schreiben ab:** Der nächste Versuch sieht „Erledigt“ schon gesetzt. Er muss das als eigene Meldung erkennen und den Lösungskommentar trotzdem genau einmal schicken – Test in Aufgabe 3.
2. **Kurz hintereinander beendet, geöffnet, wieder beendet**, bevor etwas hinausging: Am Ende stimmt das Fremdsystem mit dem PDH überein, mit einem Lösungskommentar – Test in Aufgabe 3.
3. **Lauf holt die Zeile, bevor die Rückmeldung draußen ist** (oder „Schreiben erlaubt“ ist gerade aus): Der Vorgang bleibt im PDH erledigt – Test in Aufgabe 4.
4. **Maßnahme und Lösung haben denselben Text** (Normalfall im Fertigstellen-Assistenten): im Fremdsystem ein Kommentar, nicht zwei – Test in Aufgabe 3.
5. **Profil mit schon zugeordneter Spalte** (`FaultEnd` → „Beendet am“ herein, `Resolved` → Status herein): kein Pendeln zwischen beiden Systemen über mehrere Läufe – Test in Aufgabe 4.

## Dateien

| Datei | Aufgabe |
|---|---|
| `migrations/253_sync_feedback.up.sql` | Spalten, erweiterte Prüfung, Auslöser |
| `internal/modules/extsync/feedback.go` (neu) | Typen, Prüfung, Berechnung der Werte (rein, ohne Datenbank) |
| `internal/modules/extsync/feedback_out.go` (neu) | Verarbeitung von `close` und `reopen` im Ausgang |
| `internal/modules/extsync/feedback_store.go` (neu) | Lesen von Person, Lösungstext, Zeitpunkt; `close_state`; offene Rückmeldungen |
| `internal/web/sync_feedback.go`, `web/templates/widgets/sync_feedback.gohtml` (neu) | Schritt „Rückmeldung“ |

---

### Task 1: Angaben am Profil und Migration

**Files:**
- Create: `migrations/253_sync_feedback.up.sql`, `internal/modules/extsync/feedback.go`
- Modify: `internal/modules/extsync/model.go` (Profile, `CommentTable`, `Link`, Konstanten), `store.go` (`profileCols`, `SaveProfile`, Lesen der Verknüpfung), `profile_write.go` (`ProfileFingerprint`, `WriteProfile`), `setup.go` (`CheckCommentTable`), `migrations/checksums.txt`
- Test: `internal/modules/extsync/feedback_test.go`, `internal/modules/extsync/feedback_trigger_integration_test.go`

**Interfaces – Produces:**
```go
const ( KindClose = "close"; KindReopen = "reopen" )

type Feedback struct {
	Close      bool    `json:"close"`                 // Beenden zurückmelden
	DoneColumn string  `json:"done_column,omitempty"` // leer = nicht schreiben
	DoneValue  string  `json:"done_value,omitempty"`  // Wert für erledigt
	OpenValue  string  `json:"open_value,omitempty"`  // Wert für offen
	EndColumn  string  `json:"end_column,omitempty"`  // Beendet am
	ByColumn   string  `json:"by_column,omitempty"`   // Beendet von
	Only       RowRule `json:"only"`                  // Nur wenn … (leer = immer)
	Actions    bool    `json:"actions"`               // Maßnahmen als Kommentar
}
// Profile.Feedback *Feedback (nil = Schritt nie gespeichert), Profile.FeedbackFrom *time.Time
// CommentTable.ResolvingColumn string (json wie die übrigen Felder, omitempty)
// Link.CloseState *CloseState

type CloseState struct {                       // sync_links.close_state, nil = nie zurückgemeldet
	Phase   string            `json:"phase"`    // "sending" (vor dem Befehl) | "written"
	Values  map[string]string `json:"values"`   // Fremdspalte → geschriebener Wert in Textform
	EndOwn  bool              `json:"end_own"`  // „Beendet am“ hat das PDH geschrieben
	ItemID  int64             `json:"item_id"`
}
func (f *Feedback) Active() bool                                  // Close || Actions
func (f *Feedback) Columns() []string                             // Done, End, By und Spalten aus Only, ohne doppelte
func CheckFeedback(t *TableInfo, p *Profile, maps []FieldMap, allowWrite bool) []RunError
```

- [ ] **Step 1: Tests für `CheckFeedback` schreiben** (`TestCheckFeedback`, Tabellentest). Fehlertexte: „Rückmeldung: Schreiben ist an der Verbindung nicht erlaubt“; „Rückmeldung: Spalte ‚X‘ gibt es in ‚S.T‘ nicht“; „Rückmeldung: wähle mindestens eine Spalte für Erledigt, Beendet am oder Beendet von“ (nur bei `Close`); „Rückmeldung: Wert für erledigt fehlt“; „Rückmeldung: Wert für erledigt und Wert für offen sind gleich“; „Rückmeldung: Spalte ‚X‘ ist doppelt gewählt“; „Rückmeldung: Spalte ‚X‘ ist Schlüssel, berechnet oder Identität“; „Rückmeldung: Spalte ‚X‘ geht schon über die Zuordnungen hinaus“ (Zuordnung `hinaus`/`beides` auf dieselbe Spalte; `herein` ist erlaubt); „Rückmeldung: ‚Beendet am‘ braucht eine Datums- oder Zeitspalte“; „Rückmeldung: Maßnahmen brauchen eine Kommentartabelle“. Eine Ja/Nein-Spalte nimmt nur `1`/`0`/`true`/`false`. `nil` → keine Fehler. `CheckCommentTable`: `ResolvingColumn` muss es geben und eine Ja/Nein- oder Zahlenspalte sein.
- [ ] **Step 2: Test Fingerabdruck** (`TestFeedbackFingerprint`): Profil ohne `Feedback` und ohne `ResolvingColumn` hat denselben Wert wie vorher (fester Sollwert aus dem Stand vor der Änderung); jede Änderung an `Feedback` ändert ihn; `FeedbackFrom` geht nicht ein.
- [ ] **Step 3: Test Auslöser** (`TestFeedbackTriggers`, Integration): je Art verknüpfter Datensatz, Profil mit/ohne `feedback_from`.
  - offen → erledigt: genau ein `close`; erledigt → offen: genau ein `reopen`; resolved → closed und geänderter Endzeitpunkt: nichts.
  - ohne `feedback_from`, ohne Verknüpfung, mit `pdh.sync_origin = '1'`, beim Setzen von `archived_at`: nichts.
  - Rüstzeit `running` → `fault` (Überwachung): nichts.
  - `ticket_actions`/`fault_actions` INSERT: `comment` mit `{"text","user_id","created_at","action":true}` nur mit `feedback->>'actions' = 'true'`; mit `pdh.sync_origin` nichts.
  - Fehler im Auslöser (Prüfung `sync_outbox_kind_check` im Test kurz verengt): Der Vorgang wird trotzdem gespeichert.
- [ ] **Step 4: Lauf – alle drei schlagen fehl** (`go test ./internal/modules/extsync -run 'Feedback'`, dazu `-tags integration`).
- [ ] **Step 5: Migration 253 schreiben:**
  - `sync_profiles`: `feedback jsonb`, `feedback_from timestamptz`; `sync_links`: `close_state jsonb`; `sync_outbox_kind_check` neu mit `('update','comment','close','reopen')`.
  - `pdh_sync_feedback_state()` AFTER UPDATE auf `tickets`, `faults`, `setup_times`, `downtimes` (Argument: Art). Übergang erkennt sie an `closed_seen_at IS NULL` alt gegen neu (Migration 251 führt die Spalte im BEFORE-Auslöser). `WHEN ((OLD.closed_seen_at IS NULL) <> (NEW.closed_seen_at IS NULL))` am Auslöser, damit normale Änderungen nichts kosten. Bei `setup_times` gilt `ref_type = NEW.kind` (`setup` oder `clean`), Status `fault` wird übergangen.
  - Eintrag: `kind`, `payload = {"closed_seen_at": …}`, `next_try_at = now() + interval '5 seconds'` (der Verlaufseintrag mit der Person entsteht teils erst nach dem Update).
  - `pdh_sync_feedback_action()` AFTER INSERT auf `ticket_actions`, `fault_actions`.
- [ ] **Step 6: Go-Teil schreiben** (Typen, `CheckFeedback`, Lesen/Schreiben). `WriteProfile`/`SaveProfile` setzen `feedback_from = now()`, wenn `Active()` von falsch auf wahr wechselt, und `NULL`, wenn es auf falsch wechselt; sonst unverändert. Wird `Close` später zugeschaltet, während `Actions` schon an war, entstehen `close`-Einträge aus der Zeit davor nicht nachträglich: Der Auslöser prüft zusätzlich `feedback->>'close' = 'true'`. Wie bei jeder Änderung am Profil wird es wieder Entwurf.
- [ ] **Step 7: Tests grün, `TestMigrationsFrozen` grün, Commit** „Abgleich: Angaben für die Rückmeldung, Auslöser für Beenden und Maßnahmen“.

---

### Task 2: Werte und Vorbedingungen (rein, ohne Datenbank)

**Files:**
- Modify: `internal/modules/extsync/feedback.go`
- Test: `internal/modules/extsync/feedback_test.go`

**Interfaces:**
- Consumes: `Feedback`, `CloseState` (Aufgabe 1), `RowRule.Match`, `foreignTime`, `truncateFor`, `Dialect`.
- Produces:
```go
type FeedbackActor struct{ UserID, Name string } // Name leer → „PDH“
type FeedbackRecord struct {
	Closed     bool
	ClosedAt   time.Time // resolved_at bzw. ended_at
	Resolution string    // Ticket/Störung: resolution, Rüstzeit/Stillstand: note
	Actor      FeedbackActor
	System     bool      // vom Systembenutzer des Abgleichs oder automatisch beendet
}
type ClosePlan struct {
	Skip   string         // Grund, wenn nichts zu schreiben ist: "condition" | "already" | ""
	Own    bool           // Fremdzeile trägt schon unsere Werte aus Phase "sending"
	Set    map[string]any // für Dialect.UpdateRow
	Text   map[string]string // dieselben Werte in Textform für close_state
	EndOwn bool
}
func PlanClose(f *Feedback, t *TableInfo, d Dialect, row map[string]any, rec FeedbackRecord, st *CloseState, loc *time.Location) (ClosePlan, error)
func PlanReopen(f *Feedback, t *TableInfo, d Dialect, row map[string]any, st *CloseState) (set map[string]any, err error)
func foldsInto(action, resolution string) bool // Maßnahme steckt schon im Lösungstext
```

- [ ] **Step 1: Tests schreiben** (Tabellentests gegen den echten MSSQL-Dialekt ohne Verbindung):
  - `TestPlanClose`: Bedingung `NeedsResolvement` falsch → `Skip "condition"`. „Erledigt“ dort schon gesetzt und `st == nil` → `"already"`. Dasselbe mit `st.Phase == "sending"` und gleichen Werten → `Own == true`, `Set` leer. Ende dort schon gesetzt → bleibt, `EndOwn false`. Ende leer → Zeit am Ort des Profils, `EndOwn true`. Verfasser länger als die Spalte → gekürzt. Name leer → „PDH“. Keine Spalte „Erledigt“ gewählt: „schon beendet“ heißt dann „Beendet am“ ist gesetzt, ohne diese Spalte „Beendet von“ ist nicht leer.
  - `TestPlanReopen`: `st == nil` → nichts (das PDH hat nie beendet). Sonst „Erledigt“ auf `OpenValue`, „Beendet von“ auf NULL (Spalte ohne NULL: leerer Text), „Beendet am“ NULL nur bei `EndOwn`. Steht in einer Spalte inzwischen etwas anderes als unser Wert, bleibt die ganze Zeile unberührt (dort hat jemand weitergearbeitet).
  - `TestFoldsInto`: Leerraum und Zeilenumbrüche egal; gleich oder Lösung beginnt mit der Maßnahme → wahr; leer → falsch.
- [ ] **Step 2: Lauf – schlägt fehl.**
- [ ] **Step 3: Umsetzen.** Vergleich „unser Wert“ nach der Textform, in der die Spalte den Wert zurückgibt (Ja/Nein als `1`/`0`, Zeit auf die Genauigkeit der Spalte gerundet – dieselbe Rundung, die `outbound.go` für Zeitwerte schon nutzt).
- [ ] **Step 4: Tests grün, Commit** „Abgleich: Werte für Beenden und Wiederöffnen“.

---

### Task 3: Hinausschreiben

**Files:**
- Create: `internal/modules/extsync/feedback_out.go`, `internal/modules/extsync/feedback_store.go`
- Modify: `internal/modules/extsync/outbound.go` (`Process`, `comment`, `commentValues`, Regelkommentar am Dateianfang), `deploy/lab/mssql/seed.sql` (Tabelle `dbo.MeldungenRueck` mit `Resolved bit`, `NeedsResolvement bit`, `ResolvedBy nvarchar(20)`, `FaultEnd datetime2(0) NULL` und Kommentartabelle mit `IsResolvingComment bit NOT NULL`, Rechte für `pdh_sync` nur SELECT/UPDATE bzw. SELECT/INSERT)
- Test: `internal/modules/extsync/feedback_out_integration_test.go`

**Interfaces:**
- Consumes: Aufgaben 1 und 2; `Outbound.rowGone/note/badItem`, `Store.OutboxBeginSend`, `UpdateLinkWritten`.
- Produces:
```go
func (o *Outbound) feedbackClose(ctx context.Context, item OutboxItem, link *Link, p *Profile, f Foreign, d Dialect, kv []string, allowWrite bool) (OutResult, error)
func (o *Outbound) feedbackReopen(/* gleich */) (OutResult, error)
func (s *Store) FeedbackRecord(ctx context.Context, refType, id, systemUser string) (FeedbackRecord, error)
func (s *Store) BeginClose(ctx context.Context, linkID string, st CloseState) error // Phase "sending"
// FinishClose: eine Transaktion – Phase "written", written_values (closed_at/status, soweit zugeordnet)
// und, wenn comment != nil, der Lösungskommentar in der Warteliste. Wiederholung mit gleicher item_id
// und Phase "written" tut nichts (kein zweiter Kommentar).
func (s *Store) FinishClose(ctx context.Context, linkID string, st CloseState, written map[string]string, comment *CommentPayload) error
func (s *Store) ClearClose(ctx context.Context, linkID string) error
func (s *Store) HasOpenFeedback(ctx context.Context, linkIDs []string) (map[string]bool, error) // offene close/reopen
// commentPayload → exportiert CommentPayload{Text, UserID, CreatedAt *string; Action, Resolving, Folded bool}
```

**Ablauf `close`:** Schritt aus oder `Close` falsch → erledigt ohne Befehl. Vorgang inzwischen wieder offen → erledigt. `rec.System` → erledigt. „Schreiben erlaubt“ aus → `ErrWriteNotAllowed` (wartet). Fremdzeile mit `Columns()` über `SelectOne` lesen, fehlt sie → `rowGone`. `PlanClose`. Zu schreiben: `BeginClose` → `UpdateRow` (genau eine Zeile) → `FinishClose` mit Lösungskommentar (nur mit Kommentartabelle). `Own` → gleich `FinishClose`. `Skip` → kein Lösungskommentar; gibt es einen zurückgehaltenen Maßnahme-Kommentar (`folded`) zu diesem Abschluss, geht er jetzt als gewöhnlicher Kommentar hinaus.

**Ablauf `reopen`:** Vorgang inzwischen wieder erledigt → erledigt ohne Befehl (der spätere `close` stellt den Stand her). Sonst `PlanReopen` → `UpdateRow` → `ClearClose`.

**Person:** Ticket/Störung jüngster Eintrag in `record_history` mit `field_name = 'status'` und neuem Wert `resolved`/`closed` ab `closed_seen_at` minus 10 s; Rüstzeit, Ordnung & Sauberkeit `updated_by`, Stillstand `ended_by`, sonst `operator_name`/`actor_name`. Ist es der Systembenutzer des Abgleichs → `System`. Status `fault` der Rüstzeit → `System`.

**Maßnahmen:** `comment` mit `action` und `foldsInto(text, rec.Resolution)` bei erledigtem Vorgang und offenem `close` derselben Verknüpfung → `folded`, erledigt ohne Senden. `Actions` inzwischen aus → erledigt. `ResolvingColumn` gesetzt: bei `Resolving` „ja“, sonst „nein“ in jeder Kommentarzeile. Der Auslöser für Maßnahmen setzt dieselbe Wartezeit von 5 Sekunden, damit der Abschluss aus demselben Assistenten schon in der Warteliste steht.

- [ ] **Step 1: Tests schreiben** (Labor-PostgreSQL und Labor-SQL-Server; Fälle mit Abbruch über `Outbound.hook`):
  - `TestFeedbackCloseLab`: für alle fünf Arten: `Resolved = 1`, `ResolvedBy` = Name, `FaultEnd` gesetzt, ein Kommentar mit `IsResolvingComment = 1` und dem Lösungstext bzw. „Im PDH erledigt“; nur diese Zeile geändert (Prüfsumme der übrigen Zeilen).
  - `TestFeedbackCloseGuards`: `NeedsResolvement = 0`; dort schon beendet; Zeile verschwunden; „Schreiben erlaubt“ aus (wartet, geht nach dem Einschalten hinaus); `finishResolve` des Abgleichs; Rüstzeit durch Überwachung auf `fault`.
  - `TestFeedbackCrashAfterWrite` (Review Focus 1): Abbruch nach `UpdateRow`, vor `FinishClose`; zweiter Versuch → genau ein Lösungskommentar, Phase `written`.
  - `TestFeedbackCloseReopenClose` (Review Focus 2): drei Übergänge vor dem ersten Versuch; danach dieselbe Folge mit Versand dazwischen. Ende: Fremdzeile erledigt; im ersten Fall ein Lösungskommentar, im zweiten zwei.
  - `TestFeedbackReopenLab`: „Erledigt“ zurück, „Beendet von“ leer, „Beendet am“ leer nur bei `EndOwn`; im Fremdsystem inzwischen geändert → unberührt.
  - `TestFeedbackActions` (Review Focus 4): Assistent-Abschluss mit gleicher Maßnahme und Lösung → ein Kommentar; andere Maßnahme → zwei, der erste mit „nein“; Maßnahme gleich Lösung, aber Bedingung nicht erfüllt → ein gewöhnlicher Kommentar.
- [ ] **Step 2: Lauf – schlägt fehl** (`go test -tags integration ./internal/modules/extsync -run 'TestFeedback'`).
- [ ] **Step 3: Umsetzen.** In `Process` gilt die Sperre `outboundKind` nur noch für `KindUpdate`. Kommentare (auch Maßnahmen und Lösungskommentare) aller fünf Arten gehen durch.
- [ ] **Step 4: Tests grün, dazu alle vorhandenen Ausgangstests (`-run 'Outbound|Comment|Probe'`), Commit** „Abgleich: Beenden, Wiederöffnen und Maßnahmen ins Fremdsystem schreiben“.

---

### Task 4: Kein Echo beim Hereinholen

**Files:**
- Modify: `internal/modules/extsync/inbound.go` (Seite lesen, `planApply`), `comments_run.go`/`comments_store.go` (`SentCommentTexts` kennt Lösungskommentare; zurückgehaltene zählen nicht)
- Test: `internal/modules/extsync/feedback_echo_integration_test.go`

**Interfaces:**
- Consumes: `HasOpenFeedback`, `Link.CloseState`, `planApply`.
- Produces: keine neuen Namen für spätere Aufgaben.

- [ ] **Step 1: Tests schreiben** (Profil wie im Betrieb: `Resolved` → Status herein, `FaultEnd` → „Beendet am“ herein, Regel-Liste je Zielart):
  - `TestFeedbackEchoRuns` (Review Focus 5): beenden, hinausschreiben, drei Läufe herein: Status, `resolved_at`, Lösung, Verlauf und `n_changed` ändern sich nicht mehr; kein Kommentar kommt zurück. Dasselbe nach Wiederöffnen.
  - `TestFeedbackPendingKeepsClosed` (Review Focus 3): Vorgang erledigt, Rückmeldung wartet (a: noch 5 s, b: „Schreiben erlaubt“ aus), Fremdzeile bekommt eine andere Änderung (Titel): Titel kommt herein, Vorgang bleibt erledigt. Umgekehrt: im PDH wieder geöffnet, Rückmeldung wartet, dort noch beendet → bleibt offen.
  - `TestForeignReopenAfterFeedback`: Nach geschriebener Rückmeldung öffnet jemand die Meldung im Fremdsystem wieder → der Vorgang wird im PDH wieder geöffnet (wie heute), `close_state` ist leer; erneutes Beenden geht wieder hinaus.
- [ ] **Step 2: Lauf – schlägt fehl.**
- [ ] **Step 3: Umsetzen.** `HasOpenFeedback` einmal je Seite laden. Für Verknüpfungen mit offener Rückmeldung nimmt `planApply` `status` und `closed_at` (bei Rüstzeit, Ordnung & Sauberkeit und Stillstand das Ende) nicht aus dem Fremdsystem und vermerkt sie nicht als gesehen, damit der nächste Lauf nach der Rückmeldung neu vergleicht. Öffnet das Fremdsystem den Vorgang, `ClearClose` in derselben Transaktion.
- [ ] **Step 4: Tests grün, dazu `-run 'Inbound|Retro|Closed|Comment'`, Commit** „Abgleich: Rückgemeldetes kommt nicht als Änderung zurück“.

---

### Task 5: Testlauf und Schreibversuch

**Files:**
- Modify: `internal/modules/extsync/probe.go` (`NeedsWriteTest`, `planProbe`, `DryOutbound`, `probeWrite`, `probeTriggers`), `setup.go` (`CheckFeedback` in die Prüfung vor dem Scharfschalten)
- Test: `internal/modules/extsync/feedback_probe_integration_test.go`

**Interfaces:**
- Consumes: `PlanClose`, `CheckFeedback`.
- Produces: `WriteProbe.FeedbackStatement string`, `WriteProbe.FeedbackParams []string`, `DryOut.Feedback string` (Satz für die Oberfläche, z. B. „Beim Beenden: Resolved = 1, ResolvedBy = …, FaultEnd = …“).

- [ ] **Step 1: Tests schreiben:** `TestNeedsWriteTestFeedback` (nur Rückmeldung, keine hinausgehende Zuordnung → Schreibversuch nötig); `TestProbeFeedbackLab`: in einer Transaktion Zuordnungen, Beenden (Person „PDH-Probe“) und Probekommentar mit „Lösung“ geschrieben, zurückgelesen, zurückgerollt, Zeile in allen Spalten wie vorher; ist die gewählte Meldung schon beendet, läuft der Versuch mit der Gegenrichtung (offen) – so werden dieselben Spalten geprüft; fehlendes UPDATE-Recht auf `ResolvedBy` → klarer Fehler, Profil nicht scharfschaltbar.
- [ ] **Step 2: Lauf – schlägt fehl. Step 3: Umsetzen. Step 4: Tests grün, Commit** „Abgleich: Schreibversuch prüft die Rückmeldung mit“.

---

### Task 6: Schritt „Rückmeldung“ in der Oberfläche, Vorlagen, KI-Zugang

**Files:**
- Create: `internal/web/sync_feedback.go`, `web/templates/widgets/sync_feedback.gohtml`
- Modify: `internal/web/sync_pages.go` (`syncTabs` um `feedback`, zwischen „Kommentare“ und „Test“), `handler.go` (Route), `perm_gate.go` (`gateRules`), `sync_comments.go` + `widgets/sync_comments.gohtml` (Feld „Spalte für ‚Lösung‘ (freiwillig)“, Name `ct_resolving`), `web/templates/sync_profile.gohtml`, `internal/modules/extsync/template_payload.go`, `internal/web/sync_templates.go`, `internal/web/mcp_sync.go`, Anzeige der Warteliste im Schritt „Betrieb“ („Beendet“, „Wieder geöffnet“, „Maßnahme“), `web/i18n/*.json`
- Test: `internal/web/sync_feedback_test.go`, vorhandene Tests in `sync_pages_test.go`, `sync_templates*_test.go`, `mcp_sync*_test.go`

**Interfaces:**
- Consumes: `Feedback`, `CheckFeedback`, Regel-Editor und `syncCommentRuleValues` (Werte zum Ankreuzen).
- Produces: `POST /sync/{id}/feedback-web` (`sync.edit` am Profil); Vorlagen- und KI-Feld `feedback` mit denselben Schlüsseln wie `Feedback`, `comment_table.resolving_column`.

- [ ] **Step 1: Tests schreiben:**
  - Speichern und Wiederanzeigen aller Angaben; Profil danach Entwurf; `feedback_from` gesetzt und beim Ausschalten leer; ohne `sync.edit` 403; am fremden Profil 403/404 wie bei den anderen Schritten; ohne „Schreiben erlaubt“ Felder gesperrt mit Hinweis wie bei den Kommentaren.
  - Nie gespeicherter Schritt: Schalter „Beenden zurückmelden“ aus, „Maßnahmen als Kommentar übertragen“ **an** vorbelegt, wirkt aber erst nach dem Speichern.
  - Vorschläge bei nie gespeichertem Schritt, nur wenn die Spalte existiert (Groß-/Kleinschreibung egal): Erledigt `Resolved`, Beendet am `FaultEnd`, Beendet von `ResolvedBy`, Bedingung `NeedsResolvement` ist wahr, Lösung `IsResolvingComment`.
  - Vorlage: alte Vorlage ohne `feedback` ändert am Profil nichts Neues; Hin und zurück verlustfrei; Vorlage mit Rückmeldung an einer Verbindung ohne „Schreiben erlaubt“ legt das Profil ohne Rückmeldung an und sagt es.
  - KI-Zugang: Das Lesen eines Profils zeigt die Angaben; der Entwurf setzt sie; scharfschalten bleibt der Person im PDH vorbehalten.
- [ ] **Step 2: Lauf – schlägt fehl. Step 3: Umsetzen** (Aufbau wie `sync-comments`; Verweise fest auf `/sync/{id}?tab=…`, `TestSyncLinksAbsolute`). **Step 4: Tests grün.**
- [ ] **Step 5: Browser (lokal gerendert):** Reiter „Rückmeldung“ und „Kommentare“ in Fiori/Fluent, hell/dunkel, 320, 390, 768, 1024, 1366 px, klassischer und neuer Rahmen – kein Überlauf, keine Konsolenfehler. **Commit** „Abgleich: Schritt Rückmeldung“.

---

### Task 7: Handbuch, Version, Gesamtlauf

**Files:** `VERSION`, `CHANGELOG.md`, `web/templates/help.gohtml` (Kapitel Abgleich), `web/templates/widgets/help_figures.gohtml` (Schrittleiste mit sieben Schritten), `AGENTS.md`

- [ ] **Step 1: Handbuch:** „So geht’s“ in Schritten (Schreiben erlauben → Kommentare: Spalte „Lösung“ → Rückmeldung → Test → Schreibversuch → Scharf); Kasten „Was nicht hinausgeht“; Kasten „Wer zuerst beendet, steht drin“.
- [ ] **Step 2: CHANGELOG 0.82.107:** Neu: Beenden zurückmelden; Maßnahmen als Kommentar; Spalte „Lösung“. Hinweis, dass ein bestehendes Profil erst nach dem Speichern des neuen Schritts, Test und Scharfschalten etwas Neues schreibt.
- [ ] **Step 3: Gesamtlauf:** `go vet ./...`, `go vet -tags integration ./...`, `go test ./...`, `go test -tags integration ./...` – rot dürfen nur die in AGENTS.md genannten Tests sein. Commit.

Danach Schlussprüfung (Claude und Codex), Prüfung vor dem Merge nach AGENTS.md, `main`, Testverbund. Auf 10.10.0.202 nur mit dem Anwender und nach einer Sicherung.

## Entscheidungen in diesem Plan (vom Entwurf offen gelassen)

1. **Lösung = Maßnahme:** Im Fertigstellen-Assistenten ist beides meist derselbe Text. Hinaus geht dann nur der Lösungskommentar.
2. **Von der Überwachung beendete Rüstzeit** („Störung“ nach Höchstdauer) gilt nicht als von einer Person erledigt und geht nicht hinaus.
3. **Stillstand, der an einer Störung hängt,** meldet nicht eigens; die Störung meldet.
4. **Im Fremdsystem nachbearbeitet:** Hat dort nach der Rückmeldung jemand etwas geändert, lässt das Wiederöffnen im PDH die Zeile unberührt.
5. **Verzögerung:** Beenden geht frühestens 5 Sekunden später hinaus, damit der Name der Person sicher vorliegt.
6. **Profil als Entwurf:** Solange das Profil nach dem Einrichten nicht wieder scharf ist, sammeln sich die Rückmeldungen und gehen beim Scharfschalten hinaus.

## Selbstprüfung

- Entwurf A1 → Aufgaben 1, 6; A2 → 1, 3; A3 → 2, 3; A4 → 1, 3 (Systembenutzer, Nachtlauf, rückwirkend, `feedback_from`); A5 → 3, 6; A6 → 4; A7 → 2, 3, 5; Vorlagen und KI-Zugang → 6.
- Jede Zeile in „Review Focus“ hat einen Test: 1, 2, 4 in Aufgabe 3; 3, 5 in Aufgabe 4.
- Namen zwischen den Aufgaben abgeglichen: `Feedback`, `CloseState`, `PlanClose`, `PlanReopen`, `FeedbackRecord`, `HasOpenFeedback`, `FinishClose`, `CommentPayload`.
