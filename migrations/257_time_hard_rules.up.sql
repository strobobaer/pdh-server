-- 257_time_hard_rules.up.sql
-- Harte Regeln für Zeitbuchungen in der Datenbank (Zeit 1) und das Recht „Zeiterfassung verwalten“.
--
-- Der Auslöser trg_time_hard_rules an time_entries lehnt ab:
--   * Ende vor Beginn,
--   * Beginn oder Ende mehr als 5 Minuten in der Zukunft,
--   * Überschneidung mit einer anderen Buchung derselben Person (halboffen [Beginn, Ende); eine
--     laufende Buchung belegt ab ihrem Beginn) und mit einer laufenden Arbeit am Terminal
--     (work_sessions ohne Ende, höchstens 18 Stunden alt – älter gilt als vergessen).
-- Gleichzeitige Buchungen derselben Person laufen nacheinander: gleiche Sperre je Person wie
-- timecheck.Lock (Paket internal/core/timecheck) und das Terminal ('zeit:' || user_id). Das wirkt nur unter
-- READ COMMITTED (jede Anweisung nach der Sperre sieht den neuesten Stand); unter REPEATABLE READ oder
-- SERIALIZABLE sähe die Prüfung nach dem Warten einen alten Stand. Der Auslöser lehnt geänderte Zeiten dort ab.
-- Ablehnungen kommen im Programm als database.Refusal an (P0001, wie Migration 250).
--
-- Geprüft wird nur Neues und Geändertes: die Migration prüft keine vorhandene Zeile und ändert oder
-- löscht keine Zeitbuchung. Altzeilen mit Überschneidung, negativer Dauer oder mehreren laufenden
-- Zeiten bleiben stehen; Text, Anlage oder Tätigkeit einer Altzeile lassen sich weiter ändern.
-- Kein Auslöser an work_sessions: nur das Terminal legt laufende Arbeit an (unter derselben
-- Sperre), ihre Zeitbuchung entsteht erst beim Beenden und geht dann durch diesen Auslöser.
--
-- Recht „Zeiterfassung verwalten“ (timetracking.admin): Bereichsadministrator der Zeiterfassung,
-- schließt damit alle Rechte timetracking.* ein (heute timetracking.view_all). Vergeben an alle
-- Rollen und Einzelrechte mit system.manage_roles, in derselben Abteilung bzw. überall (Muster
-- Migration 193) – niemand verliert etwas. Die Regelarbeitszeit hat keine Zeile; die Vorgabe
-- 8 Stunden steht im Programm.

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
    IF current_setting('transaction_isolation') <> 'read committed' THEN
        RAISE EXCEPTION 'Zeitbuchungen lassen sich nur unter READ COMMITTED schreiben – sonst ist die Prüfung auf Überschneidungen nicht sicher.'
            USING ERRCODE = 'P0001';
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
