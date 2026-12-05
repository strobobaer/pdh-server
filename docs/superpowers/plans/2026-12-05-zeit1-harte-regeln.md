# Zeit 1 – Harte Regeln und eine Schreibstelle – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die Datenbank lehnt unmögliche Zeitbuchungen ab (Ende vor Beginn, Zukunft, Überschneidung), und alle Wege schreiben `time_entries` nur noch über eine Stelle `internal/core/timecheck`, die vorher verständlich prüft, laufende Zeiten beendet und abgeleitete Zeiten auf die freie Lücke kürzt.

**Architecture:** Ein Auslöser an `time_entries` (Migration 256) ist die harte Grenze; er nimmt dieselbe Sperre je Person wie heute das Terminal (`'zeit:' || user_id`). Das neue Paket `internal/core/timecheck` ist die einzige Schreibstelle: Es sperrt die Person, liest die belegten Zeiten, prüft streng (gute Meldung) oder kürzt auf die Lücke und schreibt in der Transaktion des Aufrufers. `timetracking.Service` (Zeiterfassung, Schnittstelle), Assistent, Board, Terminal und Anwesenheit rufen nur noch `timecheck`; ein Wächter-Test verbietet SQL daran vorbei.

**Tech Stack:** Go, chi, pgx v5, PostgreSQL (PL/pgSQL-Auslöser), html/template + htmx, Skripte in `web/static/ui/`.

**Spec:** `docs/superpowers/specs/2026-12-05-regelarbeitszeit-wochenende-design.md` – Abschnitt 7 Nr. 1, dazu 5.1, aus 5.2 nur die Schreibstelle, aus 11 „Terminal-Arbeit“ und „KI-Zugang“, Abschnitte 9 und 10 (vom Anwender am 05.12.2026 bestätigt). Werte, Tagessumme, Bestätigung und Genehmigung sind Paket „Zeit 2“ und **nicht** Teil dieses Plans.

## Global Constraints

- Version **0.82.113 (vorläufig – beim Merge die nächste freie Korrekturversion)**: `VERSION` und oberster Eintrag `## [0.82.113] – 2026-12-05` in `CHANGELOG.md`. Migration **256 (vorläufig)** `256_time_hard_rules.up.sql`, eingetragen mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen` (auf `main` ist 253 die höchste; 254 und 255 vergeben zwei Pakete davor – beim Merge umnummerieren).
- **Kein neues Recht.** Jeder Weg behält seine heutigen Rechteprüfungen unverändert; `timecheck` prüft keine Rechte, nur Zeiten. Keine Rechte-Migration.
- Harte Regeln wörtlich aus Entwurf 5.1: Ende vor Beginn abgelehnt; Beginn oder Ende **mehr als 5 Minuten** in der Zukunft abgelehnt; Überschneidung mit einer anderen Zeitbuchung derselben Person abgelehnt, eine laufende Buchung belegt ab ihrem Beginn; eine laufende Arbeit am Terminal (`work_sessions` ohne Ende) zählt wie eine laufende Buchung. Geprüft wird nur Neues und Geändertes; alte Überschneidungen bleiben stehen. Gleichzeitige Buchungen derselben Person laufen nacheinander (Sperre je Person im Auslöser).
- Zeiten sind halboffen `[Beginn, Ende)`: 10:00–11:00 und 11:00–12:00 überschneiden sich nicht. Eine leere Zeit (Ende = Beginn) und Altzeilen mit Ende vor Beginn belegen nichts. Unbestätigte Buchungen (`pending`) belegen wie bestätigte.
- Eine laufende Arbeit am Terminal, die länger als **18 Stunden** offen ist, gilt wie am Terminal als vergessen und belegt nichts (`timecheck.StaleAfter = 18 * time.Hour`, gleich `attStaleAfter`).
- Sperre je Person: `pg_advisory_xact_lock(hashtextextended('zeit:' || <user_id>::text, 0))` – dieselbe wie heute `zeitLock` (`internal/web/terminal_zeit.go`). **Regel für jeden Weg:** in einer Transaktion zuerst die Person sperren (`timecheck.Lock`), dann Zeilen von `time_entries` oder `work_sessions` mit `FOR UPDATE` lesen – nie umgekehrt (sonst Verklemmung mit dem Auslöser).
- Ablehnungen kommen als `*database.Refusal` (P0001 aus dem Auslöser über `database.Refused`; die Vorprüfung von `timecheck` baut selbst `&database.Refusal{Msg: …}`). Web: Antwort 409 mit dem Satz, im Text nie Wortlaut der Datenbank (`database.UserError`, `h.errText`, `response.Fail`). Texte von `timecheck` und Auslöser nur deutsch (wie der Buchungskern, bekannte Grenze).
- Uhrzeiten in Meldungen in Ortszeit Europe/Berlin (`timecheck.Location`, Rückfall `time.Local`, wie `workLocation` in `internal/web/work_times.go`); der Auslöser rechnet fest mit `'Europe/Berlin'` (Testcontainer laufen in UTC).
- Dauer einer Buchung schreibt nur `timecheck`: `max(1, ganze Minuten)` bei Ende > Beginn, `0` bei Ende = Beginn, `NULL` solange sie läuft.
- Handbuch in Kapitel `id="time"` (Zeitbuchungen) und `id="terminal"` (Anlagenterminal) mit „So geht's“-Schritten; jede neue `tr(…)`/`pdhT(…)`-Zeichenkette in `web/i18n/{en,mk,ro,tr}.json` **nur anhängen** (`TestI18nCatalogsComplete`); `CHANGELOG.md` je sichtbarer Änderung ein Satz.
- Oberfläche: nur Meldungen, keine neuen Seiten oder Knöpfe. Keine Vorlagen-Syntax in `web/static/ui/` (`TestUIFilesNoTemplateSyntax`), keine neuen festen Farben (`TestColorLiteralsRatchet`).
- Bestehende Tests, die jetzt am Auslöser scheitern, weil ihre Testdaten sich überschneiden oder in der Zukunft liegen: Testdaten anpassen, **nie** den Auslöser abschwächen; jede solche Anpassung im Commit nennen.
- Tests: Git Bash mit Labor-Datenbank (`PDH_TEST_DSN`), Integrationstests mit `-tags integration`; je Aufgabe Test zuerst.

## Review Focus

1. **Vergessene laufende Zeit** (seit Tagen offen): Ein neuer Start bucht nicht Tage; eine Handbuchung danach meldet klar „… mit deiner laufenden Zeit seit … – bitte sie zuerst beenden.“ – Tests in Aufgaben 2 und 3.
2. **Mehrere laufende Altzeiten einer Person** (heute möglich): Start und Stopp scheitern nicht, nichts wird gelöscht, die Zeiten enden als Kette – Test in Aufgabe 2.
3. **Zeiten genau aneinander** (10:00–11:00, dann 11:00–12:00) und **über Mitternacht** (22:00–06:00 mit Datum in der Meldung) – Tests in Aufgaben 1 und 2.
4. **Doppelklick / zwei gleichzeitige Starts** derselben Person: genau eine laufende Zeit, keine 500 – Test in Aufgabe 3.
5. **Altzeile mit negativer Dauer oder alter Überschneidung**: Text, Anlage oder Tätigkeit ändern geht; nur eine Zeitänderung wird geprüft – Test in Aufgabe 1.

---

### Task 1: Auslöser in der Datenbank (Migration 256)

**Files:**
- Create: `migrations/256_time_hard_rules.up.sql` (Down-Datei nur, wenn die Nachbarn eine haben – sie haben keine), `internal/core/timecheck/lock.go`, `internal/core/timecheck/trigger_integration_test.go`, `internal/core/timecheck/lock_name_test.go`
- Modify: `migrations/checksums.txt`

**Interfaces:**
- Produces:
  - `const LockPrefix = "zeit:"`
  - `const StaleAfter = 18 * time.Hour`
  - `func Lock(ctx context.Context, tx pgx.Tx, userID string) error` – `SELECT pg_advisory_xact_lock(hashtextextended($1 || $2::text, 0))` mit `LockPrefix`, `userID`.
  - SQL-Funktionen `pdh_time_text(timestamptz) RETURNS text` und `pdh_time_hard_rules()`, Auslöser `trg_time_hard_rules`.

Entscheidung **kein Auslöser an `work_sessions`**: (1) nur das Terminal legt laufende Arbeit an, und zwar unter derselben Sperre, nachdem es laufende Zeiten beendet hat (Aufgabe 5; Wächter in Aufgabe 7 erlaubt `INSERT INTO work_sessions` nur in `terminal_zeit.go`); (2) die Zeitbuchung einer Arbeit entsteht erst beim Beenden und geht dann durch diesen Auslöser; (3) ein Auslöser beim Start würde eine Arbeit ablehnen, deren Zeit erst beim Beenden gekürzt werden soll – „eine Aktion scheitert nie nur an der Zeit“; (4) beendete Arbeit prüft „Anwesenheit korrigieren“ schon gegen andere Arbeit, ihre Zeitbuchung prüft dieser Auslöser.

Umgang mit Bestandsdaten: Die Migration legt nur Index, Funktionen und Auslöser an und prüft keine vorhandene Zeile – sie kann an Altdaten nicht scheitern und ändert oder löscht nichts. Mehrere laufende Zeiten einer Person, negative Dauern und Überschneidungen bleiben stehen (Umgang beim nächsten Start/Stopp: Aufgabe 2, offene Frage 1).

- [ ] **Step 1: Tests schreiben** (`//go:build integration`, Paket `timecheck`, Pool aus `PDH_TEST_DSN`, `database.RunMigrations(ctx, pool, "../../../migrations")`, Testpersonen und -zeilen wie in `internal/web/anlagenterminal_authz_integration_test.go` anlegen, Aufräumen: erst `time_entries`/`work_sessions` der Personen, dann die Personen). Rohes SQL ist in Tests erlaubt:
  - `TestTriggerEndBeforeStart`: INSERT mit Ende 1 h vor Beginn → Fehler, `database.Refused(err)` ist `*database.Refusal` mit `Msg == "Das Ende liegt vor dem Beginn."`.
  - `TestTriggerFuture`: Beginn `now()+6 min` → Ablehnung `"Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."`; Ende `now()+4 min` → angenommen.
  - `TestTriggerOverlap`: vorhanden 10:00–11:00 (gestern, Ortszeit) → 10:30–11:30 abgelehnt, Text beginnt mit `"Die Zeit überschneidet sich mit einer anderen Buchung derselben Person von "` und enthält `"10:00"`; 11:00–12:00 angenommen (halboffen); 09:00–10:00 angenommen.
  - `TestTriggerRunningOccupies`: laufend seit gestern 08:00 → Buchung heute 07:00–07:30 abgelehnt (Text enthält `"laufenden Zeit derselben Person seit"`); gestern 07:00–08:00 angenommen; eine zweite laufende Zeit abgelehnt.
  - `TestTriggerWorkSession`: laufende `work_sessions` seit vor 1 h → Buchung vor 30 min bis jetzt abgelehnt (`"laufenden Arbeit am Terminal seit"`); dieselbe Arbeit mit Beginn vor 19 h → angenommen (vergessen); beendete Arbeit belegt nichts.
  - `TestTriggerOtherPersonFree`: gleiche Zeit für eine andere Person → angenommen.
  - `TestTriggerLegacyRowUntouched`: per `ALTER TABLE time_entries DISABLE TRIGGER trg_time_hard_rules` zwei sich überschneidende Zeilen und eine mit Ende vor Beginn anlegen, Auslöser wieder an (`ENABLE`); `UPDATE … SET description = 'x'`, `SET activity_id = NULL`, `SET infrastructure_id = NULL` und `SET started_at = started_at` an allen drei → angenommen; `SET ended_at = ended_at + interval '1 minute'` an einer überschneidenden → abgelehnt. (Test nicht parallel; `t.Cleanup` schaltet den Auslöser in jedem Fall wieder ein.)
  - `TestTriggerOvernightText`: vorhanden gestern 22:00 bis heute 02:00 → überschneidende Buchung; der Text nennt zwei Tage (`pdh_time_text` mit Wochentag und Datum).
  - `TestTriggerSerializesPerPerson`: zwei Transaktionen legen gleichzeitig (zwei Goroutinen, Start über einen Kanal, beide vor dem Commit) sich überschneidende Zeiten derselben Person an → genau ein Commit gelingt, die andere hat einen `*database.Refusal`; danach genau eine Zeile.
- [ ] **Step 2: Lock-Namen-Test** `TestTriggerLockName` (ohne Tag, `lock_name_test.go`): Die Migration enthält `"pg_advisory_xact_lock(hashtextextended('" + LockPrefix + "' ||"` und `"interval '18 hours'"`; `StaleAfter == 18*time.Hour`.
- [ ] **Step 3: Tests laufen lassen** – rot (Migration fehlt).
- [ ] **Step 4: Migration schreiben** – genau dieses SQL (Kommentarkopf wie in Migration 250: Zweck, Bezug auf `timecheck`, „prüft nur Neues und Geändertes, ändert keine Bestandsdaten“):

```sql
CREATE INDEX IF NOT EXISTS idx_time_entries_user_start ON time_entries (user_id, started_at);

CREATE OR REPLACE FUNCTION pdh_time_text(t timestamptz) RETURNS text AS $$
    SELECT (ARRAY['Mo','Di','Mi','Do','Fr','Sa','So'])[extract(isodow FROM t AT TIME ZONE 'Europe/Berlin')::int]
           || ' ' || to_char(t AT TIME ZONE 'Europe/Berlin', 'DD.MM. HH24:MI')
$$ LANGUAGE sql STABLE;

CREATE OR REPLACE FUNCTION pdh_time_hard_rules() RETURNS trigger AS $$
DECLARE
    s timestamptz := NEW.started_at;
    e timestamptz := COALESCE(NEW.ended_at, 'infinity');
    hs timestamptz;
    he timestamptz;
BEGIN
    IF TG_OP = 'UPDATE'
       AND NEW.started_at IS NOT DISTINCT FROM OLD.started_at
       AND NEW.ended_at   IS NOT DISTINCT FROM OLD.ended_at
       AND NEW.user_id = OLD.user_id THEN
        RETURN NEW;                                   -- Altzeile: nur Text, Anlage, Tätigkeit …
    END IF;
    IF NEW.ended_at IS NOT NULL AND NEW.ended_at < NEW.started_at THEN
        RAISE EXCEPTION 'Das Ende liegt vor dem Beginn.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.started_at > clock_timestamp() + interval '5 minutes'
       OR NEW.ended_at > clock_timestamp() + interval '5 minutes' THEN
        RAISE EXCEPTION 'Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen.' USING ERRCODE = 'P0001';
    END IF;
    -- Sperre je Person (wie timecheck.Lock und das Terminal); bei Personenwechsel beide, sortiert
    IF TG_OP = 'UPDATE' AND NEW.user_id <> OLD.user_id AND OLD.user_id::text < NEW.user_id::text THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('zeit:' || OLD.user_id::text, 0));
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('zeit:' || NEW.user_id::text, 0));
    IF TG_OP = 'UPDATE' AND NEW.user_id <> OLD.user_id AND OLD.user_id::text > NEW.user_id::text THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('zeit:' || OLD.user_id::text, 0));
    END IF;
    IF e = s THEN RETURN NEW; END IF;                  -- leere Zeit belegt nichts
    SELECT t.started_at, t.ended_at INTO hs, he FROM time_entries t
     WHERE t.user_id = NEW.user_id AND t.id IS DISTINCT FROM NEW.id
       AND t.started_at < e AND COALESCE(t.ended_at, 'infinity') > s
       AND COALESCE(t.ended_at, 'infinity') > t.started_at
     ORDER BY t.started_at LIMIT 1;
    IF FOUND THEN
        IF he IS NULL THEN
            RAISE EXCEPTION 'Die Zeit überschneidet sich mit einer laufenden Zeit derselben Person seit %.',
                pdh_time_text(hs) USING ERRCODE = 'P0001';
        END IF;
        RAISE EXCEPTION 'Die Zeit überschneidet sich mit einer anderen Buchung derselben Person von % bis %.',
            pdh_time_text(hs), pdh_time_text(he) USING ERRCODE = 'P0001';
    END IF;
    SELECT w.started_at INTO hs FROM work_sessions w
     WHERE w.user_id = NEW.user_id AND w.ended_at IS NULL
       AND w.started_at > clock_timestamp() - interval '18 hours'
       AND w.started_at < e
     ORDER BY w.started_at LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'Die Zeit überschneidet sich mit einer laufenden Arbeit am Terminal seit %.',
            pdh_time_text(hs) USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_time_hard_rules ON time_entries;
CREATE TRIGGER trg_time_hard_rules
    BEFORE INSERT OR UPDATE OF started_at, ended_at, user_id ON time_entries
    FOR EACH ROW EXECUTE FUNCTION pdh_time_hard_rules();
```

  Checksumme eintragen. `lock.go` mit `LockPrefix`, `StaleAfter`, `Lock`.
- [ ] **Step 5: Tests grün** (`go test -tags integration ./internal/core/timecheck -run TestTrigger`, `go test ./internal/core/timecheck ./pkg/database`).
- [ ] **Step 6: Commit** „Zeit 1: harte Regeln als Auslöser an time_entries (Migration 256)“.

### Task 2: Schreibstelle `internal/core/timecheck`

**Files:**
- Create: `internal/core/timecheck/timecheck.go` (Typen, `Writer`), `internal/core/timecheck/busy.go` (belegte Zeiten lesen, Vorprüfung, Meldungstexte), `internal/core/timecheck/gap.go` (Lücke), `internal/core/timecheck/attrs.go` (Anlage, Tätigkeit, Bestätigen), `internal/core/timecheck/gap_test.go`, `internal/core/timecheck/text_test.go`, `internal/core/timecheck/writer_integration_test.go`

**Interfaces:**
- Consumes: `Lock`, `LockPrefix`, `StaleAfter` (Aufgabe 1).
- Produces (exakt so; spätere Aufgaben verlassen sich darauf):

```go
var Location *time.Location // Europe/Berlin, Rückfall time.Local

type Mode int
const (
    Strict Mode = iota // Überschneidung → *database.Refusal (Person hat die Zeit eingegeben)
    FitGap             // vom PDH abgeleitete Zeit: auf die späteste freie Lücke kürzen, nichts frei → nichts buchen
)

type Entry struct {
    UserID, RefType, RefID, Description string
    StartedAt time.Time
    EndedAt   *time.Time // nil = läuft
    InfrastructureID, ITAssetID, TargetKind, OriginVia, PendingFrom string // "" = NULL
    Pending bool
}

type Opts struct {
    Mode        Mode
    StopRunning bool   // vor dem Anlegen laufende Zeiten der Person beenden (nur Zeiten, nicht Terminal-Arbeit)
    ActorID     string // wer bucht; ≠ UserID → Meldung nennt die Person beim Namen
    Confirm     bool   // Zeit 2: Bestätigung gegeben – in Zeit 1 ohne Wirkung
    Reason      string // Zeit 2: Grund – in Zeit 1 ohne Wirkung
}

type Change struct {
    StartedAt   time.Time
    EndedAt     *time.Time
    Description *string // nil = unverändert
}

type Stopped struct {
    ID, Title            string
    Work                 bool // laufende Arbeit am Terminal (gesetzt von timetracking, Aufgabe 3)
    StartedAt, EndedAt   time.Time
    Minutes              int
    Shortened, Skipped   bool
    Stale                bool // länger als StaleAfter gelaufen, mit 0 min beendet
    Detail               any  // frei für den Aufrufer (z. B. Verlauf am Terminal)
}

type Result struct {
    ID         string // "" = nichts gebucht (Skipped)
    StartedAt  time.Time
    EndedAt    *time.Time
    Minutes    int
    Shortened  bool // gekürzt auf die Lücke
    Skipped    bool // keine Lücke ≥ 1 min: nichts gebucht (bei Stop: mit 0 min beendet)
    Stopped    []Stopped
}

// ConfirmNeeded: Zeit 2 – Buchung braucht eine Bestätigung. In Zeit 1 liefert kein Weg diesen Fehler.
type ConfirmNeeded struct{ Reasons []string }
func (e *ConfirmNeeded) Error() string // Gründe mit " " verbunden

var ErrNotFound   = errors.New("Eintrag nicht gefunden oder keine Berechtigung.")
var ErrNotRunning = errors.New("Die Zeit läuft nicht mehr.")

// AfterWrite: Zeit 2 rechnet hier Tag und Woche neu. Läuft in der Transaktion nach jedem Schreiben.
type AfterWrite func(ctx context.Context, tx pgx.Tx, userID string, from, to time.Time) error

type Writer struct{ /* pool, after */ }
func New(pool *pgxpool.Pool) *Writer
func (w *Writer) SetAfterWrite(f AfterWrite)
func (w *Writer) InTx(ctx context.Context, fn func(tx pgx.Tx) error) error // Begin, fn, Commit; Fehler über database.Refused
func (w *Writer) Create(ctx context.Context, tx pgx.Tx, e Entry, o Opts) (Result, error)
func (w *Writer) Change(ctx context.Context, tx pgx.Tx, id, owner string, c Change, o Opts) (Result, error)
func (w *Writer) Stop(ctx context.Context, tx pgx.Tx, id, owner string, at time.Time) (Result, error)
func (w *Writer) StopRunning(ctx context.Context, tx pgx.Tx, userID string, at time.Time) ([]Stopped, error)
func (w *Writer) Reopen(ctx context.Context, tx pgx.Tx, id string, expectEnd time.Time, dur *int) error
func (w *Writer) Delete(ctx context.Context, tx pgx.Tx, id, owner string) (Result, error)
func (w *Writer) Confirm(ctx context.Context, tx pgx.Tx, id, owner string) error
func (w *Writer) Check(ctx context.Context, q Querier, e Entry, o Opts) error // Vorprüfung ohne Sperre, ohne Schreiben

type Querier interface {
    Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
    QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}
type Execer interface {
    Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}
func SetActivity(ctx context.Context, q Execer, id, activityID string) error // SQL von setTimeActivityQ (costcenters_web.go:539) unverändert
func SetInfra(ctx context.Context, q Execer, id, infraID string) error       // SQL von applyTimeInfraQ (handler.go:5251) unverändert
func Minutes(start time.Time, end *time.Time) *int                          // nil | 0 | max(1, ganze Minuten)
```

Festlegungen (vom Bau umzusetzen, von den Tests festgehalten):
- `owner == ""` heißt „jede Person“; sonst muss die Zeile dieser Person gehören, sonst `ErrNotFound`.
- Ablauf jeder Methode mit `id`: Person ohne Sperre lesen → `Lock(person)` → Zeile `FOR UPDATE` lesen → gehört sie noch derselben Person? sonst `ErrNotFound`. Danach Vorprüfung, Schreiben, `AfterWrite` (falls gesetzt) mit der Vereinigung aus altem und neuem Zeitraum (laufend: bis jetzt).
- Vorprüfung (Strict) liest belegte Zeiten genau wie der Auslöser (eigene Zeile ausgenommen, leere und negative Zeilen ausgenommen, Terminal-Arbeit nur jünger als `StaleAfter`) und lehnt vorher mit besserem Text ab; die Prüfung „Ende vor Beginn“ und „Zukunft“ ebenso. Der Auslöser bleibt die Grenze: kommt trotzdem P0001, geht es als `*database.Refusal` zurück.
- **Meldungstexte** (Vorprüfung, wörtlich; `span(s,e)` = `"Sa 05.12. 10:00 bis 11:30"`, über Tage `"Fr 04.12. 22:00 bis Sa 05.12. 06:00"`; `at(t)` = `"Sa 05.12. 08:00"`):
  - eigene Buchung (Actor leer oder = Person): `"Die Zeit überschneidet sich mit deiner Buchung von " + span + "."` / `"Die Zeit überschneidet sich mit deiner laufenden Zeit seit " + at + " – bitte sie zuerst beenden."` / `"Die Zeit überschneidet sich mit deiner laufenden Arbeit am Terminal seit " + at + " – bitte sie zuerst am Terminal beenden."`
  - andere Person (Name aus `users`, `TRIM(first_name||' '||last_name)`, Rückfall `username`): `"Bei <Name> überschneidet sich die Zeit mit einer Buchung von " + span + "."` / `"… mit einer laufenden Zeit seit " + at + "."` / `"… mit einer laufenden Arbeit am Terminal seit " + at + "."`
  - `"Das Ende liegt vor dem Beginn."`, `"Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."` (wie Auslöser).
- **Lücke (FitGap):** Aus dem gewünschten Zeitraum die **späteste** zusammenhängende freie Strecke (am Ende beginnend rückwärts), mindestens 1 Minute; sonst keine. `Shortened`, wenn sie kürzer als gewünscht ist.
- **Stop:** `at` vor Beginn oder mehr als 5 min in der Zukunft → `*database.Refusal` (gleiche Texte); sonst immer FitGap; ohne Lücke endet die Zeit mit Ende = Beginn (0 min, `Skipped`). Stop beendet vorher alle **älteren** laufenden Zeiten derselben Person als Kette (siehe StopRunning). Zeile läuft nicht (mehr) → `ErrNotRunning`.
- **StopRunning:** alle laufenden Zeiten der Person, nach Beginn und Kennung sortiert; jede ältere endet beim Beginn der nächsten, die letzte bei `at` (nie vor ihrem Beginn); jede mit FitGap. Läuft eine länger als `StaleAfter` (gemessen an `at`), wird sie nicht mit voller Dauer gebucht: Ende = Beginn, Beschreibung bekommt `" – vergessen, Ende bitte nachtragen"`, `Stale = true` (Vorschlag, offene Frage 2).
- **Create:** `o.StopRunning` → zuerst `StopRunning(e.UserID, e.StartedAt)`; dann Strict oder FitGap; FitGap ohne Lücke → `Result{Skipped: true}` ohne Fehler und ohne Zeile. `Minutes` setzt die Dauer.
- **Reopen** (nur für die Rücknahme im Assistenten): Ende auf NULL und Dauer auf `dur`, nur wenn das Ende noch `expectEnd` ist (±1 ms, wie heute in `completionUndoBooking`); Ablehnung des Auslösers geht als Fehler zurück.
- **Confirm:** `pending = false` für eine unbestätigte Zeile von `owner` (SQL von `TimeConfirmWeb`), mit `AfterWrite`; sonst `ErrNotFound`.

- [ ] **Step 1: Tests schreiben**
  - `gap_test.go` `TestLatestGap` (Tabelle, Zeiten in Minuten ab 0, gewünscht `[0,60)`): frei → `[0,60)`; belegt `[30,∞)` → `[0,30)` (halbe Lücke, gekürzt); belegt `[0,60)` → keine; belegt `[10,20)` und `[40,50)` → `[50,60)`; belegt `[50,60)` → `[0,50)`; belegt `[59.5,60)` (30 s) → `[0,59.5)`; frei nur `[0,0.5)` → keine (unter 1 min); belegt endet genau bei 0 → `[0,60)`.
  - `text_test.go` `TestSpanText`: gleicher Tag → `"Sa 05.12. 10:00 bis 11:30"`; über Mitternacht → `"Fr 04.12. 22:00 bis Sa 05.12. 06:00"`; Ortszeit auch bei `time.UTC`-Eingabe. `TestMinutes`: nil, 0, 1 (bei 30 s), 90.
  - `writer_integration_test.go` (`-tags integration`):
    - `TestCreateStrictOwnText` / `TestCreateStrictOtherPersonText`: Überschneidung → `*database.Refusal` mit den Texten oben (eigene: „deiner Buchung von …“; mit `ActorID` einer anderen Person: „Bei T U … überschneidet sich …“); keine neue Zeile.
    - `TestCreateFitGap`: volle Lücke (keine Belegung) → 60 min; halbe Lücke (laufende Zeit seit 30 min) → 30 min, `Shortened`; keine Lücke (Buchung über die ganze Stunde) → `Skipped`, kein Fehler, keine Zeile.
    - `TestStartStopsRunning`: laufend seit 1 h, `Create(…, Opts{StopRunning: true})` mit Beginn jetzt → alte endet jetzt (60 min), neue läuft, `Result.Stopped` hat einen Eintrag.
    - `TestStopRunningChain` (Altdaten, Auslöser kurz aus wie in Aufgabe 1): drei laufende Zeiten seit 08:00, 09:00, 10:00 (heute, vor jetzt) → `StopRunning(at=jetzt)` beendet 08:00–09:00, 09:00–10:00, 10:00–jetzt; nichts gelöscht.
    - `TestStopRunningStale`: laufend seit 3 Tagen → Ende = Beginn, Dauer 0, Beschreibung endet auf `" – vergessen, Ende bitte nachtragen"`, `Stale`.
    - `TestStopFitGap`: laufend seit 09:00, Altzeile 09:30–09:45 (Auslöser kurz aus) → Stop um 10:00 bucht 09:45–10:00 (`Shortened`); ohne Lücke → 0 min, `Skipped`, Zeile läuft nicht mehr.
    - `TestChangeLegacyNoTimeChange`: Altzeile mit Ende vor Beginn, `Change` mit denselben Zeiten und neuem Text → angenommen.
    - `TestWriterRace`: zwei Goroutinen `InTx` + `Create` (Strict, gleiche Person, gleiche Zeit) → genau eine gelingt, die andere `*database.Refusal`.
    - `TestCheckMatchesTrigger`: Tabelle aus den Fällen von Aufgabe 1; für jeden Fall liefern `Check` und ein rohes INSERT dasselbe Urteil (beide angenommen oder beide abgelehnt).
    - `TestAfterWriteCalled`: aufnehmender Haken; `Create`, `Change`, `Stop`, `Delete`, `Confirm` rufen ihn je einmal mit der Person und einem Zeitraum, der alte und neue Zeit umfasst; ohne Haken läuft alles wie sonst.
    - `TestOwnerGuard`: `Change`/`Stop`/`Delete` mit fremdem `owner` → `ErrNotFound`, nichts geändert.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Paket bauen** nach den Signaturen und Festlegungen oben. `Check` und die Vorprüfung in `Create`/`Change` teilen dieselbe Abfrage der belegten Zeiten (`busy.go`). `Create` und `Change` schreiben `duration_min` über `Minutes`.
- [ ] **Step 4: Tests grün** (`go test ./internal/core/timecheck`, `go test -tags integration ./internal/core/timecheck`), `go vet ./...`.
- [ ] **Step 5: Commit** „Zeit 1: Schreibstelle timecheck (Vorprüfung, laufende Zeit beenden, Kürzen auf die Lücke)“.

### Task 3: Zeiterfassungs-Modul und Schnittstelle `/api/v1/time`

**Files:**
- Modify: `internal/modules/timetracking/timetracking.go` (SQL von `Repository.Create`, `Stop`, `Update`, `Delete` entfernen; Service über `timecheck.Writer`; Handler `Start`, `Stop`, `Delete`), `cmd/server/main.go` (nur falls die Verdrahtung es braucht), `internal/web/handler.go` (`NewHandler`: Stopper anmelden, neben `SetRecordGuard`)
- Test: `internal/modules/timetracking/service_integration_test.go`, `internal/web/time_api_integration_test.go`

**Interfaces:**
- Consumes: Aufgabe 2 (`New`, `InTx`, `Create`, `Stop`, `Change`, `Delete`, `StopRunning`, `Result`, `Stopped`, `ErrNotFound`, `ErrNotRunning`).
- Produces:
  - `func (s *Service) Writer() *timecheck.Writer` – in `NewService` aus dem Pool des Repository erzeugt (Signatur `NewService(repo *Repository)` bleibt).
  - `type WorkStopper func(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (stopped *timecheck.Stopped, afterCommit func(), err error)`
  - `func (s *Service) SetWorkStopper(f WorkStopper)` – angemeldet in `web.NewHandler` (Aufgabe 5 liefert die Funktion `h.workStopForStart`).
  - `func (s *Service) StartWith(ctx context.Context, in *CreateEntryInput, userID string, o timecheck.Opts) (*TimeEntry, timecheck.Result, error)` – Archivprüfung wie heute; `in.EndedAt == nil` (Start): in einer Transaktion `Lock`, gleiche laufende Zeit (gleiche Person, `ref_type`, `ref_id`, `target_kind`) vorhanden → diese zurück, `Result.ID` = ihre Kennung, nichts geschrieben (Festlegung „Die Zeit läuft schon“, offene Frage 3); sonst `StopRunning`, dann WorkStopper (falls angemeldet, Ergebnis an `Result.Stopped` anhängen, `afterCommit` nach dem Commit), dann `Create` (Strict). Mit `EndedAt` (manuell): nur `Create` (Strict).
  - `Start` ruft `StartWith` mit leeren `Opts` und verwirft das Ergebnis.
  - `func (s *Service) StopWith(ctx context.Context, id, userID string, at time.Time) (timecheck.Result, error)`; `Stop` ruft sie.
  - `Update` und `Delete` laufen über `Change` bzw. `Delete` (owner = `userID`, bei `isAdmin` leer). `timecheck.ErrNotFound` → `ErrEntryNotFound`.
  - Schnittstelle: `POST /` → 409 bei `*database.Refusal` (über `response.Fail`), sonst wie bisher 201; laufende Zeit gleicher Art → 200 mit der laufenden. `POST /{id}/stop` → 404 bei `ErrNotFound`, 409 bei `ErrNotRunning` und Ablehnung; Antwort `{"status":"gestoppt","minutes":N,"shortened":bool,"skipped":bool}`. `DELETE /{id}` unverändert in der Wirkung. Kein Weg gibt mehr `err.Error()` einer Datenbank aus.

- [ ] **Step 1: Tests schreiben**
  - Modul (`-tags integration`): `TestServiceStartStopsRunning` (Start auf Vorgang B bei laufender Zeit auf A → A beendet, B läuft, `Result.Stopped[0].ID` = A); `TestServiceStartTwiceSameRef` (zweimal Start auf A, auch gleichzeitig in zwei Goroutinen → genau eine laufende Zeile, kein Fehler); `TestServiceManualOverlap` (manuell über eine vorhandene Buchung → `*database.Refusal`); `TestServiceStopReturnsResult`; `TestServiceStartStaleRunning` (laufend seit 3 Tagen, neuer Start → alte mit 0 min und Vermerk, `Stopped[0].Stale`).
  - Schnittstelle (`internal/web`, `newATEnv(t)`, Router über `timetracking.Handler.Routes`): POST mit Ende vor Beginn → 409, Text `"Das Ende liegt vor dem Beginn."`, kein `SQLSTATE` im Text; POST in der Zukunft → 409; Überschneidung → 409 mit „deiner Buchung von …“; POST ohne Ende bei laufender Zeit → alte beendet, 201; Stop einer fremden Zeit → 404; Stop zweimal → 409; Antwort des Stopps hat `minutes`.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach den Interfaces. `calcDuration` entfällt (Dauer kommt aus `timecheck.Minutes`). In `NewHandler`: `tt.SetWorkStopper(h.workStopForStart)` – bis Aufgabe 5 als Funktion, die `nil, nil, nil` liefert (in Aufgabe 5 ersetzt).
- [ ] **Step 4: Tests grün**, `go vet ./...`, bestehende Tests der Zeiterfassung (`go test -tags integration ./internal/web -run 'Time|Zeit'`) grün; nötige Anpassungen der Testdaten im Commit nennen.
- [ ] **Step 5: Commit** „Zeit 1: Zeiterfassung und Schnittstelle schreiben über timecheck“.

### Task 4: Zeiterfassung in der Oberfläche

**Files:**
- Create: `internal/web/time_write.go` (Hilfen der Web-Schicht)
- Modify: `internal/web/handler.go` (`TimeStartWeb`, `TimeStopWeb`, `TimeManualWeb`, `TimeEditWeb`, `TimeDeleteWeb`, `deleteTimeEntry`, `FaultStartTime`, `TicketStartTime`, `applyTimeInfraQ` → `timecheck.SetInfra`), `internal/web/tasks_handler.go` (`TaskStartTime`), `internal/web/api_guard.go` (`apiTimeDeleteOther`), `internal/web/completion.go` (nur `TimeConfirmWeb` → `Confirm`), `internal/web/costcenters_web.go` (`setTimeActivityQ` → `timecheck.SetActivity`, Aufrufer behalten ihren Namen oder rufen direkt), `web/static/ui/pdh-app.js`, `web/static/ui/pdh-frame.js`, `internal/web/testdata/status_dom.js`, `web/i18n/{en,mk,ro,tr}.json`
- Test: `internal/web/time_write_integration_test.go`, bestehender Skripttest zu `status_dom.js`

**Interfaces:**
- Consumes: Aufgaben 2 und 3 (`StartWith`, `StopWith`, `Writer()`, `Change`, `Delete`, `Confirm`, `SetActivity`, `SetInfra`, `Lock`).
- Produces:
  - `func (h *Handler) timeWriter() *timecheck.Writer` – `h.time.Writer()`, ohne `h.time` (nur Tests) `timecheck.New(h.db)`.
  - `func timeWriteStatus(err error) int` – `*database.Refusal` und `*timecheck.ConfirmNeeded` → 409, `ErrNotFound` → 404, `ErrNotRunning` → 409, sonst 500.
  - `func timeNote(lang string, res timecheck.Result) string` – Hinweise (unten), mehrere mit Leerzeichen verbunden, `""` ohne.
  - `func setNoticeHead(w http.ResponseWriter, msg string)` – Kopfzeile `X-PDH-Notice` (`url.PathEscape`, höchstens 300 Zeichen, wie `setErrHead` in `storage_edit.go`).
  - `func timeOptsFromForm(r *http.Request, actor string) timecheck.Opts` – `ActorID`, dazu `Confirm` (`confirm=1`) und `Reason` für Zeit 2 (heute schickt keine Seite sie).

Hinweistexte (`tr`, wörtlich; in die vier Kataloge anhängen):
`"Die laufende Zeit „%s“ wurde beendet."`, `"Die laufende Arbeit am Terminal „%s“ wurde beendet."`, `"Die Zeit „%s“ lief seit %s und war vergessen – sie steht jetzt mit 0 Minuten in der Liste. Bitte das Ende nachtragen."`, `"Gebucht wurden nur %d Minuten – davor war die Zeit schon gebucht."`, `"Keine Zeit gebucht – die Zeit war schon anders gebucht."`, `"Die Zeit läuft schon."`

Verhalten je Weg:
- `TimeStartWeb`, `FaultStartTime`, `TicketStartTime`, `TaskStartTime`: `StartWith`; Ablehnung → Status aus `timeWriteStatus`, Text über `h.errText` (die Fragmente von Störung/Ticket/Aufgabe zeigen den Satz statt `"Fehler: " + err.Error()`); Erfolg mit Hinweis → `setNoticeHead` (und im Fragment als Zusatzsatz).
- `TimeStopWeb`: Fehler nicht mehr verschlucken (404/409 mit Satz); Hinweis bei `Shortened`/`Skipped`.
- `TimeManualWeb`: Prüfung „Ende nach Beginn“ bleibt; `StartWith` mit `EndedAt`; Ablehnung 409 mit Satz.
- `TimeEditWeb` (mit Datenbank): **vor** `readTimeEntryCur(…, true)` `timecheck.Lock(ctx, tx, cur.UserID)`; das `UPDATE` wird `Change(ctx, tx, entryID, "", timecheck.Change{…}, timeOptsFromForm(r, u.ID))`; Ablehnung → `fail(409, Satz)`. Anlage über `timecheck.SetInfra`, Tätigkeit über `timecheck.SetActivity`. Ohne Datenbank (Tests) bleibt `h.time.Update`.
- `TimeDeleteWeb`, `apiTimeDeleteOther`: immer in einer Transaktion: `Lock(cur.UserID)`, dann die heutige Bedingung von `deleteTimeEntry` als `SELECT 1 FROM time_entries te WHERE … FOR UPDATE`, dann `Delete(ctx, tx, id, "")`. `deleteTimeEntry` bekommt die Signatur `deleteTimeEntry(ctx context.Context, w *timecheck.Writer, tx pgx.Tx, id string, cur timeEntryCur, depts string, need bool) (bool, error)`.
- `TimeConfirmWeb`: `Confirm(ctx, tx, id, u.ID)` in `InTx`.
- Statusleiste: `pdh-app.js` – im Fetch-Wrapper und in `htmx:afterRequest` bei erfolgreicher Antwort mit `X-PDH-Notice`: `setGlobalStatus('ok', text)` und `sessionStorage['pdh_frame_note'] = text` (gleiche Dekodierung und Filter wie `pdhErrText`: kein HTML, kein `SQLSTATE`). Das Lesen von `pdh_frame_note` nach dem Neuladen zieht aus `pdh-frame.js` nach `pdh-app.js` um (beide Rahmen laden `pdh-app.js`); `timePost` in `pdh-frame.js` nimmt den Text der Kopfzeile statt `okMsg`, wenn vorhanden.

- [ ] **Step 1: Tests schreiben** (`-tags integration`, `newATEnv(t)`, Handler wie in `time_edit_scope_integration_test.go`):
  - `TestTimeStartWebStopsRunning`: Start bei laufender Zeit → 204, Kopfzeile `X-PDH-Notice` dekodiert = „Die laufende Zeit „…“ wurde beendet.“
  - `TestTimeManualWebOverlap`: Überschneidung → 409, Text „Die Zeit überschneidet sich mit deiner Buchung von …“, keine neue Zeile; Zukunft → 409.
  - `TestTimeEditWebOverlap`: Ende einer eigenen Buchung in eine andere hineinziehen → 409, Satz im Fragment, Zeile unverändert; nur Text einer Altzeile mit Ende vor Beginn ändern → 200 „Gespeichert“.
  - `TestTimeEditWebOtherPersonText`: Bearbeiter mit `timetracking.view_all` ändert fremde Zeit in eine Überschneidung → Satz „Bei <Name> überschneidet sich …“.
  - `TestTimeStopWebReportsError`: Stopp einer fremden Zeit → 404 statt still „Zeit gestoppt“.
  - `TestTimeRefusalNeverDatabaseText`: für jeden Weg dieser Aufgabe enthält der Antworttext weder `SQLSTATE` noch `ERROR:` noch `pdh_time_hard_rules`.
  - `TestFaultStartTimeShowsSentence`: Ablehnung im Fragment ohne „Fehler: “ + Datenbanktext.
  - Bestehende Tests `TestTimeEdit*`, `TestTimeDelete*`, `TestAPIV1*Time*` bleiben grün.
  - `status_dom.js`: Zeile „200 mit X-PDH-Notice“ → `ok | <Text>`; „200 mit Datenbanktext in X-PDH-Notice“ → kein Text.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach „Verhalten je Weg“.
- [ ] **Step 4: Tests grün**, `go vet ./...`, `TestI18nCatalogsComplete`, `TestUIFilesNoTemplateSyntax`, Skripttests.
- [ ] **Step 5: Commit** „Zeit 1: Zeiterfassung meldet Ablehnungen und beendete Zeiten“.

### Task 5: Terminal und Anwesenheit

**Files:**
- Modify: `internal/web/terminal_zeit.go` (`zeitLock` → `timecheck.Lock`; `attStaleAfter = timecheck.StaleAfter`; `workStopTx`; `zeitWorkStart`; `zeitBook`; `zeitWorkStop`; `zeitNotices`; neue `workStopForStart`), `internal/web/attendance.go` (`attWorkChange`), `internal/web/handler.go` (`NewHandler`: echten Stopper anmelden), `web/i18n/{en,mk,ro,tr}.json`
- Test: `internal/web/terminal_zeit_timecheck_integration_test.go`

**Interfaces:**
- Consumes: `Lock`, `StaleAfter`, `Writer.Create` (FitGap), `StopRunning`, `Change`, `Delete`, `SetActivity` (Aufgabe 2); `Service.SetWorkStopper`, `WorkStopper` (Aufgabe 3).
- Produces:
  - `func (h *Handler) workStopForStart(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (*timecheck.Stopped, func(), error)` – ruft `workStopTx`; `afterCommit` schreibt `zeitStoppedHistory` (Ort „PDH“, Buchender = Person); `Stopped.Work = true`, `Title` = Titel der Arbeit.
  - `zeitStopped` bekommt `Shortened, NoTime bool` (gebuchte Minuten in `Minutes`).
  - Neue Codes in `zeitNotices` (wörtlich, auch in den Katalogen): `"stop_kurz": "Arbeit beendet – gebucht wurde nur die freie Zeit, davor war schon gebucht."`, `"stop_ohne": "Arbeit beendet – ohne Zeitbuchung, die Zeit war schon anders gebucht."`, `"gehen_kurz"`, `"gehen_ohne"`, `"pause_kurz"`, `"pause_ohne"`, `"wechsel_kurz"`, `"wechsel_ohne"` (gleicher Satz mit „Gehen gebucht – …“, „Pause Beginn gebucht – …“, „Arbeit begonnen – die vorherige Arbeit …“), `"start_zeit": "Arbeit begonnen – die laufende Zeit in der Zeiterfassung wurde beendet."`.

Verhalten:
- `workStopTx`: Reihenfolge umdrehen – **zuerst** `UPDATE work_sessions SET ended_at = …` (sonst belegt die eigene laufende Arbeit ihre eigene Zeitbuchung), dann `Writer.Create(tx, Entry{…}, Opts{Mode: FitGap})` mit denselben Feldern wie heute (Zeit ohne Vorgang mit `TargetKind`, `ITAssetID`; danach `timecheck.SetActivity`), dann `time_entry_id` setzen (bei `Skipped` NULL). Vergessene Arbeit (> 18 h) wie heute ohne Zeitbuchung.
- `zeitWorkStart`: nach `Lock` und vor `workStopTx`: `StopRunning(ctx, tx, p.ID, now)` (laufende Zeit der Zeiterfassung endet); Meldung `start_zeit`, wenn etwas beendet wurde.
- `zeitBook`, `zeitWorkStop`, `TerminalZeitBuchen`, `TerminalZeitArbeitStop`, `TerminalZeitArbeitStart`: Code mit `_kurz`/`_ohne` aus `zeitStopped` wählen. Eine Aktion scheitert nie an der Zeit.
- `attWorkChange`: direkt nach `Begin` `timecheck.Lock(ctx, tx, owner)` (vor `FOR UPDATE OF w`); Zeitbuchung ändern über `Change` (owner `""`, `ActorID` = Bearbeiter), anlegen über `Create` (Strict), löschen über `Delete`; Ablehnung (`*database.Refusal`) → `h.attFail(w, r, Satz)`, nichts gespeichert.
- `NewHandler`: `tt.SetWorkStopper(h.workStopForStart)` (ersetzt den Platzhalter aus Aufgabe 3).

- [ ] **Step 1: Tests schreiben** (`-tags integration`, Umgebung wie `newZeitEnv` in `terminal_zeit_integration_test.go`):
  - `TestTerminalStartEndsTimeEntry`: laufende Zeit in der Zeiterfassung, Arbeit am Terminal beginnen → Zeit beendet, Arbeit läuft, Hinweis `start_zeit`.
  - `TestTimeStartEndsTerminalWork`: laufende Arbeit am Terminal, `Service.StartWith` → Arbeit beendet **mit** Zeitbuchung, neue Zeit läuft, `Result.Stopped` hat `Work`; Verlauf am Vorgang „Arbeitszeit am Terminal erfasst“ nach dem Commit.
  - `TestTerminalStopFitGap`: Arbeit seit 60 min, Handbuchung über die letzten 20 min (vor Beginn der Arbeit angelegt, z. B. mit Ende bis 4 min in der Zukunft, oder Auslöser kurz aus) → Stopp bucht 40 min, Code `stop_kurz`; ganze Zeit belegt → keine Zeitbuchung, `time_entry_id` NULL, Code `stop_ohne`, Antwort 303 wie heute.
  - `TestTerminalGehenFitGap`: wie oben über „Gehen“ → `gehen_kurz`.
  - `TestAttendanceWorkEditOverlap`: beendete Arbeit so ändern, dass ihre Zeitbuchung eine andere Buchung der Person überschneidet → Seite mit dem Satz, nichts geändert; ohne Überschneidung → gespeichert wie heute.
  - `TestAttendanceLockOrder`: gleichzeitig `attWorkChange` und `zeitWorkStop` derselben Person (je 20 Durchläufe) → kein „deadlock detected“.
  - Bestehende Terminal- und Anwesenheitstests bleiben grün.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach „Verhalten“.
- [ ] **Step 4: Tests grün**, `go vet ./...`, `TestI18nCatalogsComplete`.
- [ ] **Step 5: Commit** „Zeit 1: Terminal und Anwesenheit über timecheck, Start beendet die laufende Zeit gegenseitig“.

### Task 6: Fertigstellen-Assistent und Board

**Files:**
- Modify: `internal/web/completion.go` (`CompletionWeb`, `insertTimeEntryID`, `insertTimeEntry`, `completionUndoBooking`), `internal/web/work_move.go` (`workMoveBookTime`, `workMoveBookTimeLogged`, `workMoveBookTimeHook`, `workMoveOutcome`, `WorkMoveWeb` und die Sammel-Antwort), `web/i18n/{en,mk,ro,tr}.json`
- Test: `internal/web/completion_timecheck_integration_test.go`, `internal/web/work_move_timecheck_integration_test.go`

**Interfaces:**
- Consumes: `Writer.Check`, `Create`, `Stop`, `Delete`, `Reopen`, `InTx`, `ErrNotRunning` (Aufgabe 2); `timeNote`, `timeWriteStatus` (Aufgabe 4).
- Produces:
  - `func (h *Handler) insertTimeEntryID(ctx context.Context, userID, refType, refID, desc string, start, end time.Time, pendingFrom, actor string) (string, error)` – `InTx` + `Create` (Strict, `ActorID` = actor); `insertTimeEntry` entfällt, falls nach Aufgabe 6 ohne Aufrufer.
  - `workMoveOutcome.timeNote string`; `workMoveBookTime` liefert `(timecheck.Result, error)`; `workMoveBookTimeHook` bekommt dieselbe Rückgabe.

Verhalten:
- Assistent, **vor** dem Verschieben auf dem Board und vor jedem Schreiben: `Check` für die eigene Zeit (bei `in.Minutes > 0`: `[start, end)`) und für jede Kollegin und jeden Kollegen (`[runStart oder start, jetzt bzw. end)`, `ActorID` = Person am Assistenten). Erste Ablehnung → 409 mit dem Satz (nennt bei Kolleginnen und Kollegen den Namen); nichts geschrieben, der Abschluss wartet.
- Laufende eigene Uhr: `Stop` (FitGap) statt `UPDATE`; `ErrNotRunning` → 409 „Inzwischen geändert – bitte die Seite neu laden.“ wie heute. Die Zeiten der Kolleginnen und Kollegen übernehmen die tatsächlich gebuchten Zeiten aus dem `Result`.
- Eigene Minuten und Kolleginnen/Kollegen: `insertTimeEntryID` (Strict). Kommt trotz Vorprüfung eine Ablehnung (Wettlauf), greift `fail()` wie heute: `completionUndoBooking` löscht über `Delete` und startet die Uhr über `Reopen` wieder; eine Ablehnung von `Reopen` wird wie heute nur protokolliert.
- Board: `workMoveBookTime` – laufende Uhr → `Stop`; sonst `Create` mit `[jetzt − minutes, jetzt)` und `Mode: FitGap`. `Skipped` ist **kein** Fehler: der Vorgang ist verschoben, `timeNote` sagt „Keine Zeit gebucht – …“; `Shortened` → „Gebucht wurden nur %d Minuten – …“. `WorkMoveWeb` hängt `timeNote` an `message`; die Sammel-Verschiebung nennt den Hinweis je Vorgang. `timeFailed` bleibt nur für echte Fehler.

- [ ] **Step 1: Tests schreiben** (`-tags integration`):
  - `TestCompletionColleagueOverlapWaits`: Kollegin hat schon 10:00–11:00, Assistent mit 60 min ab 10:00 und dieser Kollegin → 409, Text „Bei <Name> überschneidet sich die Zeit mit einer Buchung von …“; keine Zeitbuchung, keine Maßnahme, Status und Board-Spalte unverändert. Ohne die Kollegin in der Liste → gelingt.
  - `TestCompletionOwnOverlap`: eigene Minuten über eine eigene Buchung → 409 „… mit deiner Buchung …“, nichts gespeichert.
  - `TestCompletionStopsRunningClock`: laufende Uhr auf dem Vorgang → beendet, Abschluss gelingt (wie heute).
  - `TestCompletionUndoUsesWriter`: Maßnahme scheitert (vorhandener Test-Haken) → Zeiten gelöscht, Uhr läuft wieder.
  - `TestBoardFullGap` (keine andere Zeit) → 60 min gebucht; `TestBoardHalfGap` (laufende Zeit auf anderem Vorgang seit 30 min) → 30 min, Meldung enthält „Gebucht wurden nur 30 Minuten“; `TestBoardNoGap` (Buchung über die ganze Stunde) → verschoben, keine Zeitbuchung, Meldung „Keine Zeit gebucht – …“, kein Fehler im Protokoll.
  - Bestehende Tests `TestBoardMaintenanceFlowIntegration`, `completion_*`, `work_move_*` grün.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach „Verhalten“.
- [ ] **Step 4: Tests grün**, `go vet ./...`.
- [ ] **Step 5: Commit** „Zeit 1: Assistent prüft Zeiten vorab, Board kürzt auf die freie Lücke“.

### Task 7: Wächter – eine Schreibstelle

**Files:**
- Create: `internal/web/time_single_writer_test.go`
- Modify: alles, was der Wächter noch findet (erwartet: nichts mehr)

**Interfaces:**
- Consumes: alle vorigen Aufgaben.

- [ ] **Step 1: Test schreiben** `TestTimeEntriesSingleWriter` nach dem Muster von `TestMappingValueSingleWriter` (`internal/web/mapping_value_test.go`): Wurzeln `../../internal`, `../../cmd`, `../../pkg`; Testdateien ausgenommen; Muster `(?is)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+time_entries\b`; erlaubt nur Dateien unter `internal/core/timecheck/`; mindestens eine Fundstelle dort (sonst „stimmt das Suchmuster noch?“). Begründete Ausnahmen als Kommentar im Test, nicht als Eintrag: `internal/core/recmove` setzt nur `ref_type`/`ref_id` mit dem Tabellennamen aus `tables.go` (trifft das Muster nicht und löst den Auslöser nicht aus); `deploy/lab` liegt außerhalb der Wurzeln. Zweiter Test `TestWorkSessionsStartOnlyAtTerminal`: `(?is)INSERT\s+INTO\s+work_sessions\b` nur in `internal/web/terminal_zeit.go`.
- [ ] **Step 2: Test laufen lassen** – grün erwartet; jede Fundstelle außerhalb auf `timecheck` umstellen (Aufgabe nennen, aus der sie fehlte).
- [ ] **Step 3: Gegenprobe:** in einer Kopie eine Zeile `UPDATE time_entries SET ended_at = now()` in eine Datei unter `internal/web` setzen → Test rot; wieder entfernen.
- [ ] **Step 4: Commit** „Zeit 1: Wächter – time_entries nur über timecheck“.

### Task 8: Handbuch, Übersetzungen, Version, Abschluss

**Files:**
- Modify: `web/templates/help.gohtml` (Kapitel `id="time"`, `id="terminal"`), `web/i18n/{en,mk,ro,tr}.json` (fehlende Einträge anhängen), `VERSION`, `CHANGELOG.md`, `AGENTS.md`

- [ ] **Step 1: Handbuch** – Kapitel „Zeitbuchungen“: Kasten „Regeln beim Buchen“ (eine laufende Zeit je Person; „Zeit starten“ beendet die laufende Zeit, auch eine Arbeit am Terminal; Überschneidungen mit eigenen Buchungen sind nicht möglich, die Meldung nennt die andere Buchung; Ende vor Beginn und Zeiten mehr als 5 Minuten in der Zukunft gehen nicht; alte Überschneidungen bleiben stehen, geprüft wird beim Ändern der Zeit; vergessene Zeit über 18 h: 0 Minuten und Vermerk). „So geht's: Überschneidung beheben“ (`.hb-howto`/`.hb-steps`: Meldung lesen → andere Buchung in der Liste öffnen → Beginn oder Ende anpassen → erneut speichern). Absatz zum Assistenten: Zeit einer Kollegin oder eines Kollegen überschneidet sich → Zeit anpassen oder Person aus der Liste nehmen. Absatz zum Board: „1 h“ wird auf die freie Zeit gekürzt, sonst ohne Zeit verschoben. Kapitel „Anlagenterminal“, Teil Zeiterfassung: Arbeit beginnen beendet eine laufende Zeit der Zeiterfassung; beim Beenden wird nur die freie Zeit gebucht, die Meldung sagt es. `TestHelp*` grün.
- [ ] **Step 2: Version und Änderungsprotokoll**: `VERSION` 0.82.113; Eintrag `## [0.82.113] – 2026-12-05` mit `### Neu` (Zeitbuchungen werden beim Speichern geprüft: keine Überschneidung, kein Ende vor Beginn, nicht mehr als 5 Minuten in der Zukunft), `### Geändert` (Zeit starten beendet die laufende Zeit, auch die Arbeit am Terminal – und umgekehrt; Board und Terminal buchen nur die freie Zeit und sagen es; der Assistent nennt die Person, deren Zeit sich überschneidet), `### Behoben` (Zeit stoppen meldete Fehler nicht; über die Schnittstelle ging Ende vor Beginn; Fehlermeldungen beim Zeit starten zeigten Datenbanktext). `TestChangelogMatchesVersion` grün.
- [ ] **Step 3: Gesamtlauf** (Git Bash, Labor-Datenbank): `go vet ./...`, `go vet -tags integration ./...`, `go test ./...`, `go test -tags integration ./internal/core/timecheck ./internal/modules/timetracking ./internal/web ./pkg/database`. Bekannt rote Tests aus `AGENTS.md` nur nennen, nicht beheben.
- [ ] **Step 4: Browserprüfung lokal** (Server gegen die Labor-Datenbank, Edge über `playwright-core`, Fiori und Fluent, hell und dunkel, 390 und 1366 px, beide Rahmen): Zeiterfassung – Zeit starten bei laufender Zeit (Hinweis in der Statusleiste nach dem Neuladen), stoppen, manuell mit Überschneidung (Meldung im Fenster, nichts gebucht), bearbeiten mit Überschneidung; Fertigstellen-Assistent mit sich überschneidender Kollegin (Meldung, Abschluss wartet); Board „1 h“ mit halber Lücke (Meldung „Gebucht wurden nur …“); Terminal „Arbeit beenden“ mit belegter Zeit (Meldung `stop_kurz`). Kein Überlauf, keine Konsolenfehler; Testdaten danach entfernen.
- [ ] **Step 5: AGENTS.md**: neuen offenen Punkt mit der nächsten freien Nummer (heute wäre es 57 – vorher nachsehen, zwei Pakete kommen davor) „0.82.113 Zeit 1 – harte Regeln und eine Schreibstelle“: Entwurf, Plan, Migration 256, kein neues Recht, Festlegungen (Sperre `'zeit:'`, kein Auslöser an `work_sessions`, Kette bei mehreren laufenden Altzeiten, vergessene Zeit 0 min), Antworten auf die offenen Fragen, offen: Merge, Testverbund, 202. Dazu der Lesebefehl für 202 vor dem Einspielen (nur lesen, Anzahl Personen mit mehreren laufenden Zeiten und mit Zeiten über 18 h):
  `SELECT count(*) FILTER (WHERE n > 1) AS mehrere, count(*) FILTER (WHERE alt) AS vergessen FROM (SELECT user_id, count(*) n, bool_or(started_at < now() - interval '18 hours') alt FROM time_entries WHERE ended_at IS NULL GROUP BY user_id) x;`
- [ ] **Step 6: Commit** „Zeit 1 0.82.113: Handbuch, Änderungsprotokoll, Version“.

---

## Offene Fragen an den Anwender

1. **Mehrere laufende Zeiten einer Person aus der Zeit vor dem Update** (heute möglich): Vorschlag – das Update ändert nichts; beim nächsten Start oder Stopp dieser Person enden alle als Kette, jede ältere beim Beginn der nächsten (so, wie es die neue Regel von Anfang an getan hätte). Alternative: das Update beendet sie sofort auf dieselbe Weise.
2. **Vergessene Zeit, die beim Start einer neuen Zeit beendet wird** (läuft länger als 18 Stunden): Vorschlag – nicht mit der vollen Dauer buchen, sondern mit 0 Minuten und dem Vermerk „vergessen, Ende bitte nachtragen“; die Person sieht dazu eine Meldung (wie am Terminal bei vergessener Arbeit). Alternative: volle Dauer buchen wie beim heutigen Stopp. Ein Stopp von Hand bucht weiter die volle Dauer.
3. **Zweimal „Zeit starten“ auf denselben Vorgang**: Heute entstehen zwei laufende Zeiten. Vorschlag – die laufende Zeit bleibt, Meldung „Die Zeit läuft schon.“; nur ein anderer Vorgang beendet sie.

## Selbstprüfung

- Abdeckung des Entwurfs: 5.1 Auslöser (Aufgabe 1), Ablehnung als Satz mit 409 (Aufgaben 1–6), nur Neues und Geändertes (Aufgabe 1), Sperre je Person (Aufgaben 1, 2, 5); Folgen je Weg – Start beendet laufende Zeit (Aufgaben 2, 3, 5), Eingabewege zeigen die Ablehnung (Aufgaben 3, 4, 5, 6), Assistent nennt die Person und wartet (Aufgabe 6), Board und Terminal kürzen, Aktion scheitert nie an der Zeit (Aufgaben 5, 6); 5.2 Schreibstelle und Wächter (Aufgaben 2, 7); Abschnitt 11 Terminal-Arbeit (Aufgaben 1, 5), Schnittstelle (Aufgabe 3), KI-Zugang bucht nichts (kein Werkzeug – nichts zu tun); Abschnitt 10 Punkte 4, 5, 10 (Aufgaben 5, 6, 1). Werte, Tagessumme, Bestätigung, Genehmigung: bewusst nicht enthalten (Zeit 2), nur `Opts.Confirm/Reason`, `ConfirmNeeded`, `SetAfterWrite` als Andockstellen.
- Typen: `Result`, `Stopped`, `Opts`, `Entry`, `Change` in Aufgabe 2 festgelegt und in 3–6 gleich benutzt; `WorkStopper` liegt in `timetracking` (Aufgabe 3), die Funktion dazu in `web` (Aufgabe 5).
- Rechte: unverändert, kein neues Recht.
