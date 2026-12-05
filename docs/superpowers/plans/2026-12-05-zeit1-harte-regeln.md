# Zeit 1 – Harte Regeln und eine Schreibstelle – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die Datenbank lehnt unmögliche Zeitbuchungen ab (Ende vor Beginn, Zukunft, Überschneidung), und alle Wege schreiben `time_entries` nur noch über eine Stelle `internal/core/timecheck`, die vorher verständlich prüft, laufende Zeiten beendet und abgeleitete Zeiten auf die freie Lücke kürzt. Eine vergessene Zeit (länger als 18 Stunden), die ein neuer Start beendet, wird höchstens bis zur firmenweiten **Regelarbeitszeit je Tag** gebucht (Vorgabe 8 Stunden, einstellbar mit dem neuen Recht „Zeiterfassung verwalten“).

**Architecture:** Ein Auslöser an `time_entries` (Migration 257, vorläufig) ist die harte Grenze; er nimmt dieselbe Sperre je Person wie heute das Terminal (`'zeit:' || user_id`). Dieselbe Migration legt das Recht `timetracking.admin` an. Das neue Paket `internal/core/timecheck` ist die einzige Schreibstelle: Es sperrt die Person, liest die belegten Zeiten, prüft streng (gute Meldung) oder kürzt auf die Lücke und schreibt in der Transaktion des Aufrufers; die Regelarbeitszeit liest es über `timecheck.RegularDayMinutes` (Zeit 2 erweitert sie um Werte je Person). `timetracking.Service` (Zeiterfassung, Schnittstelle), Assistent, Board, Terminal und Anwesenheit rufen nur noch `timecheck`; ein Wächter-Test verbietet SQL daran vorbei.

**Tech Stack:** Go, chi, pgx v5, PostgreSQL (PL/pgSQL-Auslöser), html/template + htmx, Skripte in `web/static/ui/`.

**Spec:** `docs/superpowers/specs/2026-12-05-regelarbeitszeit-wochenende-design.md` – Abschnitt 7 Nr. 1, dazu 5.1, aus 5.2 nur die Schreibstelle und die Regelarbeitszeit je Tag (firmenweit), aus 5.5 das Recht `timetracking.admin`, aus 11 „Terminal-Arbeit“ und „KI-Zugang“, Abschnitte 9 und 10 und **Abschnitt 12 „Nachtrag 05.12.2026“** (vom Anwender am 05.12.2026 bestätigt). Warnschwelle, Höchstgrenzen, Werte je Person, Tagessumme, Bestätigung und Genehmigung sind Paket „Zeit 2“ und **nicht** Teil dieses Plans.

## Global Constraints

- Version **0.82.115 (vorläufig – beim Merge die nächste freie Korrekturversion)**: `VERSION` und oberster Eintrag `## [0.82.115] – 2026-12-05` in `CHANGELOG.md`. Migration **257 (vorläufig)** `257_time_hard_rules.up.sql`, eingetragen mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`. Stand bei Planung: auf `main` ist 255 die höchste (0.82.112); 0.82.113 mit Migration 256 (Bildschirmschoner) und 0.82.114 (Terminal-Assistent) sind im Bau – beim Merge umnummerieren (Dateiname, Prüfsumme, Texte in Plan, Handbuch, Änderungsprotokoll, AGENTS.md).
- **Ein neues Recht:** `timetracking.admin` „Zeiterfassung verwalten“ (Entwurf 5.5), Kategorie `Zeiterfassung` (steht schon in `permCategoryOrder`, `internal/web/rbac_guard.go`), mit Abteilungsebene; per Migration an alle Rollen und Einzelrechte, die `system.manage_roles` haben – in derselben Abteilung bzw. überall (Muster Migration 193). In der Standardverteilung ist das der Administrator. Als Bereichsadministrator-Recht schließt es über `rbac.AreaAdminKey` alle Rechte `timetracking.*` ein, heute also `timetracking.view_all` „Zeiten aller sehen, bearbeiten und löschen“. Die firmenweite Einstellung verlangt das Recht **überall** (`gateEverywhere`). Sonst behält jeder Weg seine heutigen Rechteprüfungen unverändert; `timecheck` prüft keine Rechte, nur Zeiten. `timetracking.approve` kommt erst mit Zeit 2.
- Harte Regeln wörtlich aus Entwurf 5.1: Ende vor Beginn abgelehnt; Beginn oder Ende **mehr als 5 Minuten** in der Zukunft abgelehnt; Überschneidung mit einer anderen Zeitbuchung derselben Person abgelehnt, eine laufende Buchung belegt ab ihrem Beginn; eine laufende Arbeit am Terminal (`work_sessions` ohne Ende) zählt wie eine laufende Buchung. Geprüft wird nur Neues und Geändertes; alte Überschneidungen bleiben stehen. Gleichzeitige Buchungen derselben Person laufen nacheinander (Sperre je Person im Auslöser).
- Zeiten sind halboffen `[Beginn, Ende)`: 10:00–11:00 und 11:00–12:00 überschneiden sich nicht. Eine leere Zeit (Ende = Beginn) und Altzeilen mit Ende vor Beginn belegen nichts. Unbestätigte Buchungen (`pending`) belegen wie bestätigte.
- Eine laufende Arbeit am Terminal, die länger als **18 Stunden** offen ist, gilt wie am Terminal als vergessen und belegt nichts (`timecheck.StaleAfter = 18 * time.Hour`, gleich `attStaleAfter` in `internal/web/terminal_zeit.go`). Vergessene Arbeit am Terminal wird wie heute ohne Zeitbuchung beendet (Entwurf 12).
- **Regelarbeitszeit je Tag** (Entwurf 12): firmenweit in `app_settings`, Schlüssel `time_regular_day_minutes` (Minuten), ohne Zeile oder unlesbar gilt die Vorgabe **480** (8 Stunden); Eingabe 1 bis 16 Stunden (60–960 Minuten), damit sie immer unter `StaleAfter` liegt. Gelesen wird sie nur über `timecheck.RegularDayMinutes(ctx, q, userID, day)`; Zeit 1 wertet `userID` und `day` nicht aus (Andockstelle für Werte je Person und Stichtag in Zeit 2). Die Migration legt keine Zeile an (Muster Archiv-Tage, `pkg/appsettings`).
- **Vergessene Zeit beim Start** (Entscheidung 2 des Anwenders): Endet eine laufende Zeit der Zeiterfassung über `StopRunning` (Start einer neuen Zeit, Start einer Arbeit am Terminal, Kette vor einem Stopp) und läge ihr Ende mehr als `StaleAfter` nach ihrem Beginn, wird sie höchstens bis **Beginn + Regelarbeitszeit** gebucht (wieder auf die freie Lücke gekürzt), der Rest entfällt; die Beschreibung bekommt den Vermerk `timecheck.StaleNote` = „vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen“, die Person bekommt eine Meldung. **Festlegung Claude:** über Mitternacht oder mehrere Tage wird **einmal** die Regelarbeitszeit ab Beginn gebucht, nicht je Kalendertag; maßgeblich ist der Wert beim Beenden. Ein **Stopp von Hand** (`Writer.Stop`, Zeiterfassung, Schnittstelle, Assistent, Board) bucht weiter die volle Dauer.
- Sperre je Person: `pg_advisory_xact_lock(hashtextextended('zeit:' || <user_id>::text, 0))` – dieselbe wie heute `zeitLock` (`internal/web/terminal_zeit.go`). **Regel für jeden Weg:** in einer Transaktion zuerst die Person sperren (`timecheck.Lock`), dann Zeilen von `time_entries` oder `work_sessions` mit `FOR UPDATE` lesen – nie umgekehrt (sonst Verklemmung mit dem Auslöser).
- Ablehnungen kommen als `*database.Refusal` (P0001 aus dem Auslöser über `database.Refused`, `pkg/database/refusal.go`; die Vorprüfung von `timecheck` baut selbst `&database.Refusal{Msg: …}`). Web: Antwort 409 mit dem Satz, im Text nie Wortlaut der Datenbank (`database.UserError`, `h.errText` in `internal/web/storage_edit.go`, `response.Fail`). Texte von `timecheck` und Auslöser nur deutsch (wie der Buchungskern, bekannte Grenze).
- Uhrzeiten in Meldungen in Ortszeit Europe/Berlin (`timecheck.Location`, Rückfall `time.Local`, wie die Variable `workLocation` in `internal/web/work_times.go`); der Auslöser rechnet fest mit `'Europe/Berlin'` (Testcontainer laufen in UTC).
- Dauer einer Buchung schreibt nur `timecheck`: `max(1, ganze Minuten)` bei Ende > Beginn, `0` bei Ende = Beginn, `NULL` solange sie läuft.
- Handbuch in Kapitel `id="time"` (Zeitbuchungen), `id="terminal"` (Anlagenterminal) und `id="admin"` (Administration, enthält `core-settings`) mit „So geht's“-Schritten; jede neue `tr(…)`/`pdhT(…)`/`{{t …}}`-Zeichenkette in `web/i18n/{en,mk,ro,tr}.json` **nur anhängen** (`TestI18nCatalogsComplete`); `CHANGELOG.md` je sichtbarer Änderung ein Satz.
- Oberfläche: Meldungen und **eine Karte „Zeiterfassung“ in den Core-Einstellungen** (Feld „Regelarbeitszeit je Tag“, wie die Karten „Rüstzeiten“ und „Stillstände“); keine neuen Seiten. Keine Vorlagen-Syntax in `web/static/ui/` (`TestUIFilesNoTemplateSyntax`), keine neuen festen Farben (`TestColorLiteralsRatchet`); beide Stile, hell und dunkel.
- Bestehende Tests, die jetzt am Auslöser scheitern, weil ihre Testdaten sich überschneiden oder in der Zukunft liegen: Testdaten anpassen, **nie** den Auslöser abschwächen; jede solche Anpassung im Commit nennen.
- Tests, die `app_settings` `time_regular_day_minutes` setzen: alten Zustand merken und in `t.Cleanup` wiederherstellen (Zeile löschen, wenn es vorher keine gab); nicht parallel.
- Tests: Git Bash mit Labor-Datenbank (`PDH_TEST_DSN`), Integrationstests mit `-tags integration`; je Aufgabe Test zuerst.

## Review Focus

1. **Vergessene laufende Zeit** (seit Tagen offen): Ein neuer Start bucht nicht Tage, sondern einmal höchstens die Regelarbeitszeit ab Beginn mit Vermerk und Meldung; auch über Mitternacht und über mehrere Tage nur einmal; ein Stopp von Hand bucht die volle Dauer; eine Handbuchung danach meldet klar „… mit deiner laufenden Zeit seit … – bitte sie zuerst beenden.“ – Tests in Aufgaben 3, 4 und 6.
2. **Mehrere laufende Altzeiten einer Person** (heute möglich): Start und Stopp scheitern nicht, nichts wird gelöscht, die Zeiten enden als Kette – Test in Aufgabe 3.
3. **Zeiten genau aneinander** (10:00–11:00, dann 11:00–12:00) und **über Mitternacht** (22:00–06:00 mit Datum in der Meldung) – Tests in Aufgaben 1 und 3.
4. **Doppelklick / zwei gleichzeitige Starts** derselben Person: genau eine laufende Zeit, keine 500, Meldung „Die Zeit läuft schon.“ – Test in Aufgabe 4.
5. **Altzeile mit negativer Dauer oder alter Überschneidung**: Text, Anlage oder Tätigkeit ändern geht; nur eine Zeitänderung wird geprüft – Test in Aufgabe 1.
6. **Neues Recht**: nur Rollen/Einzelrechte mit `system.manage_roles` bekommen `timetracking.admin` (gleiche Abteilung); das schließt `timetracking.view_all` ein – prüfen, ob dadurch jemand Zeiten sieht, der sie vorher nicht sah (in der Standardverteilung nicht: der Administrator hat beide). Speichern der Einstellung nur mit dem Recht überall – Tests in Aufgaben 1 und 2.

---

### Aufgabe 1: Auslöser und Recht in der Datenbank (Migration 257, vorläufig)

**Files:**
- Create: `migrations/257_time_hard_rules.up.sql` (Down-Datei nur, wenn die Nachbarn eine haben – sie haben keine), `internal/core/timecheck/lock.go`, `internal/core/timecheck/trigger_integration_test.go`, `internal/core/timecheck/lock_name_test.go`
- Modify: `migrations/checksums.txt`

**Interfaces:**
- Produces:
  - `const LockPrefix = "zeit:"`
  - `const StaleAfter = 18 * time.Hour`
  - `func Lock(ctx context.Context, tx pgx.Tx, userID string) error` – `SELECT pg_advisory_xact_lock(hashtextextended($1 || $2::text, 0))` mit `LockPrefix`, `userID`.
  - SQL-Funktionen `pdh_time_text(timestamptz) RETURNS text` und `pdh_time_hard_rules()`, Auslöser `trg_time_hard_rules`.
  - Recht `timetracking.admin` (Kategorie `Zeiterfassung`) samt Vergabe.

Entscheidung **kein Auslöser an `work_sessions`**: (1) nur das Terminal legt laufende Arbeit an, und zwar unter derselben Sperre, nachdem es laufende Zeiten beendet hat (Aufgabe 6; Wächter in Aufgabe 8 erlaubt `INSERT INTO work_sessions` nur in `terminal_zeit.go`); (2) die Zeitbuchung einer Arbeit entsteht erst beim Beenden und geht dann durch diesen Auslöser; (3) ein Auslöser beim Start würde eine Arbeit ablehnen, deren Zeit erst beim Beenden gekürzt werden soll – „eine Aktion scheitert nie nur an der Zeit“; (4) beendete Arbeit prüft „Anwesenheit korrigieren“ schon gegen andere Arbeit, ihre Zeitbuchung prüft dieser Auslöser.

Umgang mit Bestandsdaten (Entscheidung 1 des Anwenders): Die Migration legt nur Index, Funktionen, Auslöser und das Recht an und prüft keine vorhandene Zeile – sie kann an Altdaten nicht scheitern und ändert oder löscht keine Zeitbuchung. Mehrere laufende Zeiten einer Person, negative Dauern und Überschneidungen bleiben stehen; beim nächsten Start oder Stopp dieser Person enden mehrere laufende Zeiten als Kette (Aufgabe 3).

- [ ] **Step 1: Tests schreiben** (`//go:build integration`, Paket `timecheck`, Pool aus `PDH_TEST_DSN`, `database.RunMigrations(ctx, pool, "../../../migrations")`, Testpersonen und -zeilen wie in `internal/web/anlagenterminal_authz_integration_test.go` (`newATEnv`) anlegen, Aufräumen: erst `time_entries`/`work_sessions` der Personen, dann die Personen). Rohes SQL ist in Tests erlaubt:
  - `TestTriggerEndBeforeStart`: INSERT mit Ende 1 h vor Beginn → Fehler, `database.Refused(err)` ist `*database.Refusal` mit `Msg == "Das Ende liegt vor dem Beginn."`.
  - `TestTriggerFuture`: Beginn `now()+6 min` → Ablehnung `"Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."`; Ende `now()+4 min` → angenommen.
  - `TestTriggerOverlap`: vorhanden 10:00–11:00 (gestern, Ortszeit) → 10:30–11:30 abgelehnt, Text beginnt mit `"Die Zeit überschneidet sich mit einer anderen Buchung derselben Person von "` und enthält `"10:00"`; 11:00–12:00 angenommen (halboffen); 09:00–10:00 angenommen.
  - `TestTriggerRunningOccupies`: laufend seit gestern 08:00 → Buchung heute 07:00–07:30 abgelehnt (Text enthält `"laufenden Zeit derselben Person seit"`); gestern 07:00–08:00 angenommen; eine zweite laufende Zeit abgelehnt.
  - `TestTriggerWorkSession`: laufende `work_sessions` seit vor 1 h → Buchung vor 30 min bis jetzt abgelehnt (`"laufenden Arbeit am Terminal seit"`); dieselbe Arbeit mit Beginn vor 19 h → angenommen (vergessen); beendete Arbeit belegt nichts.
  - `TestTriggerOtherPersonFree`: gleiche Zeit für eine andere Person → angenommen.
  - `TestTriggerLegacyRowUntouched`: per `ALTER TABLE time_entries DISABLE TRIGGER trg_time_hard_rules` zwei sich überschneidende Zeilen und eine mit Ende vor Beginn anlegen, Auslöser wieder an (`ENABLE`); `UPDATE … SET description = 'x'`, `SET activity_id = NULL`, `SET infrastructure_id = NULL` und `SET started_at = started_at` an allen drei → angenommen; `SET ended_at = ended_at + interval '1 minute'` an einer überschneidenden → abgelehnt. (Test nicht parallel; `t.Cleanup` schaltet den Auslöser in jedem Fall wieder ein.)
  - `TestTriggerOvernightText`: vorhanden gestern 22:00 bis heute 02:00 → überschneidende Buchung; der Text nennt zwei Tage (`pdh_time_text` mit Wochentag und Datum).
  - `TestTriggerSerializesPerPerson`: zwei Transaktionen legen gleichzeitig (zwei Goroutinen, Start über einen Kanal, beide vor dem Commit) sich überschneidende Zeiten derselben Person an → genau ein Commit gelingt, die andere hat einen `*database.Refusal`; danach genau eine Zeile.
  - `TestTimeAdminPermission`: `permissions` hat `timetracking.admin` mit Kategorie `Zeiterfassung`; die Rolle `admin` hat es überall (`department_id IS NULL`), sofern sie `system.manage_roles` überall hat. Nur die Standardrollen prüfen (andere Tests legen Rollen nach der Migration an).
- [ ] **Step 2: Text-Tests** (ohne Tag, `lock_name_test.go`):
  - `TestTriggerLockName`: Die Migration enthält `"pg_advisory_xact_lock(hashtextextended('" + LockPrefix + "' ||"` und `"interval '18 hours'"`; `StaleAfter == 18*time.Hour`.
  - `TestTimeAdminGrantSQL`: Die Migration enthält `'timetracking.admin'`, `'system.manage_roles'`, `role_permissions` und `user_permissions` (Vergabe an Rollen **und** Einzelrechte, Abteilung übernommen).
- [ ] **Step 3: Tests laufen lassen** – rot (Migration fehlt).
- [ ] **Step 4: Migration schreiben** – genau dieses SQL (Kommentarkopf wie in Migration 250: Zweck, Bezug auf `timecheck`, „prüft nur Neues und Geändertes, ändert keine Bestandsdaten“; dazu Absatz zum Recht: „Zeiterfassung verwalten“, schließt als Bereichsadministrator `timetracking.view_all` ein, an alle mit `system.manage_roles` in derselben Abteilung, niemand verliert etwas – nur hinzufügend; die Regelarbeitszeit hat keine Zeile, die Vorgabe 8 Stunden steht im Programm):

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

-- Recht „Zeiterfassung verwalten“ (Entwurf 5.5, Nachtrag 12): an alle, die Rollen verwalten dürfen
INSERT INTO permissions (key, label, category) VALUES
    ('timetracking.admin', 'Zeiterfassung verwalten (Regelarbeitszeit; schließt alle Rechte der Zeiterfassung ein)', 'Zeiterfassung')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (rp.role_id) rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_roles'
  CROSS JOIN permissions p
 WHERE p.key = 'timetracking.admin'
 ORDER BY rp.role_id, rp.department_id NULLS FIRST
ON CONFLICT (role_id, permission_id) DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (up.user_id) up.user_id, p.id, true, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.manage_roles'
  CROSS JOIN permissions p
 WHERE p.key = 'timetracking.admin' AND up.granted
 ORDER BY up.user_id, up.department_id NULLS FIRST
ON CONFLICT (user_id, permission_id) DO NOTHING;
```

  Vor dem Schreiben an Migration 193 (`193_company_profile.up.sql`) prüfen, dass die Konflikt-Spalten `(role_id, permission_id)` bzw. `(user_id, permission_id)` noch die eindeutigen Schlüssel sind; sonst an den jetzigen Schlüssel anpassen. Checksumme eintragen. `lock.go` mit `LockPrefix`, `StaleAfter`, `Lock`.
- [ ] **Step 5: Tests grün** (`go test -tags integration ./internal/core/timecheck -run 'TestTrigger|TestTimeAdmin'`, `go test ./internal/core/timecheck ./pkg/database`), dazu die Rechte-Tests in `internal/web` (`go test ./internal/web -run 'Perm|Rbac|Help'`).
- [ ] **Step 6: Commit** „Zeit 1: harte Regeln als Auslöser an time_entries, Recht „Zeiterfassung verwalten“ (Migration 257)“.

### Aufgabe 2: Regelarbeitszeit je Tag (Speicherort, Lesefunktion, Feld)

**Files:**
- Create: `internal/core/timecheck/regular.go`, `internal/core/timecheck/regular_integration_test.go`, `internal/web/time_settings.go`, `internal/web/time_settings_test.go`, `internal/web/time_settings_integration_test.go`
- Modify: `pkg/appsettings/appsettings.go` (Schlüssel und Grenzen), `internal/web/handler.go` (Route `POST /core/settings/time-web` neben `/core/settings/downtime-web`), `internal/web/perm_gate.go` (`gateRules`), `internal/web/core_settings.go` (`CoreSettingsPageData`, `CoreSettingsPage`), `web/templates/core_settings.gohtml` (Karte `id="time"` nach der Karte `id="downtime"`), `web/i18n/{en,mk,ro,tr}.json`

**Interfaces:**
- Consumes: Recht `timetracking.admin` (Aufgabe 1).
- Produces:

```go
// pkg/appsettings
const (
    KeyTimeRegularDayMinutes     = "time_regular_day_minutes"
    DefaultTimeRegularDayMinutes = 480 // 8 Stunden
    MinTimeRegularDayMinutes     = 60
    MaxTimeRegularDayMinutes     = 960 // 16 Stunden – immer unter timecheck.StaleAfter
)

// internal/core/timecheck/regular.go
type Querier interface {
    Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
    QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// RegularDayMinutes: Regelarbeitszeit je Tag in Minuten für die Person am Tag day.
// Zeit 1: immer der Firmenwert (userID und day ohne Wirkung). Zeit 2 ergänzt hier
// Werte je Person („wie Firma“, eigener Wert, „aus“) und den Stichtag – die Signatur
// bleibt. Ohne Zeile oder unlesbar: DefaultTimeRegularDayMinutes; außerhalb der Grenzen:
// auf Min/Max gesetzt. Nur ein Datenbankfehler ist ein Fehler (in einer Transaktion
// bricht er sie ohnehin ab).
func RegularDayMinutes(ctx context.Context, q Querier, userID string, day time.Time) (int, error)

// internal/web/time_settings.go
const permTimeAdmin = "timetracking.admin"
var errRegularDayRange = errors.New("Die Regelarbeitszeit muss zwischen 1 und 16 Stunden liegen.")
func parseRegularDay(raw string) (int, error)       // "8", "7,5", "7.5", "7:30" → Minuten; sonst errRegularDayRange
func fmtRegularDay(min int) string                 // 450 → "7:30"
func (h *Handler) timeAdminEverywhere(r *http.Request) bool // Recht überall (h.rbac.Scope … all)
func (h *Handler) TimeSettingsWeb(w http.ResponseWriter, r *http.Request) // POST /core/settings/time-web
```

Verhalten:
- `TimeSettingsWeb`: ohne `timeAdminEverywhere` → 403; Feld `regular_day` über `parseRegularDay`; Fehler → Weiterleitung `/core/settings?notice=<Satz>#time` (Muster `DowntimeSettingsWeb`, `internal/web/archive_job.go`), nichts gespeichert; sonst `h.setUpdateSetting(ctx, appsettings.KeyTimeRegularDayMinutes, strconv.Itoa(min))` und Weiterleitung mit „Zeiterfassung: Einstellung gespeichert.“. Datenbankfehler → 500 mit allgemeinem Satz, Ursache ins Protokoll.
- `gateRules`: ``gr(wPost, permTimeAdmin, gateEverywhere, false, `^/core/settings/time-web$`)``.
- `CoreSettingsPageData`: `CanTimeAdmin bool`, `TimeRegularDay string` (formatiert über `fmtRegularDay(RegularDayMinutes(…))`). Die Seite selbst öffnet weiter nur mit `canManageRoles` (Bestand); die Karte erscheint nur mit `CanTimeAdmin`.
- Karte (Texte über `{{t …}}`, nur Variablen für Farben): Titel „Zeiterfassung: Regelarbeitszeit“; Hinweis „Gilt für alle. Läuft eine Zeit länger als 18 Stunden und wird durch den Start einer neuen Zeit beendet, wird sie nur bis zur Regelarbeitszeit gebucht und bekommt einen Vermerk.“; Feld „Regelarbeitszeit je Tag (Stunden, z. B. 8:00 oder 7,5)“ `name="regular_day"` `type="text"` `inputmode="decimal"` `required`; Taste über `icon-button` „Speichern“.

- [ ] **Step 1: Tests schreiben**
  - `time_settings_test.go` (ohne Tag): `TestParseRegularDay` (Tabelle: „8“→480, „7,5“→450, „7.5“→450, „7:30“→450, „ 16 “→960, „1“→60; „0,5“, „16:01“, „17“, „“, „abc“, „-3“ → `errRegularDayRange`); `TestFmtRegularDay` (480→„8:00“, 450→„7:30“); `TestTimeSettingsCardRender` (Seite `core_settings` mit `CanTimeAdmin` true: `action="/core/settings/time-web"`, `name="regular_day"`, Wert „8:00“, Anker `id="time"`; mit false: kein `time-web`); `TestTimeSettingsGateRule` (Regel für `POST /core/settings/time-web` mit `timetracking.admin` und `gateEverywhere`).
  - `regular_integration_test.go` (`-tags integration`, Zeile in `app_settings` merken und wiederherstellen, nicht parallel): ohne Zeile → 480; „450“ → 450; „x“ → 480; „5000“ → 960; „10“ → 60; zwei verschiedene Personen und Tage → derselbe Wert; Aufruf in einer Transaktion (`pgx.Tx` als `Querier`) geht.
  - `time_settings_integration_test.go` (`-tags integration`, `newATEnv(t)`): ohne Recht → 403, Wert unverändert; mit `timetracking.admin` nur in einer Abteilung → 403; mit dem Recht überall: „7:30“ → 303 auf `/core/settings?notice=…#time`, gespeichert „450“; „17“ → 303 mit dem Satz `errRegularDayRange`, Wert unverändert.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Bauen** nach den Interfaces; Texte in die vier Kataloge anhängen.
- [ ] **Step 4: Tests grün**, `go vet ./...`, `TestI18nCatalogsComplete`, `TestColorLiteralsRatchet`, `TestHelp*`.
- [ ] **Step 5: Commit** „Zeit 1: Regelarbeitszeit je Tag als firmenweite Einstellung (Vorgabe 8 Stunden)“.

### Aufgabe 3: Schreibstelle `internal/core/timecheck`

**Files:**
- Create: `internal/core/timecheck/timecheck.go` (Typen, `Writer`), `internal/core/timecheck/busy.go` (belegte Zeiten lesen, Vorprüfung, Meldungstexte), `internal/core/timecheck/gap.go` (Lücke), `internal/core/timecheck/attrs.go` (Anlage, Tätigkeit, Bestätigen), `internal/core/timecheck/gap_test.go`, `internal/core/timecheck/text_test.go`, `internal/core/timecheck/writer_integration_test.go`

**Interfaces:**
- Consumes: `Lock`, `LockPrefix`, `StaleAfter` (Aufgabe 1); `Querier`, `RegularDayMinutes` (Aufgabe 2).
- Produces (exakt so; spätere Aufgaben verlassen sich darauf):

```go
var Location *time.Location // Europe/Berlin, Rückfall time.Local

// StaleNote: Vermerk an einer vergessenen Zeit, die beim Beenden durch StopRunning
// nur bis zur Regelarbeitszeit gebucht wurde (Entwurf 12).
const StaleNote = "vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen"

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
    Work                 bool // laufende Arbeit am Terminal (gesetzt vom WorkStopper, Aufgabe 6)
    StartedAt, EndedAt   time.Time
    Minutes              int
    Shortened, Skipped   bool
    Stale                bool // vergessen (länger als StaleAfter): nur bis zur Regelarbeitszeit gebucht, Vermerk StaleNote
    Regular              int  // bei Stale: Regelarbeitszeit in Minuten, mit der gekappt wurde
    Detail               any  // frei für den Aufrufer (z. B. Verlauf am Terminal)
}

type Result struct {
    ID         string // "" = nichts gebucht (Skipped)
    StartedAt  time.Time
    EndedAt    *time.Time
    Minutes    int
    Shortened  bool // gekürzt auf die Lücke
    Skipped    bool // keine Lücke ≥ 1 min: nichts gebucht (bei Stop: mit 0 min beendet)
    Running    bool // StartWith: dieselbe Zeit lief schon, nichts geschrieben (Aufgabe 4)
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

type Execer interface {
    Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}
func SetActivity(ctx context.Context, q Execer, id, activityID string) error // SQL von setTimeActivityQ (internal/web/costcenters_web.go) unverändert
func SetInfra(ctx context.Context, q Execer, id, infraID string) error       // SQL von applyTimeInfraQ (internal/web/handler.go) unverändert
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
- **Stop** (Stopp von Hand): `at` vor Beginn oder mehr als 5 min in der Zukunft → `*database.Refusal` (gleiche Texte); sonst immer FitGap über die **volle Dauer** `[Beginn, at)` – keine Kappung auf die Regelarbeitszeit, auch nicht bei über 18 Stunden; ohne Lücke endet die Zeit mit Ende = Beginn (0 min, `Skipped`). Stop beendet vorher alle **älteren** laufenden Zeiten derselben Person als Kette (über StopRunning-Logik bis zum Beginn dieser Zeile, mit Kappung für jede vergessene ältere). Zeile läuft nicht (mehr) → `ErrNotRunning`.
- **StopRunning** (Entscheidungen 1 und 2 des Anwenders): alle laufenden Zeiten der Person, nach Beginn und Kennung sortiert; jede ältere endet beim Beginn der nächsten, die letzte bei `at` (nie vor ihrem Beginn) – das gewünschte Ende `e`. Liegt `e` mehr als `StaleAfter` nach dem Beginn `s` (vergessen): `reg := RegularDayMinutes(ctx, tx, userID, s)`, gewünschtes Ende wird `min(e, s + reg)`; die Beschreibung bekommt `StaleNote` (leer → nur `StaleNote`, sonst `Beschreibung + " – " + StaleNote`), `Stale = true`, `Regular = reg`. Danach jede Zeile mit FitGap auf `[s, gewünschtes Ende)`; ohne Lücke Ende = Beginn (0 min, `Skipped`, bei vergessenen auch mit Vermerk). **Festlegung Claude:** einmal die Regelarbeitszeit ab Beginn, nicht je Kalendertag; der Wert beim Beenden zählt.
- **Create:** `o.StopRunning` → zuerst `StopRunning(e.UserID, e.StartedAt)`, Ergebnis in `Result.Stopped`; dann Strict oder FitGap; FitGap ohne Lücke → `Result{Skipped: true}` ohne Fehler und ohne Zeile. `Minutes` setzt die Dauer.
- **Reopen** (nur für die Rücknahme im Assistenten): Ende auf NULL und Dauer auf `dur`, nur wenn das Ende noch `expectEnd` ist (±1 ms, wie heute in `completionUndoBooking`); Ablehnung des Auslösers geht als Fehler zurück.
- **Confirm:** `pending = false` für eine unbestätigte Zeile von `owner` (SQL von `TimeConfirmWeb`), mit `AfterWrite`; sonst `ErrNotFound`.

- [ ] **Step 1: Tests schreiben**
  - `gap_test.go` `TestLatestGap` (Tabelle, Zeiten in Minuten ab 0, gewünscht `[0,60)`): frei → `[0,60)`; belegt `[30,∞)` → `[0,30)` (halbe Lücke, gekürzt); belegt `[0,60)` → keine; belegt `[10,20)` und `[40,50)` → `[50,60)`; belegt `[50,60)` → `[0,50)`; belegt `[59.5,60)` (30 s) → `[0,59.5)`; frei nur `[0,0.5)` → keine (unter 1 min); belegt endet genau bei 0 → `[0,60)`.
  - `text_test.go` `TestSpanText`: gleicher Tag → `"Sa 05.12. 10:00 bis 11:30"`; über Mitternacht → `"Fr 04.12. 22:00 bis Sa 05.12. 06:00"`; Ortszeit auch bei `time.UTC`-Eingabe. `TestMinutes`: nil, 0, 1 (bei 30 s), 90. `TestStaleDescription`: leer → `StaleNote`; „Wartung Presse“ → „Wartung Presse – vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen“.
  - `writer_integration_test.go` (`-tags integration`):
    - `TestCreateStrictOwnText` / `TestCreateStrictOtherPersonText`: Überschneidung → `*database.Refusal` mit den Texten oben (eigene: „deiner Buchung von …“; mit `ActorID` einer anderen Person: „Bei T U … überschneidet sich …“); keine neue Zeile.
    - `TestCreateFitGap`: volle Lücke (keine Belegung) → 60 min; halbe Lücke (laufende Zeit seit 30 min) → 30 min, `Shortened`; keine Lücke (Buchung über die ganze Stunde) → `Skipped`, kein Fehler, keine Zeile.
    - `TestStartStopsRunning`: laufend seit 1 h, `Create(…, Opts{StopRunning: true})` mit Beginn jetzt → alte endet jetzt (60 min), neue läuft, `Result.Stopped` hat einen Eintrag, `Stale` false.
    - `TestStopRunningChain` (Altdaten, Auslöser kurz aus wie in Aufgabe 1): drei laufende Zeiten seit 08:00, 09:00, 10:00 (heute, vor jetzt) → `StopRunning(at=jetzt)` beendet 08:00–09:00, 09:00–10:00, 10:00–jetzt; nichts gelöscht.
    - `TestStopRunningStaleRegular`: Regelarbeitszeit 7:30 (`app_settings` = „450“), laufend seit 3 Tagen 07:00 (Ortszeit) → Ende = Beginn + 7:30, Dauer 450, Beschreibung endet auf `StaleNote`, `Stale`, `Regular == 450`, kein Fehler.
    - `TestStopRunningStaleDefault`: keine Zeile in `app_settings` → 480 Minuten.
    - `TestStopRunningStaleOvernightOnce`: laufend seit vorgestern 22:00 (über zwei Mitternächte) → genau einmal 480 Minuten ab 22:00, nicht 480 je Tag.
    - `TestStopRunningStaleNoGap` (Auslöser kurz aus): vergessene Zeit seit 2 Tagen 08:00, Altzeile über `[08:00, 16:00)` desselben Tages → Ende = Beginn, Dauer 0, `Skipped`, `Stale`, Vermerk.
    - `TestStopRunningStaleChain`: zwei laufende Altzeiten, die ältere 20 h vor der jüngeren begonnen → die ältere bekommt höchstens die Regelarbeitszeit mit Vermerk, die jüngere endet bei `at`.
    - `TestStopManualFullDuration`: laufend seit 20 h, `Stop` von Hand → volle Dauer (rund 1200 min), `Stale` nicht gesetzt, kein Vermerk.
    - `TestStopFitGap`: laufend seit 09:00, Altzeile 09:30–09:45 (Auslöser kurz aus) → Stop um 10:00 bucht 09:45–10:00 (`Shortened`); ohne Lücke → 0 min, `Skipped`, Zeile läuft nicht mehr.
    - `TestChangeLegacyNoTimeChange`: Altzeile mit Ende vor Beginn, `Change` mit denselben Zeiten und neuem Text → angenommen.
    - `TestWriterRace`: zwei Goroutinen `InTx` + `Create` (Strict, gleiche Person, gleiche Zeit) → genau eine gelingt, die andere `*database.Refusal`.
    - `TestCheckMatchesTrigger`: Tabelle aus den Fällen von Aufgabe 1; für jeden Fall liefern `Check` und ein rohes INSERT dasselbe Urteil (beide angenommen oder beide abgelehnt).
    - `TestAfterWriteCalled`: aufnehmender Haken; `Create`, `Change`, `Stop`, `Delete`, `Confirm` rufen ihn je einmal mit der Person und einem Zeitraum, der alte und neue Zeit umfasst; ohne Haken läuft alles wie sonst.
    - `TestOwnerGuard`: `Change`/`Stop`/`Delete` mit fremdem `owner` → `ErrNotFound`, nichts geändert.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Paket bauen** nach den Signaturen und Festlegungen oben. `Check` und die Vorprüfung in `Create`/`Change` teilen dieselbe Abfrage der belegten Zeiten (`busy.go`). `Create` und `Change` schreiben `duration_min` über `Minutes`. `StopRunning` liest die Regelarbeitszeit nur, wenn eine Zeile vergessen ist.
- [ ] **Step 4: Tests grün** (`go test ./internal/core/timecheck`, `go test -tags integration ./internal/core/timecheck`), `go vet ./...`.
- [ ] **Step 5: Commit** „Zeit 1: Schreibstelle timecheck (Vorprüfung, laufende Zeit beenden, Kürzen auf die Lücke, vergessene Zeit bis zur Regelarbeitszeit)“.

### Aufgabe 4: Zeiterfassungs-Modul und Schnittstelle `/api/v1/time`

**Files:**
- Modify: `internal/modules/timetracking/timetracking.go` (SQL von `Repository.Create`, `Stop`, `Update`, `Delete` entfernen; Service über `timecheck.Writer`; Handler `Start`, `Stop`, `Delete`), `cmd/server/main.go` (nur falls die Verdrahtung es braucht), `internal/web/handler.go` (`NewHandler`: Stopper anmelden, neben `tt.SetRecordGuard(h.recordWritable)`)
- Test: `internal/modules/timetracking/service_integration_test.go`, `internal/web/time_api_integration_test.go`

**Interfaces:**
- Consumes: Aufgabe 3 (`New`, `InTx`, `Create`, `Stop`, `Change`, `Delete`, `StopRunning`, `Result`, `Stopped`, `ErrNotFound`, `ErrNotRunning`).
- Produces:
  - `func (s *Service) Writer() *timecheck.Writer` – in `NewService` aus dem Pool des Repository erzeugt (Signatur `NewService(repo *Repository)` bleibt).
  - `type WorkStopper func(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (stopped *timecheck.Stopped, afterCommit func(), err error)`
  - `func (s *Service) SetWorkStopper(f WorkStopper)` – angemeldet in `web.NewHandler` (Aufgabe 6 liefert die Funktion `h.workStopForStart`).
  - `func (s *Service) StartWith(ctx context.Context, in *CreateEntryInput, userID string, o timecheck.Opts) (*TimeEntry, timecheck.Result, error)` – Archivprüfung wie heute; `in.EndedAt == nil` (Start): in einer Transaktion `Lock`, gleiche laufende Zeit (gleiche Person, `ref_type`, `ref_id`, `target_kind`) vorhanden → diese zurück, `Result.ID` = ihre Kennung, `Result.Running = true`, nichts geschrieben, nichts beendet (Entscheidung 4: „Die Zeit läuft schon.“); sonst `StopRunning` (vergessene Zeiten nur bis zur Regelarbeitszeit, Aufgabe 3), dann WorkStopper (falls angemeldet, Ergebnis an `Result.Stopped` anhängen, `afterCommit` nach dem Commit), dann `Create` (Strict). Mit `EndedAt` (manuell): nur `Create` (Strict).
  - `Start` ruft `StartWith` mit leeren `Opts` und verwirft das Ergebnis.
  - `func (s *Service) StopWith(ctx context.Context, id, userID string, at time.Time) (timecheck.Result, error)` – `Writer.Stop`, volle Dauer; `Stop` ruft sie.
  - `Update` und `Delete` laufen über `Change` bzw. `Delete` (owner = `userID`, bei `isAdmin` leer). `timecheck.ErrNotFound` → `ErrEntryNotFound`.
  - Schnittstelle: `POST /` → 409 bei `*database.Refusal` (über `response.Fail`), sonst wie bisher 201; laufende Zeit gleicher Art → 200 mit der laufenden und `"notice":"Die Zeit läuft schon."`. Beendete vergessene Zeiten nennt die Antwort in `"stopped":[{"id":…,"minutes":N,"stale":true}]`. `POST /{id}/stop` → 404 bei `ErrNotFound`, 409 bei `ErrNotRunning` und Ablehnung; Antwort `{"status":"gestoppt","minutes":N,"shortened":bool,"skipped":bool}`. `DELETE /{id}` unverändert in der Wirkung. Kein Weg gibt mehr `err.Error()` einer Datenbank aus.

- [ ] **Step 1: Tests schreiben**
  - Modul (`-tags integration`): `TestServiceStartStopsRunning` (Start auf Vorgang B bei laufender Zeit auf A → A beendet, B läuft, `Result.Stopped[0].ID` = A); `TestServiceStartTwiceSameRef` (zweimal Start auf A, auch gleichzeitig in zwei Goroutinen → genau eine laufende Zeile, kein Fehler, der zweite Aufruf hat `Result.Running`); `TestServiceManualOverlap` (manuell über eine vorhandene Buchung → `*database.Refusal`); `TestServiceStopReturnsResult`; `TestServiceStartStaleRunning` (laufend seit 3 Tagen, neuer Start → alte mit Regelarbeitszeit 480 min und Vermerk `StaleNote`, `Stopped[0].Stale`, `Stopped[0].Minutes == 480`); `TestServiceStopStaleFull` (dieselbe vergessene Zeit über `StopWith` → volle Dauer, kein Vermerk).
  - Schnittstelle (`internal/web`, `newATEnv(t)`, Router über `timetracking.Handler.Routes`): POST mit Ende vor Beginn → 409, Text `"Das Ende liegt vor dem Beginn."`, kein `SQLSTATE` im Text; POST in der Zukunft → 409; Überschneidung → 409 mit „deiner Buchung von …“; POST ohne Ende bei laufender Zeit → alte beendet, 201; POST ohne Ende auf dieselbe laufende Zeit → 200 mit `notice`; Stop einer fremden Zeit → 404; Stop zweimal → 409; Antwort des Stopps hat `minutes`.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach den Interfaces. `calcDuration` entfällt (Dauer kommt aus `timecheck.Minutes`). In `NewHandler`: `tt.SetWorkStopper(h.workStopForStart)` – bis Aufgabe 6 als Funktion, die `nil, nil, nil` liefert (in Aufgabe 6 ersetzt).
- [ ] **Step 4: Tests grün**, `go vet ./...`, bestehende Tests der Zeiterfassung (`go test -tags integration ./internal/web -run 'Time|Zeit'`) grün; nötige Anpassungen der Testdaten im Commit nennen.
- [ ] **Step 5: Commit** „Zeit 1: Zeiterfassung und Schnittstelle schreiben über timecheck“.

### Aufgabe 5: Zeiterfassung in der Oberfläche

**Files:**
- Create: `internal/web/time_write.go` (Hilfen der Web-Schicht)
- Modify: `internal/web/handler.go` (`TimeStartWeb`, `TimeStopWeb`, `TimeManualWeb`, `TimeEditWeb`, `TimeDeleteWeb`, `deleteTimeEntry`, `FaultStartTime`, `TicketStartTime`, `applyTimeInfraQ` → `timecheck.SetInfra`), `internal/web/tasks_handler.go` (`TaskStartTime`), `internal/web/api_guard.go` (`apiTimeDeleteOther`), `internal/web/completion.go` (nur `TimeConfirmWeb` → `Confirm`), `internal/web/costcenters_web.go` (`setTimeActivityQ` → `timecheck.SetActivity`, Aufrufer behalten ihren Namen oder rufen direkt), `web/static/ui/pdh-app.js`, `web/static/ui/pdh-frame.js`, `internal/web/testdata/status_dom.js`, `web/i18n/{en,mk,ro,tr}.json`
- Test: `internal/web/time_write_integration_test.go`, `internal/web/time_write_test.go`, bestehender Skripttest zu `status_dom.js`

**Interfaces:**
- Consumes: Aufgaben 3 und 4 (`StartWith`, `StopWith`, `Writer()`, `Change`, `Delete`, `Confirm`, `SetActivity`, `SetInfra`, `Lock`, `Result.Running`, `Stopped.Stale`, `Stopped.Regular`).
- Produces:
  - `func (h *Handler) timeWriter() *timecheck.Writer` – `h.time.Writer()`, ohne `h.time` (nur Tests) `timecheck.New(h.db)`.
  - `func timeWriteStatus(err error) int` – `*database.Refusal` und `*timecheck.ConfirmNeeded` → 409, `ErrNotFound` → 404, `ErrNotRunning` → 409, sonst 500.
  - `func timeNote(lang string, res timecheck.Result) string` – Hinweise (unten), mehrere mit Leerzeichen verbunden, `""` ohne.
  - `func setNoticeHead(w http.ResponseWriter, msg string)` – Kopfzeile `X-PDH-Notice` (`url.PathEscape`, höchstens 300 Zeichen, wie `setErrHead` in `internal/web/storage_edit.go`).
  - `func timeOptsFromForm(r *http.Request, actor string) timecheck.Opts` – `ActorID`, dazu `Confirm` (`confirm=1`) und `Reason` für Zeit 2 (heute schickt keine Seite sie).

Hinweistexte (`tr`, wörtlich; in die vier Kataloge anhängen):
`"Die laufende Zeit „%s“ wurde beendet."`, `"Die laufende Arbeit am Terminal „%s“ wurde beendet."`, `"Die Zeit „%s“ lief seit %s und war vergessen – gebucht wurden nur %s bis zur Regelarbeitszeit. Bitte das Ende nachtragen."` (zweites `%s` = `at(Beginn)`, drittes = `fmtHours(Minutes)` aus `internal/web/dashboard_widgets.go`, z. B. „8:00 h“), `"Die Zeit „%s“ lief seit %s und war vergessen – es wurde keine Zeit gebucht, die Zeit war schon anders gebucht. Bitte das Ende nachtragen."` (vergessen und `Skipped`), `"Gebucht wurden nur %d Minuten – davor war die Zeit schon gebucht."`, `"Keine Zeit gebucht – die Zeit war schon anders gebucht."`, `"Die Zeit läuft schon."`

Verhalten je Weg:
- `TimeStartWeb`, `FaultStartTime`, `TicketStartTime`, `TaskStartTime`: `StartWith`; Ablehnung → Status aus `timeWriteStatus`, Text über `h.errText` (die Fragmente von Störung/Ticket/Aufgabe zeigen den Satz statt `"Fehler: " + err.Error()`); Erfolg mit Hinweis → `setNoticeHead` (und im Fragment als Zusatzsatz); `Result.Running` → Hinweis „Die Zeit läuft schon.“, Status wie ein erfolgreicher Start.
- `TimeStopWeb`: Fehler nicht mehr verschlucken (404/409 mit Satz); Hinweis bei `Shortened`/`Skipped`; volle Dauer auch bei vergessener Zeit.
- `TimeManualWeb`: Prüfung „Ende nach Beginn“ bleibt; `StartWith` mit `EndedAt`; Ablehnung 409 mit Satz.
- `TimeEditWeb` (mit Datenbank): **vor** `readTimeEntryCur(…, true)` `timecheck.Lock(ctx, tx, cur.UserID)`; das `UPDATE` wird `Change(ctx, tx, entryID, "", timecheck.Change{…}, timeOptsFromForm(r, u.ID))`; Ablehnung → `fail(409, Satz)`. Anlage über `timecheck.SetInfra`, Tätigkeit über `timecheck.SetActivity`. Ohne Datenbank (Tests) bleibt `h.time.Update`.
- `TimeDeleteWeb`, `apiTimeDeleteOther`: immer in einer Transaktion: `Lock(cur.UserID)`, dann die heutige Bedingung von `deleteTimeEntry` als `SELECT 1 FROM time_entries te WHERE … FOR UPDATE`, dann `Delete(ctx, tx, id, "")`. `deleteTimeEntry` (heute `func deleteTimeEntry(…)` ohne Empfänger in `internal/web/handler.go`) bekommt die Signatur `deleteTimeEntry(ctx context.Context, w *timecheck.Writer, tx pgx.Tx, id string, cur timeEntryCur, depts string, need bool) (bool, error)`.
- `TimeConfirmWeb`: `Confirm(ctx, tx, id, u.ID)` in `InTx`.
- Statusleiste: `pdh-app.js` – im Fetch-Wrapper und in `htmx:afterRequest` bei erfolgreicher Antwort mit `X-PDH-Notice`: `setGlobalStatus('ok', text)` und `sessionStorage['pdh_frame_note'] = text` (gleiche Dekodierung und Filter wie `pdhErrText`: kein HTML, kein `SQLSTATE`). Das Lesen von `pdh_frame_note` nach dem Neuladen zieht aus `pdh-frame.js` nach `pdh-app.js` um (beide Rahmen laden `pdh-app.js`); `timePost` in `pdh-frame.js` nimmt den Text der Kopfzeile statt `okMsg`, wenn vorhanden.

- [ ] **Step 1: Tests schreiben** (`-tags integration`, `newATEnv(t)`, Handler wie in `time_edit_scope_integration_test.go`):
  - `time_write_test.go` (ohne Tag) `TestTimeNote`: je ein `Result` mit beendeter Zeit, beendeter Terminal-Arbeit, vergessener Zeit (450 min → „… gebucht wurden nur 7:30 h bis zur Regelarbeitszeit …“), vergessener Zeit ohne Lücke, `Shortened`, `Skipped`, `Running`, leer → `""`.
  - `TestTimeStartWebStopsRunning`: Start bei laufender Zeit → 204, Kopfzeile `X-PDH-Notice` dekodiert = „Die laufende Zeit „…“ wurde beendet.“
  - `TestTimeStartWebStaleRegular`: laufend seit 3 Tagen, Start einer neuen Zeit → 204, Hinweis enthält „gebucht wurden nur 8:00 h bis zur Regelarbeitszeit“; die alte Zeile hat 480 Minuten und den Vermerk.
  - `TestTimeStartWebTwice`: zweimal Start auf denselben Vorgang → eine laufende Zeile, Hinweis „Die Zeit läuft schon.“
  - `TestTimeManualWebOverlap`: Überschneidung → 409, Text „Die Zeit überschneidet sich mit deiner Buchung von …“, keine neue Zeile; Zukunft → 409.
  - `TestTimeEditWebOverlap`: Ende einer eigenen Buchung in eine andere hineinziehen → 409, Satz im Fragment, Zeile unverändert; nur Text einer Altzeile mit Ende vor Beginn ändern → 200 „Gespeichert“.
  - `TestTimeEditWebOtherPersonText`: Bearbeiter mit `timetracking.view_all` ändert fremde Zeit in eine Überschneidung → Satz „Bei <Name> überschneidet sich …“.
  - `TestTimeStopWebReportsError`: Stopp einer fremden Zeit → 404 statt still „Zeit gestoppt“.
  - `TestTimeRefusalNeverDatabaseText`: für jeden Weg dieser Aufgabe enthält der Antworttext weder `SQLSTATE` noch `ERROR:` noch `pdh_time_hard_rules`.
  - `TestFaultStartTimeShowsSentence`: Ablehnung im Fragment ohne „Fehler: “ + Datenbanktext.
  - Bestehende Tests `TestTimeEdit*`, `TestTimeDelete*`, `TestAPIV1*Time*`, `zeit_ziele*`, `archive_guard*` bleiben grün.
  - `status_dom.js`: Zeile „200 mit X-PDH-Notice“ → `ok | <Text>`; „200 mit Datenbanktext in X-PDH-Notice“ → kein Text.
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach „Verhalten je Weg“.
- [ ] **Step 4: Tests grün**, `go vet ./...`, `TestI18nCatalogsComplete`, `TestUIFilesNoTemplateSyntax`, Skripttests.
- [ ] **Step 5: Commit** „Zeit 1: Zeiterfassung meldet Ablehnungen, beendete und vergessene Zeiten“.

### Aufgabe 6: Terminal und Anwesenheit

**Files:**
- Modify: `internal/web/terminal_zeit.go` (`zeitLock` → `timecheck.Lock`; `attStaleAfter = timecheck.StaleAfter`; `workStopTx`; `zeitWorkStart`; `zeitBook`; `zeitWorkStop`; `zeitNotices`; neue `workStopForStart`), `internal/web/attendance.go` (`attWorkChange`), `internal/web/handler.go` (`NewHandler`: echten Stopper anmelden), `web/i18n/{en,mk,ro,tr}.json`
- Test: `internal/web/terminal_zeit_timecheck_integration_test.go`

**Interfaces:**
- Consumes: `Lock`, `StaleAfter` (Aufgabe 1); `Writer.Create` (FitGap), `StopRunning`, `Change`, `Delete`, `SetActivity`, `Stopped.Stale` (Aufgabe 3); `Service.SetWorkStopper`, `WorkStopper` (Aufgabe 4).
- Produces:
  - `func (h *Handler) workStopForStart(ctx context.Context, tx pgx.Tx, userID string, at time.Time) (*timecheck.Stopped, func(), error)` – ruft `workStopTx`; `afterCommit` schreibt `zeitStoppedHistory` (Ort „PDH“, Buchender = Person); `Stopped.Work = true`, `Title` = Titel der Arbeit.
  - `zeitStopped` (heute `RefType, RefID, Title, Via, Name string; Minutes int; Infra string; Forgotten bool`) bekommt `Shortened, NoTime bool` (gebuchte Minuten in `Minutes`).
  - Neue Codes in `zeitNotices` (wörtlich, auch in den Katalogen): `"stop_kurz": "Arbeit beendet – gebucht wurde nur die freie Zeit, davor war schon gebucht."`, `"stop_ohne": "Arbeit beendet – ohne Zeitbuchung, die Zeit war schon anders gebucht."`, `"gehen_kurz"`, `"gehen_ohne"`, `"pause_kurz"`, `"pause_ohne"`, `"wechsel_kurz"`, `"wechsel_ohne"` (gleicher Satz mit „Gehen gebucht – …“, „Pause Beginn gebucht – …“, „Arbeit begonnen – die vorherige Arbeit …“), `"start_zeit": "Arbeit begonnen – die laufende Zeit in der Zeiterfassung wurde beendet."`, `"start_zeit_vergessen": "Arbeit begonnen – die vergessene Zeit in der Zeiterfassung wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen."`.

Verhalten:
- `workStopTx`: Reihenfolge umdrehen – **zuerst** `UPDATE work_sessions SET ended_at = …` (sonst belegt die eigene laufende Arbeit ihre eigene Zeitbuchung), dann `Writer.Create(tx, Entry{…}, Opts{Mode: FitGap})` mit denselben Feldern wie heute (Zeit ohne Vorgang mit `TargetKind`, `ITAssetID`; danach `timecheck.SetActivity`), dann `time_entry_id` setzen (bei `Skipped` NULL). Vergessene Arbeit (> 18 h) wie heute ohne Zeitbuchung (Entwurf 12: keine Kappung auf die Regelarbeitszeit für Terminal-Arbeit).
- `zeitWorkStart`: nach `Lock` und vor `workStopTx`: `StopRunning(ctx, tx, p.ID, now)` (laufende Zeit der Zeiterfassung endet, vergessene nur bis zur Regelarbeitszeit); Meldung `start_zeit_vergessen`, wenn eine beendete Zeit `Stale` ist, sonst `start_zeit`, wenn etwas beendet wurde.
- `zeitBook`, `zeitWorkStop`, `TerminalZeitBuchen`, `TerminalZeitArbeitStop`, `TerminalZeitArbeitStart`: Code mit `_kurz`/`_ohne` aus `zeitStopped` wählen. Eine Aktion scheitert nie an der Zeit.
- `attWorkChange`: direkt nach `Begin` `timecheck.Lock(ctx, tx, owner)` (vor `FOR UPDATE OF w`); Zeitbuchung ändern über `Change` (owner `""`, `ActorID` = Bearbeiter), anlegen über `Create` (Strict), löschen über `Delete`; Ablehnung (`*database.Refusal`) → `h.attFail(w, r, Satz)`, nichts gespeichert.
- `NewHandler`: `tt.SetWorkStopper(h.workStopForStart)` (ersetzt den Platzhalter aus Aufgabe 4).

- [ ] **Step 1: Tests schreiben** (`-tags integration`, Umgebung wie `newZeitEnv` in `terminal_zeit_integration_test.go`):
  - `TestTerminalStartEndsTimeEntry`: laufende Zeit in der Zeiterfassung, Arbeit am Terminal beginnen → Zeit beendet, Arbeit läuft, Hinweis `start_zeit`.
  - `TestTerminalStartEndsStaleTimeEntry`: laufende Zeit seit 2 Tagen, Arbeit am Terminal beginnen → Zeit mit 480 Minuten und Vermerk beendet, Arbeit läuft, Hinweis `start_zeit_vergessen`.
  - `TestTimeStartEndsTerminalWork`: laufende Arbeit am Terminal, `Service.StartWith` → Arbeit beendet **mit** Zeitbuchung, neue Zeit läuft, `Result.Stopped` hat `Work`; Verlauf am Vorgang „Arbeitszeit am Terminal erfasst“ nach dem Commit.
  - `TestTerminalStopFitGap`: Arbeit seit 60 min, Handbuchung über die letzten 20 min (vor Beginn der Arbeit angelegt, z. B. mit Ende bis 4 min in der Zukunft, oder Auslöser kurz aus) → Stopp bucht 40 min, Code `stop_kurz`; ganze Zeit belegt → keine Zeitbuchung, `time_entry_id` NULL, Code `stop_ohne`, Antwort 303 wie heute.
  - `TestTerminalGehenFitGap`: wie oben über „Gehen“ → `gehen_kurz`.
  - `TestAttendanceWorkEditOverlap`: beendete Arbeit so ändern, dass ihre Zeitbuchung eine andere Buchung der Person überschneidet → Seite mit dem Satz, nichts geändert; ohne Überschneidung → gespeichert wie heute.
  - `TestAttendanceLockOrder`: gleichzeitig `attWorkChange` und `zeitWorkStop` derselben Person (je 20 Durchläufe) → kein „deadlock detected“.
  - Bestehende Terminal- und Anwesenheitstests bleiben grün (auch vergessene Terminal-Arbeit ohne Zeitbuchung).
- [ ] **Step 2: Tests laufen lassen** – rot.
- [ ] **Step 3: Umbauen** nach „Verhalten“.
- [ ] **Step 4: Tests grün**, `go vet ./...`, `TestI18nCatalogsComplete`.
- [ ] **Step 5: Commit** „Zeit 1: Terminal und Anwesenheit über timecheck, Start beendet die laufende Zeit gegenseitig“.

### Aufgabe 7: Fertigstellen-Assistent und Board

**Files:**
- Modify: `internal/web/completion.go` (`CompletionWeb`, `insertTimeEntryID`, `insertTimeEntry`, `completionUndoBooking`), `internal/web/work_move.go` (`workMoveBookTime`, `workMoveBookTimeLogged`, die Testhaken-Variable `workMoveBookTimeHook`, `workMoveOutcome`, `WorkMoveWeb` und die Sammel-Antwort), `web/i18n/{en,mk,ro,tr}.json`
- Test: `internal/web/completion_timecheck_integration_test.go`, `internal/web/work_move_timecheck_integration_test.go`

**Interfaces:**
- Consumes: `Writer.Check`, `Create`, `Stop`, `Delete`, `Reopen`, `InTx`, `ErrNotRunning` (Aufgabe 3); `timeNote`, `timeWriteStatus` (Aufgabe 5).
- Produces:
  - `func (h *Handler) insertTimeEntryID(ctx context.Context, userID, refType, refID, desc string, start, end time.Time, pendingFrom, actor string) (string, error)` – `InTx` + `Create` (Strict, `ActorID` = actor); `insertTimeEntry` entfällt, falls nach Aufgabe 7 ohne Aufrufer.
  - `workMoveOutcome.timeNote string`; `workMoveBookTime` liefert `(timecheck.Result, error)`; `workMoveBookTimeHook` bekommt dieselbe Rückgabe (auch in `work_move_race_integration_test.go` anpassen).

Verhalten:
- Assistent, **vor** dem Verschieben auf dem Board und vor jedem Schreiben: `Check` für die eigene Zeit (bei `in.Minutes > 0`: `[start, end)`) und für jede Kollegin und jeden Kollegen (`[runStart oder start, jetzt bzw. end)`, `ActorID` = Person am Assistenten). Erste Ablehnung → 409 mit dem Satz (nennt bei Kolleginnen und Kollegen den Namen); nichts geschrieben, der Abschluss wartet.
- Laufende eigene Uhr: `Stop` (FitGap, volle Dauer – Stopp von Hand) statt `UPDATE`; `ErrNotRunning` → 409 „Inzwischen geändert – bitte die Seite neu laden.“ wie heute. Die Zeiten der Kolleginnen und Kollegen übernehmen die tatsächlich gebuchten Zeiten aus dem `Result`.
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

### Aufgabe 8: Wächter – eine Schreibstelle

**Files:**
- Create: `internal/web/time_single_writer_test.go`
- Modify: alles, was der Wächter noch findet (erwartet: nichts mehr)

**Interfaces:**
- Consumes: alle vorigen Aufgaben.

- [ ] **Step 1: Test schreiben** `TestTimeEntriesSingleWriter` nach dem Muster von `TestMappingValueSingleWriter` (`internal/web/mapping_value_test.go`): Wurzeln `../../internal`, `../../cmd`, `../../pkg`; Testdateien ausgenommen; Muster `(?is)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+time_entries\b`; erlaubt nur Dateien unter `internal/core/timecheck/`; mindestens eine Fundstelle dort (sonst „stimmt das Suchmuster noch?“). Begründete Ausnahmen als Kommentar im Test, nicht als Eintrag: `internal/core/recmove` setzt nur `ref_type`/`ref_id` mit dem Tabellennamen aus `tables.go` (trifft das Muster nicht und löst den Auslöser nicht aus); `pkg/database/migrations.go` nennt `time_entries` nur als Tabellennamen in einer Liste; `deploy/lab` liegt außerhalb der Wurzeln. Zweiter Test `TestWorkSessionsStartOnlyAtTerminal`: `(?is)INSERT\s+INTO\s+work_sessions\b` nur in `internal/web/terminal_zeit.go`.
- [ ] **Step 2: Test laufen lassen** – grün erwartet; jede Fundstelle außerhalb auf `timecheck` umstellen (Aufgabe nennen, aus der sie fehlte). Stand bei Planung (`main` 0.82.112), alle in den Aufgaben 4–7 umgestellt: `internal/modules/timetracking/timetracking.go` (4 Stellen), `internal/web/attendance.go` (4), `completion.go` (5), `costcenters_web.go` (1), `handler.go` (3), `terminal_zeit.go` (2), `work_move.go` (1).
- [ ] **Step 3: Gegenprobe:** in einer Kopie eine Zeile `UPDATE time_entries SET ended_at = now()` in eine Datei unter `internal/web` setzen → Test rot; wieder entfernen.
- [ ] **Step 4: Commit** „Zeit 1: Wächter – time_entries nur über timecheck“.

## Nachtrag 05.12.2026: Aufgaben 7a, 7b und 8a

Grundlage: Entwurf Abschnitt 13 „Nachtrag 05.12.2026 – vom Anwender entschieden“ (im Entwurf) und Befund (`docs/superpowers/notes/2026-12-05-zeit-nachtrag-befund.md`). Beide Aufgaben kommen **nach Aufgabe 7 und vor Aufgabe 9**. Sie sind voneinander unabhängig, 7b ist kleiner und kann zuerst gebaut werden. Keine Migration, kein neues Recht.

Antworten auf die offenen Fragen 1–5 ändern den Bau an den Stellen, die mit **[F1]** … **[F5]** markiert sind. Gebaut wird zunächst nach dem jeweiligen Vorschlag.

---

### Aufgabe 7a: Gehen und Pause beenden die laufende Zeit, Nachfrage „Macht jemand weiter?“

**Files:**
- Modify: `internal/web/terminal_zeit.go` – `zeitBook`, `zeitNotices`, `terminalZeitPage`, `zeitFill`, `zeitRender`; neue Funktionen in einer eigenen Datei, siehe unten
- Create: `internal/web/terminal_zeit_weiter.go` – Nachfrage merken, anzeigen, beantworten, ablaufen lassen
- Modify: `internal/web/terminal_vorgaenge.go` – „Wartet“ aus `TerminalVorgaengeWarten` (`:659-682`) in `vorgSetWaiting` auslagern (gleiches Verhalten)
- Modify: `internal/web/terminal_page.go` – Route nach `:157`
- Modify: `web/templates/terminal.gohtml` – Fenster „Macht jemand weiter?“ im Zeit-Abschnitt (`:712-824`, nach `:746`)
- Modify: `web/static/terminal.js` – bei offenem Fenster jeder `pdh-card-login` → neu laden; Ablauf → neu laden
- Create: `internal/web/terminal_zeit_weiter_test.go` (ohne Datenbank), `internal/web/terminal_zeit_weiter_integration_test.go`
- Modify: `internal/web/terminal_zeit_timecheck_integration_test.go` – `TestTerminalGehenFitGap` (`:184`) erwartet zusätzlich die Nachfrage

**Interfaces:**

Consumes (alles im Branch vorhanden):
- `func Lock(ctx context.Context, tx pgx.Tx, userID string) error` – `internal/core/timecheck/lock.go:23`
- `func (w *Writer) StopRunning(ctx context.Context, tx pgx.Tx, userID string, at time.Time) ([]Stopped, error)` – `internal/core/timecheck/writer.go:273`. `Stopped` trägt **keine** Vorgangsart, deshalb die laufenden Zeilen vorher selbst lesen.
- `func (h *Handler) timeWriter() *timecheck.Writer` – `internal/web/time_write.go:26`
- `func (h *Handler) workStopTx(ctx context.Context, tx pgx.Tx, uid string, now time.Time) (*zeitStopped, error)` – `terminal_zeit.go:202`
- `func (s *zeitStopped) noticeCode(base, plain string) string` – `terminal_zeit.go:174`
- `func (h *Handler) zeitStoppedHistory(ctx context.Context, s *zeitStopped, personID, by, place string)` – `terminal_zeit.go:319`
- `func (h *Handler) zeitGate(w http.ResponseWriter, r *http.Request) (*zeitCtx, bool)` – `terminal_zeit.go:353`; `zeitCtx{P, Act vorgActor, Tree terminalPlantTree, Device, TermName}` `:344`
- `func (h *Handler) zeitWho(ctx context.Context, c *zeitCtx, ids []string) ([]terminalPerson, *zeitErr)` – `terminal_zeit.go:388`
- `func (h *Handler) zeitWorkStart(ctx context.Context, c *zeitCtx, p terminalPerson, st zeitStart, now time.Time) (string, *zeitErr)` – `terminal_zeit.go:481`. Beendet die eigene laufende Zeit und Arbeit der übernehmenden Person, lehnt in der Pause ab.
- `func (h *Handler) zeitStartFor(r *http.Request, c *zeitCtx, typ, id string) (*zeitStart, *zeitErr)` – `terminal_zeit.go:966`. Prüft Anlagenbaum und `vorgCan(EditPerm)`.
- `func (h *Handler) zeitRender(w http.ResponseWriter, r *http.Request, c *zeitCtx, notice string, bad bool, status int)` – `:837`; `func zeitBack(w, r, code, who string)` – `:865`; `func (h *Handler) zeitFail(w, r, c *zeitCtx, e *zeitErr)` – `:901`
- `func (h *Handler) vorgLoadOne(ctx context.Context, tree terminalPlantTree, typ, id string) (vorgItem, bool, error)` – `terminal_vorgaenge.go:242`
- `func vorgKindOf(typ string) (vorgKind, bool)` – `terminal_vorgaenge.go:64` (fault, ticket, task, maintenance; `EditPerm` je Art)
- `func (h *Handler) vorgHistory(ctx context.Context, typ, id, action, field, oldV, newV, msg, by, via, place string, people []string)` – `terminal_vorgaenge.go:484`; `func historyRef(kind string) string` – `completion.go:914`
- `func (h *Handler) cardPersonCan(ctx context.Context, person *users.User, perm, refType, id string) bool` – `terminal_card_store.go:100`
- `func (h *Handler) workMoveMine(ctx context.Context, k workKind, id, uid string) bool` – `work_move.go:156`; `workKinds` (Schlüssel = Art) – `work_board.go:58`; `const permWorkBoardMove = "work.board_move"` – `work_move.go:45`
- `func (h *Handler) userByID(ctx context.Context, id string) (*users.User, error)` – `handler.go:3041`
- `func (h *Handler) terminalRoleCan(r *http.Request, uid, perm, infraID string) bool` – `terminal_setup.go:185` (nur Betriebsart `ohne_karte`, wie `vorgCan` `:181-190`)
- Konstanten `attGehen`, `attPauseBegin` (`terminal_zeit.go:42-57`), `vorgViaKarte`/`vorgViaGewaehlt`, `vorgViaLabel` (`terminal_vorgaenge.go:48`)
- Tabelle `app_settings(key VARCHAR(100) PK, value TEXT, updated_at)` – `migrations/045_rbac_and_system_users.up.sql:33`; Muster `vorgTokenStore` (`terminal_vorgaenge.go:788`)
- `terminal_vorgang_people(ref_type, ref_id, user_id, …)` – `migrations/206_terminal_vorgaenge.up.sql:26`

Produces:
- `const zeitAskTTL = 5 * time.Minute`
- `type zeitAskItem struct { Type, ID, Title, Path string }`
- `type zeitAsk struct { Jti, From, FromName, Kind string; Until time.Time; Items []zeitAskItem }` – JSON in `app_settings`, Schlüssel `zeitAskKey(termUID) = "zfrage:" + termUID`. Höchstens eine offene Nachfrage je Terminal, eine neue ersetzt die alte. Die alte läuft vorher wie „keine Antwort“ ab.
- `func (h *Handler) zeitRunningVorg(ctx context.Context, tx pgx.Tx, c *zeitCtx, uid string) (ask []zeitAskItem, other []zeitAskItem, err error)`. Nach `Lock` und **vor** dem Beenden aufrufen. Liest die laufenden Zeilen der Person:
  - `time_entries WHERE user_id = $1 AND ended_at IS NULL AND ref_type IN ('fault','ticket','task','maintenance')`;
  - `work_sessions WHERE user_id = $1 AND ended_at IS NULL` mit Vorgangsart **[F1]**.

  `ask` = im Anlagenbaum (`vorgLoadOne` found) und keine andere Person mit laufender Zeit oder Arbeit am selben Vorgang. `other` = Vorgänge, an denen noch jemand arbeitet (nur für die Meldung). Doppelte (Uhr und Arbeit am selben Vorgang) nur einmal. Projekt und Vorgänge außerhalb des Baums: weder noch **[F5]**.
- `zeitBook` (geändert, Signatur gleich): bei `attGehen`/`attPauseBegin` in dieser Reihenfolge, alles in **einer** Transaktion nach `timecheck.Lock(p.ID)`:
  1. `zeitRunningVorg`;
  2. `StopRunning(ctx, tx, p.ID, now)`;
  3. `workStopTx`;
  4. INSERT `attendance_events`;
  5. bei `len(ask) > 0` UPSERT `app_settings` `zfrage:<TermUID>` (**[F2]**: bei `attPauseBegin` ebenso).

  Danach Commit, dann Verlauf. Der Meldungscode nach der Rangfolge `zeitBookRank`.
- Neue Meldungscodes in `zeitNotices` (Wortlaut):
  - `"gehen_zeit": "Gehen gebucht – die laufende Zeit wurde beendet."`
  - `"pause_zeit": "Pause Beginn gebucht – die laufende Zeit wurde beendet."`
  - `"gehen_zeit_vergessen": "Gehen gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen."`
  - `"pause_zeit_vergessen": "Pause Beginn gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen."`
  - `"weiter_wartet": "Der Vorgang wartet."`
  - `"weiter_bleibt": "Niemand macht weiter – der Status bleibt (keine Berechtigung oder der Vorgang hat sich geändert)."`
  - `"weiter_ok": "Übernommen – die Arbeit läuft."`
  - `"weiter_abgelaufen": "Niemand hat übernommen – der Vorgang wartet."`
- `var zeitBookRank = map[string]int{…}` – `gehen` < `gehen_arbeit` < `gehen_zeit` < `gehen_kurz` < `gehen_ohne` < `gehen_zeit_vergessen`, für `pause_*` entsprechend.
- `terminalZeitPage` neues Feld `Ask *zeitAskView`:
  - `zeitAskView{Jti, FromName, Kind string; Items []zeitAskItem; Until int64; Taker *terminalPerson; Pick []terminalPerson; SelfCard bool}`.
  - `Taker` = Kartenperson, wenn sie nicht `From` ist. `SelfCard` = die Karte der gehenden Person ist noch angemeldet. `Pick` = Auswahl in `ohne_karte` ohne `From`.
  - Gefüllt in `zeitFill`, nur in der Gerätesitzung (`c.Device`).
- `func (h *Handler) zeitAskExpire(ctx context.Context, c *zeitCtx)`: abgelaufene Nachfrage dieses Terminals wie „Nein“ behandeln **[F3]**, Verlauf „Niemand hat übernommen“, Schlüssel löschen (bedingt `DELETE … WHERE key = $1 AND value = $2`, damit nur einer wirkt). Aufgerufen in `zeitFill` (auch beim Statusabruf alle 30 s) und am Anfang jeder `POST /terminal/zeit/*`.
- `func (h *Handler) vorgSetWaiting(ctx context.Context, k vorgKind, id, msg, by, via, place string, people []string) (bool, error)` – der Inhalt von `TerminalVorgaengeWarten` `:669-680` (UPDATE nur aus `in_progress`, `vorgHistory`). `TerminalVorgaengeWarten` ruft ihn auf. Verhalten und Verlauftext dort unverändert.
- `func (h *Handler) zeitMayWait(ctx context.Context, r *http.Request, c *zeitCtx, from *users.User, it vorgItem) bool`. Festlegung 3 im Entwurf:
  - `cardPersonCan(from, permWorkBoardMove, …) && cardPersonCan(from, k.EditPerm, …)`;
  - `∨ workMoveMine(ctx, workKinds[it.Type], it.ID, from.ID)`;
  - `∨ EXISTS terminal_vorgang_people(it.Type, it.ID, from.ID)`.
- Route `POST /terminal/zeit/weiter` → `h.terminalFnRoute("zeiterfassung", h.TerminalZeitWeiter)` in `terminal_page.go` nach `:157`. **Nicht** in die Schreib-Ausnahmen des Spiegels, sodass am Spiegel 409 kommt (`mirror.go:71`).
- `func (h *Handler) TerminalZeitWeiter(w http.ResponseWriter, r *http.Request)`. Felder: `jti`, `sel` (`<Art>:<Kennung>`), `antwort` = `uebernehmen` | `niemand`, `who` (nur `ohne_karte`). Antworten:
  - 303 → `/terminal/zeit?n=weiter_ok|weiter_wartet|weiter_bleibt`, bei Übernahme der Code aus `zeitWorkStart`, wenn er wichtiger ist (`start_zeit`, `wechsel_kurz` …);
  - 409 (Seite mit Satz) „Die Nachfrage ist abgelaufen oder schon beantwortet.“ bei falscher oder abgelaufener `jti` bzw. fremdem `sel`;
  - 422 (Seite) „Du hast eben Gehen gebucht – bitte die Karte der Person vorhalten, die weitermacht.“ (bei Pause: „… Pause gebucht …“), wenn die übernehmende Person `From` ist;
  - 422 „Bitte eine Person wählen oder die Karte vorhalten.“ ohne Person;
  - Ablehnungen aus `zeitStartFor`/`zeitWorkStart` unverändert (z. B. 403 „Keine Berechtigung für diesen Vorgang.“, 409 „In der Pause beginnt keine Arbeit – bitte zuerst Pause Ende buchen.“). Das Fenster bleibt dabei offen, die Nachfrage bleibt gemerkt.
- Verlaufstexte am Vorgang (`vorgHistory`, Feld `status` bzw. `time`):
  - „Beim Gehen am Terminal: niemand macht weiter – auf „wartet“ gesetzt: <Name> – <Terminal>“;
  - „Beim Gehen am Terminal: niemand macht weiter – Status nicht geändert: <Name> – <Terminal>“;
  - „Übernommen von <Name B> (von <Name A> beim Gehen) – <Terminal> (<Herkunft>)“;
  - „Niemand hat übernommen (<Name A> beim Gehen) – auf „wartet“ gesetzt – <Terminal>“.

  Bei Pause steht „bei der Pause“ statt „beim Gehen“.
- Vorlage: `<div class="t-dialog" id="z-weiter" role="dialog" aria-modal="true" aria-label="Macht jemand weiter?" data-until="{{.Zeit.Ask.Until}}">`:
  - je Item ein Block mit Art, Titel, Pfad;
  - Formular `POST /terminal/zeit/weiter` mit `antwort=niemand` (Taste „Nein – Vorgang wartet“, **[F2]** bei Pause „Nein – Vorgang bleibt in Arbeit“);
  - Übernehmen: `antwort=uebernehmen`, mit `Taker` die Taste „<Name> übernimmt“, sonst der Hinweis „Karte der Person vorhalten, die weitermacht“ bzw. in `ohne_karte` die Personenliste als Tasten.
- `terminal.js`: Ist `#z-weiter` da, lädt jeder `pdh-card-login` neu (nicht nur beim Wechsel an/ab, siehe `:625`), und bei `Date.now() >= data-until*1000` lädt die Seite neu. Die Inaktivität (`:513`) bleibt; nichts geht verloren, weil vorher gebucht wurde.

- [ ] **Step 1: Tests schreiben**
  - `TestZeitAskRank` (ohne DB, `terminal_zeit_weiter_test.go`): `zeitBookRank["gehen_zeit_vergessen"] > zeitBookRank["gehen_ohne"] > zeitBookRank["gehen_zeit"] > zeitBookRank["gehen_arbeit"]`; alle neuen Codes haben einen Satz in `zeitNotices`.
  - `TestZeitAskKeyLength`: `len(zeitAskKey(uuid)) <= 100`.
  - `TestTerminalGehenEndsRunningTime` (Integration): `z.tcEntry(z.anna, …)` laufend am Vorgang `z.fault` (ref_id auf `z.fault` setzen), kommen, gehen.
    - Erwartet: 303 mit `n=gehen_zeit`;
    - `time_entries` der Person ohne laufende Zeile;
    - `attendance_events` `gehen` = 1;
    - `app_settings` `zfrage:<term>` vorhanden mit Item `fault:<id>`;
    - `GET /terminal/zeit` (Gerätecookie) enthält `id="z-weiter"` und „Macht jemand weiter?“.
  - `TestTerminalPauseEndsRunningTime`: wie oben mit `pause_beginn` → `n=pause_zeit`, Nachfrage vorhanden **[F2]**.
  - `TestTerminalGehenNoRunningNoAsk`: ohne laufende Zeit → `n=gehen`, kein `zfrage:`-Schlüssel, Seite ohne `z-weiter`.
  - `TestTerminalGehenPlantTimeNoAsk`: laufende Arbeit an der Anlage (`z.zeitStart(z.anna, "plant", z.plant)`) → beendet, kein Schlüssel.
  - `TestTerminalGehenOtherStillWorks`: Berta arbeitet am selben `z.fault` → nach Annas Gehen kein Item für `z.fault`, Berta läuft weiter, Status bleibt `in_progress`.
  - `TestTerminalGehenStaleTime`: laufende Zeit seit 20 h → `n=gehen_zeit_vergessen`, Zeile gekappt (`timecheck` Kappung wie `TestTerminalStartEndsStaleTimeEntry` `:72`).
  - `TestTerminalWeiterNiemandWaits`: Vorgang `in_progress`, Anna zugewiesen (`workMoveMine`).
    - `antwort=niemand` → 303 `n=weiter_wartet`;
    - `z.status("faults", z.fault) == "pending"`;
    - `z.lastHistory("fault", z.fault)` enthält „niemand macht weiter“;
    - Schlüssel weg.
  - `TestTerminalWeiterNiemandNoRight`: Person ohne Board-Recht, nicht zugewiesen, nicht in `terminal_vorgang_people` → `n=weiter_bleibt`, Status bleibt `in_progress`, Verlauf „Status nicht geändert“.
  - `TestTerminalWeiterUebernehmenCard`: Anna geht. `x.card(z.card)` setzt die Karte der übernehmenden Person.
    - `antwort=uebernehmen&sel=fault:<id>&jti=…` → 303;
    - `work_sessions` der Kartenperson laufend an `z.fault`;
    - Status `in_progress`;
    - Verlauf „Übernommen von“.
  - `TestTerminalWeiterSelfRefused`: Anna (Karte) geht, Annas Karte noch angemeldet → `antwort=uebernehmen` → 422, Text „Du hast eben Gehen gebucht“, Schlüssel bleibt.
  - `TestTerminalWeiterNoRightKeepsAsk`: übernehmende Person ohne `faults.edit` in der Abteilung (`z.carla` per Karte) → 403-Seite „Keine Berechtigung für diesen Vorgang.“, Schlüssel bleibt.
  - `TestTerminalWeiterTakerInPause`: übernehmende Person in Pause → Satz „In der Pause beginnt keine Arbeit“, Schlüssel bleibt.
  - `TestTerminalWeiterTakerOwnRunningEnds`: übernehmende Person mit eigener laufender Zeit → endet, Code `start_zeit` bzw. `wechsel*`.
  - `TestTerminalWeiterExpired`: `Until` in die Vergangenheit setzen (`UPDATE app_settings SET value = …`), `GET /terminal/zeit?fragment=status` → Status `pending`, Verlauf „Niemand hat übernommen“, Schlüssel weg. Ein zweiter Abruf schreibt keinen zweiten Verlauf.
  - `TestTerminalWeiterWrongJti`: falsche `jti` → 409 „abgelaufen oder schon beantwortet“, nichts geändert.
  - `TestTerminalWarteTasteUnchanged`: `POST /terminal/vorgaenge/warten` verhält sich wie vorher (Status `pending`, Verlauftext „Am Terminal auf „wartet“ gesetzt (geht noch weiter)“).
  - `TestTerminalGehenFitGap` (`:184`) anpassen: Codes bleiben `gehen_kurz`/`gehen_ohne`; bei Arbeit an der Anlage keine Nachfrage.
- [ ] **Step 2: rot**
  `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestTerminalGehen|TestTerminalPause|TestTerminalWeiter|TestTerminalWarteTaste|TestZeitAsk' -count=1` – alle neuen Tests rot, `TestTerminalWarteTasteUnchanged` grün.
- [ ] **Step 3: Bau** in dieser Reihenfolge: `vorgSetWaiting` auslagern → `zeitRunningVorg` → `zeitBook` → `zeitAsk*` und `zeitMayWait` → `TerminalZeitWeiter` und Route → Vorlage → `terminal.js`. Sperren: in `zeitBook` nur `timecheck.Lock(p.ID)`. Status und Verlauf erst **nach** dem Commit, ohne Personensperre. `TerminalZeitWeiter` sperrt nur über `zeitWorkStart` die übernehmende Person. Keine Stelle hält zwei Personensperren.
- [ ] **Step 4: grün**
  `go vet ./...`; `go test ./internal/web -run 'TestZeitAsk' -count=1`; `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'Terminal|Attendance' -count=1`; `go test ./...`.
- [ ] **Step 5: Commit** – `Zeit 1: Gehen und Pause beenden die laufende Zeit, Nachfrage „Macht jemand weiter?“ (7a)`

---

### Aufgabe 7b: Korrektur einer Zeitbuchung wird in die freie Lücke eingepasst

**Files:**
- Modify: `internal/core/timecheck/timecheck.go` – neuer Modus nach `FitGap` (`:36`)
- Modify: `internal/core/timecheck/gap.go` – `longestGap`, `fitEdit`
- Modify: `internal/core/timecheck/writer.go` – `Create` (`:90-104`) und `Change` (`:192-208`) kennen den neuen Modus
- Modify: `internal/core/timecheck/busy.go` – `msgNoGap`
- Modify: `internal/web/time_write.go` – `timeSpanText`, `timeFitNote`
- Modify: `internal/web/handler.go` – `TimeEditWeb` (`:5151`, `:5178`, `:5187`)
- Modify: `internal/web/attendance.go` – `attWorkChange` (`:949`, `:999`), `attNotices` (`:222`), `attBackFit`, Anzeige in `AttendancePage` (`:457`)
- Modify: `web/i18n/en.json`, `mk.json`, `ro.json`, `tr.json` – nur anhängen
- Tests: `internal/core/timecheck/gap_test.go`, `writer_integration_test.go`, `internal/web/time_write_test.go`, `terminal_zeit_timecheck_integration_test.go` (`TestAttendanceWorkEditOverlap` `:222` anpassen), `time_write_integration_test.go`

**Interfaces:**

Consumes:
- `type Mode int`, `Strict`, `FitGap` – `timecheck.go:32-37`; `Opts{Mode, StopRunning, ActorID, Confirm, Reason}` `:49`; `Result{ID, StartedAt, EndedAt, Minutes, Shortened, Skipped, Running, Stopped}` `:80`
- `func latestGap(ws, we time.Time, busy []busyIv) (gs, ge time.Time, ok bool)` – `gap.go:12` (als Vorbild, bleibt)
- `func readBusy(ctx context.Context, q Querier, userID, excludeID string, s time.Time, e *time.Time, skipRunning bool) ([]busyIv, error)` – `busy.go:54`; `busyIv{Start, End, Kind}`, `farFuture` `busy.go:22-28`
- `func overlapText(ctx context.Context, q Querier, userID, actorID string, b busyIv) (string, error)` – `busy.go:144`
- `func (w *Writer) Change(ctx context.Context, tx pgx.Tx, id, owner string, c Change, o Opts) (Result, error)` – `writer.go:162` (früher Ausstieg bei gleichen Zeiten `:181` bleibt)
- `func (w *Writer) Create(ctx context.Context, tx pgx.Tx, e Entry, o Opts) (Result, error)` – `writer.go:80`
- `func timeOptsFromForm(r *http.Request, actor string) timecheck.Opts` – `time_write.go:157`; `func setNoticeHead(w http.ResponseWriter, msg string)` – `:148`; `func (h *Handler) timeFail(r *http.Request, err error) (int, string)` – `:75`
- `func shortWeekday(lang string, wd time.Weekday) string` – `i18n.go:246`; `func tr(lang, s string, args ...any) string` – `i18n.go:83`; `workLocation`
- `func attBack(w http.ResponseWriter, r *http.Request, code string)` – `attendance.go:529`; `func (h *Handler) attFail(w, r, msg string)` – `:636`
- `timeArchivedHistory(ctx, tx, cur, "geändert", timeCurText(cur), timeEntryText(in.StartedAt, in.EndedAt), reason, u.ID)` – Aufruf `handler.go:5178`

Produces:
- `timecheck.FitEdit Mode`: dritter Wert nach `FitGap` (`iota`). Kommentar: „von der Person korrigierte Zeit: in die längste freie Strecke des gewünschten Bereichs einpassen, nichts frei → *database.Refusal“.
- `func longestGap(ws, we time.Time, busy []busyIv) (gs, ge time.Time, ok bool)` – längste zusammenhängende freie Strecke in `[ws, we)`, bei gleicher Länge die späteste. Mindestlänge 1 Minute bzw. die gewünschte Länge, wenn kürzer (wie `latestGap`). **[F4]**: Antwortet der Anwender „späteste“, ruft `fitEdit` stattdessen `latestGap`. Nur die Ablehnung ohne Lücke bleibt neu.
- `func fitEdit(ctx context.Context, q Querier, userID, actorID, excludeID string, s time.Time, e *time.Time) (gs time.Time, ge *time.Time, shortened bool, err error)`:
  - geschlossen: `longestGap`; ohne Lücke `&database.Refusal{Msg: msgNoGap + " " + overlapText(erste Belegung)}`;
  - laufend (`e == nil`): Belegungen in `[s, jetzt)`. Ist eine davon laufend (`End == farFuture`, also andere laufende Zeit oder Terminal-Arbeit), gibt es dieselbe Ablehnung. Sonst beginnt die Zeit nach dem spätesten Ende, wenn bis jetzt mindestens 1 Minute frei bleibt, sonst Ablehnung.
- `const msgNoGap = "Keine freie Lücke – im gewünschten Zeitraum ist schon alles gebucht."` (`busy.go`)
- `Change` mit `FitEdit`: gleiche Zeiten wie gespeichert → früher Ausstieg wie bisher. Sonst `fitEdit` mit `excludeID = id`, dann `update`. `Result.Shortened` = eingepasst, `StartedAt/EndedAt` = gebucht.
- `Create` mit `FitEdit`: wie `Change`, ohne `excludeID` (für vergessene Arbeit in `attWorkChange` `:964`, `:978`).
- `func timeSpanText(lang string, s time.Time, e *time.Time) string` (`time_write.go`):
  - am selben Tag „Sa 05.12. 08:00–11:00“;
  - über Tage „Fr 04.12. 22:00 – Sa 05.12. 06:00“;
  - laufend „ab Sa 05.12. 08:00“ (Text `tr(lang, "ab %s", …)`).
- `func timeFitNote(lang string, res timecheck.Result) string`: bei `res.Shortened` `tr(lang, "Die Zeit wurde in die freie Lücke eingepasst: gebucht ist %s.", timeSpanText(lang, res.StartedAt, res.EndedAt))`, sonst `""`.
- `TimeEditWeb`:
  - `Change(…, opts)` mit `opts := timeOptsFromForm(r, u.ID); opts.Mode = timecheck.FitEdit`;
  - Archiv-Verlauf mit `timeEntryText(res.StartedAt, res.EndedAt)`;
  - Antwort `setNoticeHead(w, timeFitNote(h.requestLang(r), res))`. Der Baustein bleibt „Gespeichert“, bei Einpassen „Gespeichert – eingepasst: <Strecke>“.
  - Ohne Lücke: Ablehnung wie bisher über `timeFail` (409, unter htmx 200 + `X-PDH-Error`).
- `attWorkChange`:
  - `opts := timecheck.Opts{Mode: timecheck.FitEdit, ActorID: by}` (`:949`);
  - die Sitzungsprüfung `:935-942` bleibt (Festlegung 8);
  - ist das Ergebnis eingepasst: `attBackFit(w, r, res.StartedAt, *res.EndedAt)` statt `attBack(w, r, "ok")`;
  - Verlauf `newT` nennt die Sitzungszeiten wie bisher, der Verlauf der Zeitbuchung schreibt `afterWrite`.
- `func attBackFit(w http.ResponseWriter, r *http.Request, s, e time.Time)` – wie `attBack`, mit `n=fit&fs=<Unix>&fe=<Unix>`.
- `attNotices["fit"] = "Gespeichert – die Zeit wurde in die freie Lücke eingepasst: gebucht ist %s."`. `AttendancePage` (`:457`) füllt `%s` aus `fs`/`fe` über `timeSpanText`, ungültige Werte → Satz von `"ok"`.
- i18n (en/mk/ro/tr anhängen, Wortlaut deutsch als Schlüssel):
  - „Die Zeit wurde in die freie Lücke eingepasst: gebucht ist %s.“
  - „Keine freie Lücke – im gewünschten Zeitraum ist schon alles gebucht.“ (für die Anzeige über `errText`, falls dort übersetzt wird)
  - „ab %s“
  - „Gespeichert – die Zeit wurde in die freie Lücke eingepasst: gebucht ist %s.“

  **Offene Stelle:** Ob `attNotices` und `timeFail` heute übersetzen, beim Bau prüfen und sonst nur anhängen, nicht umbauen.

- [ ] **Step 1: Tests schreiben**
  - `TestLongestGap` (`gap_test.go`, mit `gm`/`gbusy` `:11-13`):
    - Bereich 0–240, belegt 180–195 → 0–180;
    - belegt 30–90 und 120–210 in 0–240 → freie Strecken 0–30, 90–120 und 210–240 sind gleich lang (30) → die späteste, 210–240;
    - belegt 60–120 in 0–240 → 120–240 (120 min) statt 0–60;
    - ganz belegt → `ok=false`;
    - 30 s frei → `ok=false`;
    - gewünschte Länge 0,5 min frei → ok.
  - `TestFitEditChange` (`writer_integration_test.go`): Buchung A 10:00–11:30, Buchung B 08:00–09:00 auf 08:00–12:00 ändern.
    - Freie Strecken sind 08:00–10:00 (120 min) und 11:30–12:00 (30 min); erwartet die längste, **08:00–10:00**.
    - `Shortened == true`; Zeile in der Datenbank 08:00–10:00.
  - `TestFitEditNoGap`: B auf 10:00–11:30 (= A) → `*database.Refusal` mit Präfix `msgNoGap` und „Buchung von“, Zeile unverändert.
  - `TestFitEditUnchanged`: gleiche Zeiten trotz Überschneidung (Altbestand) → kein Fehler, nichts geändert (früher Ausstieg).
  - `TestFitEditRunning`: laufende Zeile ab 08:00, abgeschlossene Buchung 09:00–09:30 → Beginn 09:30. Mit einer laufenden Terminal-Arbeit der Person → Ablehnung.
  - `TestFitGapUnchanged`: vorhandene Tests `TestLatestGap*` und die FitGap-Tests im Writer bleiben unverändert grün (kein Umbau an `FitGap`).
  - `TestTimeSpanText` (`time_write_test.go`): gleicher Tag, über Mitternacht, laufend; Wochentag nach Sprache (`de`, `en`).
  - `TestTimeEditWebFits` (`time_write_integration_test.go`): Überschneidung → 200, Kopfzeile `X-PDH-Notice` (entschlüsselt) enthält „eingepasst: gebucht ist“ und die erwartete Strecke, Datenbank eingepasst.
  - `TestTimeEditWebNoGap`: ganz belegt, mit `HX-Request: true` → 200 mit `X-PDH-Error` und Satz mit „Keine freie Lücke“, ohne `HX-Request` 409. Nichts geändert, kein `pdh_time_hard_rules` im Text.
  - `TestTimeEditWebArchivedHistoryFitted`: archivierter Vorgang, Person darf → Verlauf nennt die eingepassten Zeiten, nicht die eingegebenen.
  - `TestAttendanceWorkEditOverlap` (`:222`) umschreiben:
    - Fall 1 (`:238`, gewünscht −4:30 bis −3:00 gegen Handbuchung −5:00 bis −4:00) → 303 mit `n=fit`, Zeitbuchung −4:00 bis −3:00 (60 min), Sitzung −4:30 bis −3:00.
    - Neuer Fall „ganz belegt“ (gewünscht −5:00 bis −4:00) → 422, Text „Keine freie Lücke“, nichts geändert, kein Verlauf.
    - Fall vergessene Arbeit (`:262-268`) entsprechend: eingepasst statt abgelehnt.
  - `TestAttendanceWorkEditAfterShortened`: Arbeit gekürzt gebucht (wie `TestTerminalStopFitGap`), Korrektur mit **unveränderten** Sitzungszeiten und Grund → 303 (`n=fit` oder `n=ok`), keine Ablehnung. Das war Ledger Task 6 Minor 2/6.
  - `TestAttendanceFitNotice`: `GET /attendance?n=fit&fs=…&fe=…` zeigt den Satz mit Strecke. Ungültige `fs` → Satz von `ok`.
- [ ] **Step 2: rot** – `go test ./internal/core/timecheck ./internal/web -run 'LongestGap|TimeSpanText' -count=1`; `PDH_TEST_DSN=… go test -tags integration ./internal/core/timecheck ./internal/web -run 'FitEdit|TimeEditWeb|AttendanceWorkEdit|AttendanceFit' -count=1`
- [ ] **Step 3: Bau** – `timecheck` zuerst (Modus, `longestGap`, `fitEdit`, `Create`/`Change`), dann `time_write.go`, `TimeEditWeb`, `attWorkChange`, `AttendancePage`, i18n. `FitGap`, `Stop`, `StopRunning`, `workStopTx`, Board und „Manuell erfassen“ bleiben unberührt.
- [ ] **Step 4: grün** – `go vet ./...`; die Befehle aus Step 2; `PDH_TEST_DSN=… go test -tags integration ./internal/core/timecheck ./internal/web -run 'Time|Attendance|Terminal' -count=1`; `go test ./...`
- [ ] **Step 5: Commit** – `Zeit 1: Korrektur einer Zeitbuchung passt sie in die freie Lücke ein (7b)`

---

### Review Focus (7a/7b)

1. Sperrreihenfolge: Hält irgendein Weg eine Personensperre und sperrt danach einen Vorgang, Auftrag oder Plan, oder sperrt zwei Personen unsortiert? Erwartet: nein. Der Status wird nach dem Commit gesetzt, die Übernahme sperrt nur die übernehmende Person.
2. Nachfrage genau einmal: Ablauf, „Nein“ und „Übernehmen“ wirken auch bei zwei Servern und doppeltem Absenden nur einmal (bedingtes `DELETE … WHERE value = $2`, `jti`). Abgelaufen schreibt genau einen Verlauf.
3. Rechte: Die übernehmende Person nur mit `vorgCan(EditPerm)` am Vorgang im Anlagenbaum. „Wartet“ nur nach `zeitMayWait` für die **gehende** Person, nie mit den Rechten der gerade angemeldeten Karte.
4. `FitEdit` verändert `FitGap` nicht (Board, Terminal-Arbeit, `Stop` buchen weiter die späteste Lücke). Ohne Lücke kommt ein Satz statt `Skipped`. Nie der Wortlaut der Datenbank.
5. Vorlage und Skript: Fenster in Fiori/Fluent, hell/dunkel, 320–1366 px. Jeder Kartenwechsel lädt bei offenem Fenster neu. Die Inaktivität verliert keine Buchung. Am Spiegel kommt 409 statt einer halben Übergabe.

---

### Für Aufgabe 9 (Handbuch, CHANGELOG)

**Handbuch** (`web/templates/help.gohtml`):
- Kapitel `terminal` (ab `:1238`), Abschnitt „Zeiterfassung am Terminal“ (`:1292-1294`):
  - neuer `.hb-howto` „Gehen, wenn noch eine Arbeit läuft“ mit den Schritten aus Entwurf 13.2 (sofort gebucht, „Macht jemand weiter?“, Nein → wartet, Karte vorhalten → Übernehmen, 5 Minuten);
  - Satz zur Pause nach der Antwort auf F2;
  - den Satz streichen bzw. ändern, nach dem beim Gehen nur die Arbeit am Terminal endet.
- Kapitel `terminal`, „Anwesenheit & Arbeitszeit in PDH“ (`:1295-1296`): Korrektur wird eingepasst. Die Arbeitszeit selbst bleibt wie eingegeben, nur die Zeitbuchung rückt in die freie Strecke. Ohne Lücke kommt eine Meldung.
- Kapitel `time` (`:1852`): `.hb-howto` „Eine Zeit korrigieren“: längste freie Strecke, Hinweis mit der gebuchten Strecke, keine Lücke → Meldung. „Manuell erfassen“ lehnt eine Überschneidung weiter ab.
- Skizze in `widgets/help_figures.gohtml` nur, wenn es eine Skizze der Zeit-Seite am Terminal gibt (beim Bau prüfen). Sonst keine.

**CHANGELOG** (unter der Version des Pakets):
- `### Geändert`:
  - „Gehen und Pause Beginn am Terminal beenden jetzt auch eine laufende Zeit der Zeiterfassung.“
  - „Läuft dabei noch eine Arbeit an einem Vorgang, fragt das Terminal „Macht jemand weiter?“ – eine andere Person übernimmt mit ihrer Karte, sonst geht der Vorgang auf „Wartet“.“
  - „Wer eine Zeitbuchung korrigiert, die sich mit einer anderen überschneidet, bekommt sie in die freie Lücke eingepasst; die Meldung nennt die gebuchte Strecke.“
- `### Behoben`:
  - „Eine am Terminal gekürzt gebuchte Arbeit lässt sich unter „Anwesenheit & Arbeitszeit“ wieder korrigieren.“

**AGENTS.md / Ledger:** offene Fragen F1–F5 mit Antwort eintragen. Den Hinweis an „Rundgang pausieren“ eintragen: dessen Entwurf, Zeile 204–205, sagt „Pause stoppt die Uhr nicht“, das ist überholt.

### Aufgabe 8a: Umhängen von Vorgängen sperrt die Personen

**Files:**
- Modify: `internal/core/recmove/recmove.go` (um `:1022`), `internal/core/recmove/tables.go` (`:73-74`) – vor dem Umhängen von `time_entries` und `work_sessions` die betroffenen Personen sperren
- Modify: `internal/web/time_single_writer_test.go` – `recmove` aus der Liste der bekannten Schreibstellen ohne Personensperre nehmen
- Test: `internal/core/recmove/recmove_lock_integration_test.go` (neu, Tag `integration`)

**Interfaces:**
- Consumes: `func Lock(ctx context.Context, tx pgx.Tx, userID string) error` – `internal/core/timecheck/lock.go:23`
- Produces: keine neue Schnittstelle. Reihenfolge der Sperren überall gleich: zuerst die Personen (aufsteigend nach Kennung, jede einmal), dann die Zeilen – wie `attWorkChange` (`internal/web/attendance.go:843`).

- [ ] **Step 1: Failing test** – `TestRecmoveLocksPeople`: Zwei Personen haben Zeitbuchungen und eine laufende Sitzung am Vorgang. Eine zweite Transaktion hält `timecheck.Lock` einer der Personen; das Umhängen wartet, bis sie endet (mit Zeitlimit nachgewiesen), und läuft danach durch. `TestRecmoveLockOrder`: Umhängen und `attWorkChange` derselben Person gleichzeitig, 20 Durchläufe – kein Abbruch mit 40P01.
- [ ] **Step 2:** Tests laufen lassen → FAIL (das Umhängen wartet nicht).
- [ ] **Step 3:** Personen der betroffenen Zeilen lesen (`SELECT DISTINCT user_id … ORDER BY user_id`), je Person `timecheck.Lock`, erst danach umhängen. Keine Änderung an dem, was umgehängt wird.
- [ ] **Step 4:** → PASS; `TestWorkSessionsWriteSites` und `TestTimeEntriesSingleWriter` grün mit der gekürzten Ausnahmeliste.
- [ ] **Step 5:** Commit `Zeit 1: Umhängen von Vorgängen sperrt die Personen`.

---

### Aufgabe 9: Handbuch, Übersetzungen, Version, Abschluss

**Files:**
- Modify: `web/templates/help.gohtml` (Kapitel `id="time"`, `id="terminal"`, `id="admin"`), `web/i18n/{en,mk,ro,tr}.json` (fehlende Einträge anhängen), `VERSION`, `CHANGELOG.md`, `AGENTS.md`

- [ ] **Step 1: Handbuch** – Kapitel „Zeitbuchungen“: Kasten „Regeln beim Buchen“ (eine laufende Zeit je Person; „Zeit starten“ beendet die laufende Zeit, auch eine Arbeit am Terminal; zweimal „Zeit starten“ auf denselben Vorgang lässt die Zeit weiterlaufen („Die Zeit läuft schon.“); Überschneidungen mit eigenen Buchungen sind nicht möglich, die Meldung nennt die andere Buchung; Ende vor Beginn und Zeiten mehr als 5 Minuten in der Zukunft gehen nicht; alte Überschneidungen bleiben stehen, geprüft wird beim Ändern der Zeit; eine vergessene Zeit (über 18 Stunden), die ein neuer Start beendet, wird nur bis zur Regelarbeitszeit gebucht und trägt den Vermerk „vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen“; wer selbst „Stopp“ drückt, bucht die ganze Zeit). „So geht's: Überschneidung beheben“ (`.hb-howto`/`.hb-steps`: Meldung lesen → andere Buchung in der Liste öffnen → Beginn oder Ende anpassen → erneut speichern). „So geht's: Vergessene Zeit nachtragen“ (Zeile mit dem Vermerk in der Liste suchen → Bearbeiten → richtiges Ende eintragen, Vermerk aus der Beschreibung löschen → Speichern). Absatz zum Assistenten: Zeit einer Kollegin oder eines Kollegen überschneidet sich → Zeit anpassen oder Person aus der Liste nehmen. Absatz zum Board: „1 h“ wird auf die freie Zeit gekürzt, sonst ohne Zeit verschoben. Kapitel „Anlagenterminal“, Teil Zeiterfassung: Arbeit beginnen beendet eine laufende Zeit der Zeiterfassung (eine vergessene nur bis zur Regelarbeitszeit); beim Beenden wird nur die freie Zeit gebucht, die Meldung sagt es. Kapitel „Administration“: „So geht's: Regelarbeitszeit einstellen“ (Core-Einstellungen → Karte „Zeiterfassung“ → Stunden eintragen, z. B. 8:00 oder 7,5 → Speichern; nur mit „Zeiterfassung verwalten“ überall; Vorgabe 8 Stunden) und ein Satz zum neuen Recht (schließt „Zeiten aller sehen“ ein). Die Rechteliste kommt automatisch aus `internal/web/help.go`. `TestHelp*` grün.
- [ ] **Step 2: Version und Änderungsprotokoll**: `VERSION` 0.82.115 (vorläufig); Eintrag `## [0.82.115] – 2026-12-05` mit `### Neu` (Zeitbuchungen werden beim Speichern geprüft: keine Überschneidung, kein Ende vor Beginn, nicht mehr als 5 Minuten in der Zukunft; Einstellung „Regelarbeitszeit je Tag“ in den Core-Einstellungen, Vorgabe 8 Stunden), `### Geändert` (Zeit starten beendet die laufende Zeit, auch die Arbeit am Terminal – und umgekehrt; eine vergessene Zeit wird dabei nur bis zur Regelarbeitszeit gebucht und bekommt einen Vermerk; zweimal Zeit starten auf denselben Vorgang lässt die Zeit weiterlaufen; Board und Terminal buchen nur die freie Zeit und sagen es; der Assistent nennt die Person, deren Zeit sich überschneidet), `### Behoben` (Zeit stoppen meldete Fehler nicht; über die Schnittstelle ging Ende vor Beginn; Fehlermeldungen beim Zeit starten zeigten Datenbanktext), `### Sicherheit` (neues Recht „Zeiterfassung verwalten“ für alle, die Rollen verwalten dürfen; es schließt „Zeiten aller sehen“ ein). `TestChangelogMatchesVersion` grün.
- [ ] **Step 3: Gesamtlauf** (Git Bash, Labor-Datenbank): `go vet ./...`, `go vet -tags integration ./...`, `go test ./...`, `go test -tags integration ./internal/core/timecheck ./internal/modules/timetracking ./internal/web ./pkg/database`. Bekannt rote Tests aus `AGENTS.md` nur nennen, nicht beheben.
- [ ] **Step 4: Browserprüfung lokal** (Server gegen die Labor-Datenbank, Edge über `playwright-core`, Fiori und Fluent, hell und dunkel, 390 und 1366 px, beide Rahmen): Core-Einstellungen – Karte „Zeiterfassung“ (Wert 8:00, speichern mit 7,5, Fehlermeldung bei 17); Zeiterfassung – Zeit starten bei laufender Zeit (Hinweis in der Statusleiste nach dem Neuladen), Zeit starten bei vergessener Zeit (Hinweis mit „gebucht wurden nur … bis zur Regelarbeitszeit“, Zeile mit Vermerk in der Liste), zweimal starten („Die Zeit läuft schon.“), stoppen, manuell mit Überschneidung (Meldung im Fenster, nichts gebucht), bearbeiten mit Überschneidung; Fertigstellen-Assistent mit sich überschneidender Kollegin (Meldung, Abschluss wartet); Board „1 h“ mit halber Lücke (Meldung „Gebucht wurden nur …“); Terminal „Arbeit beenden“ mit belegter Zeit (Meldung `stop_kurz`). Kein Überlauf, keine Konsolenfehler; Testdaten und geänderte Einstellung danach zurücksetzen.
- [ ] **Step 5: AGENTS.md**: neuen offenen Punkt mit der nächsten freien Nummer (bei Planung wäre es 59 – vorher nachsehen, zwei Pakete kommen davor) „0.82.115 Zeit 1 – harte Regeln und eine Schreibstelle“: Entwurf (mit Nachtrag 12), Plan, Migration 257, neues Recht `timetracking.admin` (Kategorie Zeiterfassung, an Rollen und Einzelrechte mit `system.manage_roles`, schließt `timetracking.view_all` ein), Einstellung `time_regular_day_minutes` (Vorgabe 480), Festlegungen (Sperre `'zeit:'`, kein Auslöser an `work_sessions`, Kette bei mehreren laufenden Altzeiten, vergessene Zeit beim Start nur bis zur Regelarbeitszeit, einmal ab Beginn, Stopp von Hand volle Dauer, vergessene Terminal-Arbeit wie bisher), offen: Merge, Testverbund, 202. Dazu der Lesebefehl für 202 vor dem Einspielen (nur lesen, Anzahl Personen mit mehreren laufenden Zeiten und mit Zeiten über 18 h):
  `SELECT count(*) FILTER (WHERE n > 1) AS mehrere, count(*) FILTER (WHERE alt) AS vergessen FROM (SELECT user_id, count(*) n, bool_or(started_at < now() - interval '18 hours') alt FROM time_entries WHERE ended_at IS NULL GROUP BY user_id) x;`
- [ ] **Step 6: Commit** „Zeit 1 0.82.115: Handbuch, Änderungsprotokoll, Version“.

---

## Vom Anwender entschieden (05.12.2026)

1. **Mehrere laufende Zeiten einer Person aus der Zeit vor dem Update:** Das Update ändert nichts; beim nächsten Start oder Stopp dieser Person enden alle als Kette, jede ältere beim Beginn der nächsten (Aufgabe 3 `StopRunning`, Aufgabe 1 „Umgang mit Bestandsdaten“).
2. **Vergessene Zeit, die beim Start einer neuen Zeit beendet wird** (läuft länger als 18 Stunden) – wörtlich: „Es wird nur bis zur regelarbeutszeit gebucht danach Vermerk“. Gebucht wird höchstens die Regelarbeitszeit, der Rest entfällt; Vermerk „vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte nachtragen“ und eine Meldung an die Person. Ein Stopp von Hand bucht weiter die volle Dauer (Aufgaben 3–6).
3. **Regelarbeitszeit je Tag nach Zeit 1 vorgezogen** (vom Anwender so gewählt): firmenweite Einstellung, Vorgabe 8 Stunden, mit dem Recht „Zeiterfassung verwalten“ (Administrator) – Aufgaben 1 und 2. Werte je Person, Warn- und Höchstgrenzen, Wochenhöchstzeit, Bestätigung und Genehmigung bleiben in Zeit 2.
4. **Zweimal „Zeit starten“ auf denselben Vorgang:** Die laufende Zeit bleibt, Meldung „Die Zeit läuft schon.“; nur ein anderer Vorgang beendet sie (Aufgaben 4 und 5).
5. Plan bestätigt: „Passt, mit Subagenten bauen“.

Festlegungen Claude dazu (im Entwurf Abschnitt 12 festgehalten): einmal die Regelarbeitszeit ab Beginn, nicht je Kalendertag, Wert beim Beenden; Kürzen auf die Lücke auch bei vergessener Zeit (ohne Lücke 0 Minuten mit Vermerk); Vorgabe 8 Stunden statt „leer = aus“ – dass ein Update keine Bestätigungen verlangt, sichert in Zeit 2 der Schalter mit Stichtag; Eingabe 1 bis 16 Stunden; Karte in den Core-Einstellungen (die Zeiterfassung hat noch keine Seite „Regeln & Einstellungen“; die Core-Einstellungen öffnen weiter nur mit Rollenverwaltung – in der Standardverteilung deckt sich das mit dem neuen Recht); vergessene Terminal-Arbeit bleibt ohne Zeitbuchung; der Reiter „Vergessen“ der Zeitbuchungen bleibt bei der Terminal-Arbeit, gekappte Zeiten erkennt man am Vermerk.

## Abweichungen zum Code von `main` (geprüft gegen 0.82.112)

- Seit dem ersten Planstand (0.82.110) haben 0.82.111 und 0.82.112 keine Zeit-Wege geändert; alle genannten Funktionen und Typen gibt es mit unveränderter Signatur. Geändert haben sich nur Zeilennummern: `setTimeActivityQ` steht in `internal/web/costcenters_web.go` bei Zeile 538 (vorher 539), `applyTimeInfraQ` in `internal/web/handler.go` bei 5322 (vorher 5251) – der Plan nennt deshalb nur noch die Namen.
- `deleteTimeEntry` ist eine Funktion ohne Empfänger, `workMoveBookTimeHook` eine Testhaken-Variable (genutzt in `work_move_race_integration_test.go`), `workLocation` eine Variable – im Plan so bezeichnet.
- `internal/web/api_guard.go` hat mit 0.82.112 neue Prüfer für Anhänge und die Anmeldung bekommen; `apiTimeDeleteOther` ist unverändert.
- Migrationsnummer: 254 und 255 sind auf `main` vergeben (0.82.111, 0.82.112); 256 nimmt der Bildschirmschoner (0.82.113) – deshalb 257, vorläufig.
- Neu gegenüber dem ersten Planstand: Recht `timetracking.admin` (gibt es auf `main` noch nicht; Kategorie `Zeiterfassung` und das Muster der Vergabe aus Migration 193 gibt es), Schlüssel in `pkg/appsettings`, Karte in `web/templates/core_settings.gohtml` (Muster `id="downtime"`, `DowntimeSettingsWeb`).

## Selbstprüfung

- Abdeckung des Entwurfs: 5.1 Auslöser (Aufgabe 1), Ablehnung als Satz mit 409 (Aufgaben 1, 3–7), nur Neues und Geändertes (Aufgabe 1), Sperre je Person (Aufgaben 1, 3, 6); Folgen je Weg – Start beendet laufende Zeit (Aufgaben 3, 4, 6), Eingabewege zeigen die Ablehnung (Aufgaben 4, 5, 6, 7), Assistent nennt die Person und wartet (Aufgabe 7), Board und Terminal kürzen, Aktion scheitert nie an der Zeit (Aufgaben 6, 7); 5.2 Schreibstelle und Wächter (Aufgaben 3, 8), Regelarbeitszeit je Tag firmenweit (Aufgabe 2); 5.5 Recht „Zeiterfassung verwalten“ (Aufgaben 1, 2); Abschnitt 11 Terminal-Arbeit (Aufgaben 1, 6), Schnittstelle (Aufgabe 4), KI-Zugang bucht nichts (kein Werkzeug – nichts zu tun); Abschnitt 10 Punkte 4, 5, 10 (Aufgaben 6, 7, 1); Abschnitt 12 Nachtrag (Aufgaben 2, 3, 5, 6, 9). Warnschwelle, Höchstgrenzen, Werte je Person, Tagessumme, Bestätigung, Genehmigung, `timetracking.approve`: bewusst nicht enthalten (Zeit 2), nur `Opts.Confirm/Reason`, `ConfirmNeeded`, `SetAfterWrite` und die Parameter `userID`/`day` von `RegularDayMinutes` als Andockstellen.
- Typen: `Querier` und `RegularDayMinutes` in Aufgabe 2 festgelegt, in Aufgabe 3 benutzt (`Querier` auch von `Check`); `Result` (mit `Running`), `Stopped` (mit `Stale`, `Regular`), `Opts`, `Entry`, `Change`, `StaleNote` in Aufgabe 3 festgelegt und in 4–7 gleich benutzt (`Result.Running` in 4 und 5, `Stopped.Stale`/`Regular`/`Minutes` in 4, 5 und 6); `WorkStopper` liegt in `timetracking` (Aufgabe 4), die Funktion dazu in `web` (Aufgabe 6); `permTimeAdmin` und die Schlüssel aus `pkg/appsettings` nur in Aufgabe 2; `timeNote` (Aufgabe 5) von Aufgabe 7 benutzt.
- Rechte: ein neues Recht `timetracking.admin` (Aufgabe 1 Migration, Aufgabe 2 Prüfung mit `gateEverywhere` und im Handler, Aufgabe 9 Handbuch und `### Sicherheit`); sonst unverändert.
- Nummern: 0.82.115 und Migration 257 überall vorläufig; beim Merge nach `main` die nächste freie Korrekturversion und Migrationsnummer.
