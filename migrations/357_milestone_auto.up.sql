-- 357_milestone_auto.up.sql
-- Meilensteine Paket 2: „erreicht, sobald alle verknüpften Aufgaben erledigt sind“ (je Meilenstein
-- auto_from_tasks). Eine Regel in der Datenbank, weil Aufgaben auf vielen Wegen erledigt und wieder
-- geöffnet werden (Seite, Board, Leitstand, Terminal, App, Verknüpfungen, Tageslauf); sie läuft in
-- derselben Transaktion wie die Änderung. Kein Auslöser bricht das Speichern einer Aufgabe ab.
-- Nur hinzufügend und wiederholbar; ältere Server arbeiten damit unverändert weiter.

-- Verworfen (Leitstand): geschlossen und archiviert, aber nie gelöst. Zählt nicht mit.
CREATE OR REPLACE FUNCTION pdh_milestone_task_discarded(status text, resolved_at timestamptz, archived_at timestamptz)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT status = 'closed' AND resolved_at IS NULL AND archived_at IS NOT NULL
$$;

-- Einen Meilenstein neu bewerten. Erst die Zeile sperren, dann zählen: zwei gleichzeitig erledigte
-- Aufgaben sehen sich so gegenseitig (READ COMMITTED, je Anweisung ein neuer Stand).
CREATE OR REPLACE FUNCTION pdh_milestone_eval(mid uuid) RETURNS void AS $$
DECLARE
    m        record;
    total    integer;
    done     integer;
    last_day date;
    msg      text;
    new_stat text;
BEGIN
    SELECT id, project_id, name, status, reached_date, auto_from_tasks INTO m
      FROM project_milestones WHERE id = mid FOR UPDATE;
    IF NOT FOUND OR NOT m.auto_from_tasks OR m.status = 'dropped' THEN
        RETURN;
    END IF;
    SELECT count(*),
           count(*) FILTER (WHERE t.status::text IN ('resolved', 'closed')),
           max((COALESCE(t.resolved_at, t.updated_at) AT TIME ZONE 'Europe/Berlin')::date)
               FILTER (WHERE t.status::text IN ('resolved', 'closed'))
      INTO total, done, last_day
      FROM project_milestone_tasks mt JOIN tasks t ON t.id = mt.task_id
     WHERE mt.milestone_id = mid AND t.project_id = m.project_id
       AND NOT pdh_milestone_task_discarded(t.status::text, t.resolved_at, t.archived_at);
    IF total = 0 THEN
        RETURN; -- ohne Aufgabe Handbetrieb
    END IF;
    IF done = total AND (m.status <> 'reached' OR m.reached_date IS DISTINCT FROM last_day) THEN
        new_stat := 'reached';
        UPDATE project_milestones SET status = 'reached', reached_date = last_day, updated_at = now() WHERE id = mid;
        msg := '„' || m.name || '“: automatisch erreicht am ' || to_char(last_day, 'DD.MM.YYYY') || ' – alle verknüpften Aufgaben sind erledigt';
    ELSIF done < total AND m.status = 'reached' THEN
        new_stat := 'open';
        UPDATE project_milestones SET status = 'open', reached_date = NULL, updated_at = now() WHERE id = mid;
        msg := '„' || m.name || '“: automatisch wieder offen – eine verknüpfte Aufgabe ist nicht erledigt';
    ELSE
        RETURN;
    END IF;
    INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message)
    VALUES ('milestone', mid, 'update', 'status', m.status, new_stat, msg),
           ('project', m.project_id, 'update', 'milestone', m.status, new_stat, 'Meilenstein: ' || msg);
END;
$$ LANGUAGE plpgsql;

-- Aufgabe geändert: Status, Lösungszeit, Archiv oder Projekt.
CREATE OR REPLACE FUNCTION pdh_milestone_on_task() RETURNS trigger AS $$
DECLARE mid uuid;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM project_milestone_tasks WHERE task_id = NEW.id) THEN
        RETURN NULL;
    END IF;
    BEGIN
        IF OLD.project_id IS DISTINCT FROM NEW.project_id THEN
            -- in ein anderes Projekt verschoben: die Verknüpfung gehört nicht mehr dazu
            DELETE FROM project_milestone_tasks mt USING project_milestones m
             WHERE mt.task_id = NEW.id AND m.id = mt.milestone_id AND m.project_id IS DISTINCT FROM NEW.project_id;
        END IF;
        FOR mid IN SELECT milestone_id FROM project_milestone_tasks WHERE task_id = NEW.id ORDER BY milestone_id LOOP
            PERFORM pdh_milestone_eval(mid);
        END LOOP;
    EXCEPTION WHEN OTHERS THEN
        RAISE WARNING 'meilenstein nach aufgabe %: %', NEW.id, SQLERRM;
    END;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_milestone_on_task ON tasks;
CREATE TRIGGER trg_milestone_on_task AFTER UPDATE ON tasks
    FOR EACH ROW
    WHEN (OLD.status IS DISTINCT FROM NEW.status OR OLD.resolved_at IS DISTINCT FROM NEW.resolved_at
          OR OLD.project_id IS DISTINCT FROM NEW.project_id OR (OLD.archived_at IS NULL) <> (NEW.archived_at IS NULL))
    EXECUTE FUNCTION pdh_milestone_on_task();

-- Verknüpfung geändert, Automatik umgestellt oder „Entfällt“ zurückgenommen. Erst am Ende der
-- Transaktion, damit der endgültige Stand zählt.
CREATE OR REPLACE FUNCTION pdh_milestone_on_link() RETURNS trigger AS $$
BEGIN
    BEGIN
        IF TG_OP = 'DELETE' THEN
            PERFORM pdh_milestone_eval(OLD.milestone_id);
        ELSE
            PERFORM pdh_milestone_eval(NEW.milestone_id);
        END IF;
    EXCEPTION WHEN OTHERS THEN
        RAISE WARNING 'meilenstein nach verknuepfung: %', SQLERRM;
    END;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_milestone_on_link ON project_milestone_tasks;
CREATE CONSTRAINT TRIGGER trg_milestone_on_link AFTER INSERT OR DELETE ON project_milestone_tasks
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION pdh_milestone_on_link();

CREATE OR REPLACE FUNCTION pdh_milestone_on_mode() RETURNS trigger AS $$
BEGIN
    BEGIN
        PERFORM pdh_milestone_eval(NEW.id);
    EXCEPTION WHEN OTHERS THEN
        RAISE WARNING 'meilenstein nach umstellung %: %', NEW.id, SQLERRM;
    END;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_milestone_on_mode ON project_milestones;
CREATE CONSTRAINT TRIGGER trg_milestone_on_mode AFTER UPDATE ON project_milestones
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
    WHEN (OLD.auto_from_tasks IS DISTINCT FROM NEW.auto_from_tasks OR (OLD.status = 'dropped' AND NEW.status <> 'dropped'))
    EXECUTE FUNCTION pdh_milestone_on_mode();
