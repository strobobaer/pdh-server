-- Fälligkeiten nur an Arbeitstagen, Teil 2 (Prüfpflichten, Messmittel, Leihen, Meilensteine, KVP,
-- Dokumentenprüfung, Wiedervorlage). Keine neuen Spalten: due_shifts aus 495 reicht. Diese Migration merkt nur
-- vor, was der Nachlauf neu prüfen muss; die Umstellung vorhandener Termine macht der Nachlauf. Wiederholbar.

-- TG_ARGV[0]: Schlüsselspalte, ab TG_ARGV[1]: die Arten der Zeile
CREATE OR REPLACE FUNCTION pdh_due_dirty_kinds() RETURNS trigger AS $$
BEGIN
    FOR i IN 1 .. TG_NARGS - 1 LOOP
        INSERT INTO due_dirty (ref_type, ref_id) VALUES (TG_ARGV[i], (to_jsonb(NEW) ->> TG_ARGV[0])::uuid);
    END LOOP;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Zuständige: auch die Wiedervorlage des Tickets bzw. der Aufgabe
CREATE OR REPLACE FUNCTION pdh_due_dirty_assignee() RETURNS trigger AS $$
DECLARE
    t text;
    i uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        t := OLD.ref_type; i := OLD.ref_id;
    ELSE
        t := NEW.ref_type; i := NEW.ref_id;
    END IF;
    IF t IN ('ticket', 'task') THEN
        INSERT INTO due_dirty (ref_type, ref_id) VALUES (t, i), ('wait_' || t, i);
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Stillstand: auch die Wiedervorlage des Vorgangs
CREATE OR REPLACE FUNCTION pdh_due_dirty_downtime() RETURNS trigger AS $$
DECLARE
    k text;
    i uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        k := OLD.planned_kind; i := OLD.planned_id;
    ELSE
        k := NEW.planned_kind; i := NEW.planned_id;
    END IF;
    IF i IS NOT NULL THEN
        INSERT INTO due_dirty (ref_type, ref_id) VALUES (CASE k WHEN 'maintenance' THEN 'maintenance_task' ELSE k END, i);
        IF k IN ('ticket', 'task', 'maintenance') THEN
            INSERT INTO due_dirty (ref_type, ref_id) VALUES ('wait_' || k, i);
        END IF;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_due_wait_tickets ON tickets;
CREATE TRIGGER trg_pdh_due_wait_tickets AFTER INSERT OR UPDATE OF wait_until, status, plant_stopped, assigned_to ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'wait_ticket');
DROP TRIGGER IF EXISTS trg_pdh_due_wait_tasks ON tasks;
CREATE TRIGGER trg_pdh_due_wait_tasks AFTER INSERT OR UPDATE OF wait_until, status, stop_from, stop_to ON tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'wait_task');
DROP TRIGGER IF EXISTS trg_pdh_due_wait_maintenance ON maintenance_tasks;
CREATE TRIGGER trg_pdh_due_wait_maintenance AFTER INSERT OR UPDATE OF wait_until, status, stop_from, stop_to, assigned_to ON maintenance_tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'wait_maintenance');
DROP TRIGGER IF EXISTS trg_pdh_due_obligations ON infra_obligations;
CREATE TRIGGER trg_pdh_due_obligations AFTER INSERT OR UPDATE OF next_due, responsible_to, status ON infra_obligations
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'obligation');
DROP TRIGGER IF EXISTS trg_pdh_due_gauges ON gauges;
CREATE TRIGGER trg_pdh_due_gauges AFTER INSERT OR UPDATE OF next_due, responsible_to, status, active, hidden_at ON gauges
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'gauge');
DROP TRIGGER IF EXISTS trg_pdh_due_bm_loans ON bm_loans;
CREATE TRIGGER trg_pdh_due_bm_loans AFTER INSERT OR UPDATE OF due_on ON bm_loans
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('movement_id', 'bm_loan');
DROP TRIGGER IF EXISTS trg_pdh_due_milestones ON project_milestones;
CREATE TRIGGER trg_pdh_due_milestones AFTER INSERT OR UPDATE OF planned_date, forecast_date, responsible_id, status, reached_date ON project_milestones
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'milestone');
DROP TRIGGER IF EXISTS trg_pdh_due_kvp ON kvp_ideas;
CREATE TRIGGER trg_pdh_due_kvp AFTER INSERT OR UPDATE OF due_date, feedback_due, status, responsible_to, reviewer_id ON kvp_ideas
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'kvp', 'kvp_feedback');
DROP TRIGGER IF EXISTS trg_pdh_due_kvp_actions ON kvp_actions;
CREATE TRIGGER trg_pdh_due_kvp_actions AFTER INSERT OR UPDATE OF due_date, responsible_id, done_at ON kvp_actions
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'kvp_action');
DROP TRIGGER IF EXISTS trg_pdh_due_ms_documents ON ms_documents;
CREATE TRIGGER trg_pdh_due_ms_documents AFTER INSERT OR UPDATE OF next_review, owner_id, withdrawn_at ON ms_documents
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'ms_document');

-- Liste und Widget: das Seitenrecht bekommt auch, wer eine der neuen Arten sehen oder bearbeiten darf.
-- Was darin steht, bestimmt allein die Sicht auf den Datensatz. Die Terminal-Rolle bleibt schmal.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, n.id,
       CASE WHEN bool_or(rp.department_id IS NULL) OR count(DISTINCT rp.department_id) > 1 THEN NULL
            ELSE (array_agg(rp.department_id))[1] END
  FROM role_permissions rp
  JOIN permissions p ON p.id = rp.permission_id AND p.key IN
       ('infrastructure.view', 'infrastructure.edit', 'infrastructure.obligations', 'gauges.view', 'gauges.edit', 'gauges.admin',
        'bm.issue', 'bm.admin', 'bm.approve', 'projects.view', 'projects.edit', 'projects.admin',
        'kvp.view', 'kvp.manage', 'kvp.admin', 'ms.view', 'ms.edit', 'ms.manage', 'ms.admin')
 CROSS JOIN (SELECT id FROM permissions WHERE key = 'due.view') n
 WHERE rp.role_id NOT IN (SELECT id FROM roles WHERE key = 'terminal')
 GROUP BY rp.role_id, n.id
ON CONFLICT (role_id, permission_id) DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, n.id, true,
       CASE WHEN bool_or(up.department_id IS NULL) OR count(DISTINCT up.department_id) > 1 THEN NULL
            ELSE (array_agg(up.department_id))[1] END
  FROM user_permissions up
  JOIN permissions p ON p.id = up.permission_id AND p.key IN
       ('infrastructure.view', 'infrastructure.edit', 'infrastructure.obligations', 'gauges.view', 'gauges.edit', 'gauges.admin',
        'bm.issue', 'bm.admin', 'bm.approve', 'projects.view', 'projects.edit', 'projects.admin',
        'kvp.view', 'kvp.manage', 'kvp.admin', 'ms.view', 'ms.edit', 'ms.manage', 'ms.admin')
  JOIN users u ON u.id = up.user_id AND u.role::text <> 'terminal'
 CROSS JOIN (SELECT id FROM permissions WHERE key = 'due.view') n
 WHERE up.granted
 GROUP BY up.user_id, n.id
ON CONFLICT (user_id, permission_id) DO NOTHING;
