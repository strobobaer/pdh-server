-- 547_visit_assignees.up.sql
-- Mehrere Zuständige, Paket 3: geplante Wartungstermine (Jahresplan) führen eine eigene Liste, weil jeder
-- Termin einzeln besetzt werden kann. Entwurf docs/superpowers/specs/2026-12-16-zustaendige-design.md.
--
-- Wie in 349 und 544: record_assignees ist die Liste (position 1 = hauptzuständig), assigned_to bleibt die
-- Hauptperson; die Auslöser halten beides gleich. Wiederholbar: nur hinzufügend.

-- kein Schreibzugriff zwischen Übernahme und Auslösern; Reihenfolge wie im Programm: Plan vor Termin
LOCK TABLE maintenance_plans, maintenance_visits IN SHARE ROW EXCLUSIVE MODE;

-- ── Übernahme (keine Änderungshinweise) ──
SELECT set_config('pdh.sync_silent', '1', true), set_config('pdh.assignee_sync', '1', true);
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'maintenance_visit', id, assigned_to, 1 FROM maintenance_visits WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
-- nicht von Hand besetzte Termine folgen dem Plan: auch dessen weitere (aktive) Zuständige
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'maintenance_visit', v.id, ra.user_id, ra.position + 1
  FROM maintenance_visits v
  JOIN record_assignees ra ON ra.ref_type = 'maintenance_plan' AND ra.ref_id = v.plan_id
  JOIN maintenance_plans p ON p.id = v.plan_id AND p.assigned_to IS DISTINCT FROM ra.user_id
  JOIN users u ON u.id = ra.user_id AND u.active
 WHERE v.state = 'planned' AND NOT v.staff_manual AND v.assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
SELECT set_config('pdh.sync_silent', '', true), set_config('pdh.assignee_sync', '', true);

-- ── Tabelle → Spalte: Wartungstermin dazu ──
CREATE OR REPLACE FUNCTION pdh_assignee_to_column() RETURNS trigger AS $$
DECLARE rt text; rid uuid; main uuid; tab text;
BEGIN
    IF current_setting('pdh.assignee_sync', true) = '1' THEN
        RETURN NULL;
    END IF;
    rt := COALESCE(NEW.ref_type, OLD.ref_type);
    rid := COALESCE(NEW.ref_id, OLD.ref_id);
    tab := CASE rt
        WHEN 'ticket' THEN 'tickets' WHEN 'fault' THEN 'faults' WHEN 'task' THEN 'tasks'
        WHEN 'maintenance_task' THEN 'maintenance_tasks' WHEN 'maintenance_plan' THEN 'maintenance_plans'
        WHEN 'maintenance_visit' THEN 'maintenance_visits'
        WHEN 'setup' THEN 'setup_times' WHEN 'project' THEN 'projects' WHEN 'it_asset' THEN 'it_assets' END;
    IF tab IS NULL THEN
        RETURN NULL;
    END IF;
    PERFORM set_config('pdh.assignee_sync', '1', true);
    SELECT user_id INTO main FROM record_assignees
     WHERE ref_type = rt AND ref_id = rid ORDER BY position, created_at, user_id LIMIT 1;
    EXECUTE format('UPDATE %I SET assigned_to = $1 WHERE id = $2 AND assigned_to IS DISTINCT FROM $1', tab) USING main, rid;
    PERFORM set_config('pdh.assignee_sync', '', true);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Der geplante Termin ist noch kein Vorgang: kein Änderungshinweis (den gibt der Auftrag)
CREATE OR REPLACE FUNCTION pdh_queue_task_assignees() RETURNS trigger AS $$
DECLARE rt text := COALESCE(NEW.ref_type, OLD.ref_type);
BEGIN
    IF current_setting('pdh.sync_silent', true) = '1' OR rt IN ('maintenance_plan', 'maintenance_visit', 'setup', 'it_asset') THEN
        RETURN NULL;
    END IF;
    IF rt = 'task' OR COALESCE(current_setting('pdh.assignee_sync', true), '') <> '1' THEN
        INSERT INTO record_change_queue (module, record_id, kind)
        VALUES (rt, COALESCE(NEW.ref_id, OLD.ref_id), 'assignees');
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- ── Auslöser: Spalte → Liste, Aufräumen beim Löschen ──
DROP TRIGGER IF EXISTS trg_assignee_col_maintenance_visits ON maintenance_visits;
CREATE TRIGGER trg_assignee_col_maintenance_visits AFTER INSERT OR UPDATE OF assigned_to ON maintenance_visits
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_from_column('maintenance_visit');
DROP TRIGGER IF EXISTS trg_assignee_gone_maintenance_visits ON maintenance_visits;
CREATE TRIGGER trg_assignee_gone_maintenance_visits AFTER DELETE ON maintenance_visits
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_cleanup('maintenance_visit');
