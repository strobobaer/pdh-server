-- 544_record_assignees_more.up.sql
-- Mehrere Zuständige, Paket 2: Wartungsaufträge, Wartungspläne (Vorgabe für neue Aufträge),
-- Rüstzeiten, Projekte und IT-Geräte. Entwurf docs/superpowers/specs/2026-12-16-zustaendige-design.md.
--
-- Wie in 349: record_assignees ist die Liste (position 1 = hauptzuständig), assigned_to bleibt
-- immer die Hauptperson; die Auslöser halten beides gleich, egal welcher Weg schreibt.
-- Wiederholbar: nur hinzufügend; bestehende Zuweisungen werden ohne Verlust übernommen.

-- Kein Schreibzugriff zwischen Übernahme und Auslösern (die Migration läuft in einer Transaktion):
-- sonst fehlte eine gerade geänderte Zuweisung in der Liste. Reihenfolge wie im Programm: Plan vor Auftrag.
LOCK TABLE maintenance_plans, maintenance_tasks, setup_times, projects, it_assets IN SHARE ROW EXCLUSIVE MODE;

-- ── Übernahme (keine Änderung am Vorgang: keine Änderungshinweise) ──
-- läuft vor den neuen Auslösern; pdh.assignee_sync hält den Auslöser Tabelle → Spalte still
SELECT set_config('pdh.sync_silent', '1', true), set_config('pdh.assignee_sync', '1', true);
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'maintenance_task', id, assigned_to, 1 FROM maintenance_tasks WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'maintenance_plan', id, assigned_to, 1 FROM maintenance_plans WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'setup', id, assigned_to, 1 FROM setup_times WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'project', id, assigned_to, 1 FROM projects WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
INSERT INTO record_assignees (ref_type, ref_id, user_id, position)
SELECT 'it_asset', id, assigned_to, 1 FROM it_assets WHERE assigned_to IS NOT NULL
ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING;
SELECT set_config('pdh.sync_silent', '', true), set_config('pdh.assignee_sync', '', true);

-- ── Tabelle → Spalte: neue Arten ──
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

-- Änderungshinweis nur für Arten, die einen kennen: Plan, Rüstzeit und IT-Gerät haben keinen
-- (neu Zuständige von Rüstzeit und IT-Gerät benachrichtigt das Programm direkt).
CREATE OR REPLACE FUNCTION pdh_queue_task_assignees() RETURNS trigger AS $$
DECLARE rt text := COALESCE(NEW.ref_type, OLD.ref_type);
BEGIN
    IF current_setting('pdh.sync_silent', true) = '1' OR rt IN ('maintenance_plan', 'setup', 'it_asset') THEN
        RETURN NULL;
    END IF;
    IF rt = 'task' OR COALESCE(current_setting('pdh.assignee_sync', true), '') <> '1' THEN
        INSERT INTO record_change_queue (module, record_id, kind)
        VALUES (rt, COALESCE(NEW.ref_id, OLD.ref_id), 'assignees');
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- ── Auslöser je Tabelle: Spalte → Liste, Aufräumen beim Löschen ──
DO $$
DECLARE x record;
BEGIN
    FOR x IN SELECT * FROM (VALUES
        ('maintenance_tasks', 'maintenance_task'), ('maintenance_plans', 'maintenance_plan'),
        ('setup_times', 'setup'), ('projects', 'project'), ('it_assets', 'it_asset')) v(tab, rt)
    LOOP
        EXECUTE format('DROP TRIGGER IF EXISTS %I ON %I', 'trg_assignee_col_' || x.tab, x.tab);
        EXECUTE format('CREATE TRIGGER %I AFTER INSERT OR UPDATE OF assigned_to ON %I
            FOR EACH ROW EXECUTE FUNCTION pdh_assignee_from_column(%L)', 'trg_assignee_col_' || x.tab, x.tab, x.rt);
        EXECUTE format('DROP TRIGGER IF EXISTS %I ON %I', 'trg_assignee_gone_' || x.tab, x.tab);
        EXECUTE format('CREATE TRIGGER %I AFTER DELETE ON %I
            FOR EACH ROW EXECUTE FUNCTION pdh_assignee_cleanup(%L)', 'trg_assignee_gone_' || x.tab, x.tab, x.rt);
    END LOOP;
END $$;

-- ── Personen eines Projekts (259): auch die weiteren Zuständigen ──
CREATE OR REPLACE VIEW project_people AS
SELECT project_id, user_id FROM project_members
UNION
SELECT id, responsible_to FROM projects WHERE responsible_to IS NOT NULL
UNION
SELECT id, assigned_to FROM projects WHERE assigned_to IS NOT NULL
UNION
SELECT id, created_by FROM projects WHERE created_by IS NOT NULL
UNION
SELECT p.id, gm.user_id
  FROM projects p
  JOIN user_group_members gm ON gm.group_id = p.assigned_group_id
UNION
SELECT ref_id, user_id FROM record_assignees WHERE ref_type = 'project';
