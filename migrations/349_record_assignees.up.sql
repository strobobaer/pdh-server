-- 349_record_assignees.up.sql
-- Ein Verantwortlicher, mehrere Zuständige (Paket 1: Aufgaben, Tickets, Störungen).
-- Entwurf docs/superpowers/specs/2026-12-16-zustaendige-design.md.
--
-- record_assignees ist die gemeinsame Liste der Zuständigen (position 1 = Hauptzuständiger).
-- Die Spalte assigned_to bleibt bei Tickets und Störungen bestehen und kommt bei Aufgaben
-- neu dazu: sie ist immer der Hauptzuständige. Zwei Auslöser halten Spalte und Tabelle
-- gleich, egal welcher Weg schreibt (die vielen Einzelzuweisungen im Programm laufen so
-- unverändert weiter). task_assignees wird zur Lese-Sicht samt Schreib-Auslösern,
-- damit ältere Abfragen und Tests weiter funktionieren.
-- Wiederholbar: nur hinzufügend; vorhandene Zuweisungen werden ohne Verlust übernommen.

CREATE TABLE IF NOT EXISTS record_assignees (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    ref_type   text NOT NULL,
    ref_id     uuid NOT NULL,
    user_id    uuid NOT NULL REFERENCES users(id),
    position   integer NOT NULL DEFAULT 1 CHECK (position >= 1),
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (ref_type, ref_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_record_assignees_ref  ON record_assignees (ref_type, ref_id, position);
CREATE INDEX IF NOT EXISTS idx_record_assignees_user ON record_assignees (user_id, ref_type);

ALTER TABLE tasks ADD COLUMN IF NOT EXISTS assigned_to uuid REFERENCES users(id);

-- ── Übernahme ────────────────────────────────────────────────
-- Die Übernahme ist keine Änderung am Vorgang: keine Änderungshinweise
SELECT set_config('pdh.sync_silent', '1', true);
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
                WHERE c.relname = 'task_assignees' AND c.relkind = 'r' AND n.nspname = current_schema()) THEN
        INSERT INTO record_assignees (ref_type, ref_id, user_id, position, created_at)
        SELECT 'task', ta.task_id, ta.user_id,
               row_number() OVER (PARTITION BY ta.task_id ORDER BY ta.created_at, ta.user_id), ta.created_at
          FROM task_assignees ta
        ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
        DROP TABLE task_assignees;
    END IF;
END $$;

INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'ticket', id, assigned_to, 1 FROM tickets WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'fault', id, assigned_to, 1 FROM faults WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;

UPDATE tasks t SET assigned_to = m.user_id
  FROM (SELECT DISTINCT ON (ref_id) ref_id, user_id FROM record_assignees
         WHERE ref_type = 'task' ORDER BY ref_id, position, created_at, user_id) m
 WHERE t.id = m.ref_id AND t.assigned_to IS DISTINCT FROM m.user_id;
SELECT set_config('pdh.sync_silent', '', true);

-- ── Spalte → Tabelle (ein Weg schreibt assigned_to) ───────────
-- pdh.assignee_sync (nur in der Transaktion) verhindert, dass sich die beiden Auslöser
-- gegenseitig aufrufen.
CREATE OR REPLACE FUNCTION pdh_assignee_from_column() RETURNS trigger AS $$
DECLARE rt text := TG_ARGV[0]; main uuid;
BEGIN
    IF current_setting('pdh.assignee_sync', true) = '1' THEN
        RETURN NULL; -- Folge des anderen Auslösers
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF NEW.assigned_to IS NOT DISTINCT FROM OLD.assigned_to THEN
            RETURN NULL;
        END IF;
    END IF;
    PERFORM set_config('pdh.assignee_sync', '1', true);
    IF TG_OP = 'UPDATE' AND OLD.assigned_to IS NOT NULL THEN
        -- der bisherige Hauptzuständige wird ersetzt; von Hand ergänzte Personen bleiben
        DELETE FROM record_assignees
         WHERE ref_type = rt AND ref_id = NEW.id AND user_id = OLD.assigned_to
           AND position = (SELECT min(position) FROM record_assignees WHERE ref_type = rt AND ref_id = NEW.id);
    END IF;
    IF NEW.assigned_to IS NOT NULL THEN
        UPDATE record_assignees SET position = position + 1
         WHERE ref_type = rt AND ref_id = NEW.id AND user_id <> NEW.assigned_to;
        INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
        VALUES (rt, NEW.id, NEW.assigned_to, 1)
        ON CONFLICT (ref_type, ref_id, user_id) DO UPDATE SET position = 1;
    ELSE
        -- Spalte geleert, weitere Zuständige da: der nächste rückt nach
        SELECT user_id INTO main FROM record_assignees
         WHERE ref_type = rt AND ref_id = NEW.id ORDER BY position, created_at, user_id LIMIT 1;
        IF main IS NOT NULL THEN
            EXECUTE format('UPDATE %I SET assigned_to = $1 WHERE id = $2', TG_TABLE_NAME) USING main, NEW.id;
        END IF;
    END IF;
    PERFORM set_config('pdh.assignee_sync', '', true);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_assignee_col_tickets ON tickets;
CREATE TRIGGER trg_assignee_col_tickets AFTER INSERT OR UPDATE OF assigned_to ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_from_column('ticket');
DROP TRIGGER IF EXISTS trg_assignee_col_faults ON faults;
CREATE TRIGGER trg_assignee_col_faults AFTER INSERT OR UPDATE OF assigned_to ON faults
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_from_column('fault');
DROP TRIGGER IF EXISTS trg_assignee_col_tasks ON tasks;
CREATE TRIGGER trg_assignee_col_tasks AFTER INSERT OR UPDATE OF assigned_to ON tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_from_column('task');

-- ── Tabelle → Spalte (Hauptzuständiger = kleinste position) ──
CREATE OR REPLACE FUNCTION pdh_assignee_to_column() RETURNS trigger AS $$
DECLARE rt text; rid uuid; main uuid;
BEGIN
    IF current_setting('pdh.assignee_sync', true) = '1' THEN
        RETURN NULL;
    END IF;
    PERFORM set_config('pdh.assignee_sync', '1', true);
    rt := COALESCE(NEW.ref_type, OLD.ref_type);
    rid := COALESCE(NEW.ref_id, OLD.ref_id);
    SELECT user_id INTO main FROM record_assignees
     WHERE ref_type = rt AND ref_id = rid ORDER BY position, created_at, user_id LIMIT 1;
    IF rt = 'ticket' THEN
        UPDATE tickets SET assigned_to = main WHERE id = rid AND assigned_to IS DISTINCT FROM main;
    ELSIF rt = 'fault' THEN
        UPDATE faults SET assigned_to = main WHERE id = rid AND assigned_to IS DISTINCT FROM main;
    ELSIF rt = 'task' THEN
        UPDATE tasks SET assigned_to = main WHERE id = rid AND assigned_to IS DISTINCT FROM main;
    END IF;
    PERFORM set_config('pdh.assignee_sync', '', true);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_assignee_tab ON record_assignees;
CREATE TRIGGER trg_assignee_tab AFTER INSERT OR UPDATE OF position OR DELETE ON record_assignees
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_to_column();

-- Änderungshinweis wie bisher bei Aufgaben (task_assignees), jetzt auch für Tickets und
-- Störungen. Deren Spaltenwechsel meldet schon der Auslöser am Vorgang (kein zweiter Hinweis).
CREATE OR REPLACE FUNCTION pdh_queue_task_assignees() RETURNS trigger AS $$
BEGIN
    IF current_setting('pdh.sync_silent', true) = '1' THEN
        RETURN NULL;
    END IF;
    IF COALESCE(NEW.ref_type, OLD.ref_type) = 'task'
       OR COALESCE(current_setting('pdh.assignee_sync', true), '') <> '1' THEN
        INSERT INTO record_change_queue (module, record_id, kind)
        VALUES (COALESCE(NEW.ref_type, OLD.ref_type), COALESCE(NEW.ref_id, OLD.ref_id), 'assignees');
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_pdh_change_task_assignees ON record_assignees;
CREATE TRIGGER trg_pdh_change_task_assignees AFTER INSERT OR DELETE ON record_assignees
    FOR EACH ROW EXECUTE FUNCTION pdh_queue_task_assignees();

-- Aufräumen beim Löschen des Vorgangs
CREATE OR REPLACE FUNCTION pdh_assignee_cleanup() RETURNS trigger AS $$
DECLARE before text := COALESCE(current_setting('pdh.assignee_sync', true), '');
BEGIN
    -- ein gelöschter Vorgang meldet keinen Änderungshinweis mehr (Aufgaben wie bisher)
    PERFORM set_config('pdh.assignee_sync', '1', true);
    DELETE FROM record_assignees WHERE ref_type = TG_ARGV[0] AND ref_id = OLD.id;
    PERFORM set_config('pdh.assignee_sync', before, true);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_assignee_gone_tickets ON tickets;
CREATE TRIGGER trg_assignee_gone_tickets AFTER DELETE ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_cleanup('ticket');
DROP TRIGGER IF EXISTS trg_assignee_gone_faults ON faults;
CREATE TRIGGER trg_assignee_gone_faults AFTER DELETE ON faults
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_cleanup('fault');
DROP TRIGGER IF EXISTS trg_assignee_gone_tasks ON tasks;
CREATE TRIGGER trg_assignee_gone_tasks AFTER DELETE ON tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_cleanup('task');

-- ── task_assignees als Sicht (nur noch Lesen und die alten Schreibwege) ──
CREATE OR REPLACE VIEW task_assignees AS
    SELECT ref_id AS task_id, user_id, created_at, position
      FROM record_assignees WHERE ref_type = 'task';

CREATE OR REPLACE FUNCTION pdh_task_assignees_write() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
        VALUES ('task', NEW.task_id, NEW.user_id,
                COALESCE((SELECT max(position) FROM record_assignees WHERE ref_type = 'task' AND ref_id = NEW.task_id), 0) + 1)
        ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
        RETURN NEW;
    END IF;
    DELETE FROM record_assignees WHERE ref_type = 'task' AND ref_id = OLD.task_id AND user_id = OLD.user_id;
    RETURN OLD;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_task_assignees_ins ON task_assignees;
CREATE TRIGGER trg_task_assignees_ins INSTEAD OF INSERT ON task_assignees
    FOR EACH ROW EXECUTE FUNCTION pdh_task_assignees_write();
DROP TRIGGER IF EXISTS trg_task_assignees_del ON task_assignees;
CREATE TRIGGER trg_task_assignees_del INSTEAD OF DELETE ON task_assignees
    FOR EACH ROW EXECUTE FUNCTION pdh_task_assignees_write();
