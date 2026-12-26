-- Fälligkeiten nur an Arbeitstagen (0.82.442, Entwurf 2026-12-26-faelligkeit-arbeitstage-design.md).
-- due_shifts hält je Vorgang den gerechneten und den gesetzten Tag; due_dirty merkt vor, was der
-- Nachlauf neu prüfen muss. Die Umstellung vorhandener Termine macht der Nachlauf, nicht diese Migration.
-- Störungen sind ausgenommen. Wiederholbar.

CREATE TABLE IF NOT EXISTS due_shifts (
    ref_type         text NOT NULL,
    ref_id           uuid NOT NULL,
    planned_day      date NOT NULL,          -- gerechneter bzw. eingegebener Tag
    set_day          date NOT NULL,          -- gesetzter Tag; passt er nicht zum Vorgang, ist der Eintrag überholt
    reason           text NOT NULL DEFAULT '',
    protected        boolean NOT NULL DEFAULT false, -- erkannter Handtermin: nie verschieben
    confirm_open     boolean NOT NULL DEFAULT false, -- „Bitte bestätigen“
    confirmed_by     uuid REFERENCES users(id) ON DELETE SET NULL,
    confirmed_at     timestamptz,
    away             boolean NOT NULL DEFAULT false, -- Person länger weg
    away_notified_at timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (ref_type, ref_id)
);

-- ref_type '' = alles prüfen
CREATE TABLE IF NOT EXISTS due_dirty (
    ref_type text NOT NULL DEFAULT '',
    ref_id   uuid,
    at       timestamptz NOT NULL DEFAULT now(), -- frühestens dann (Wiederholung nach Fehler: später)
    initial  boolean NOT NULL DEFAULT false      -- bei der Umstellung fehlgeschlagen
);

CREATE OR REPLACE FUNCTION pdh_due_dirty_all() RETURNS trigger AS $$
BEGIN
    INSERT INTO due_dirty (ref_type) VALUES ('');
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION pdh_due_dirty_row() RETURNS trigger AS $$
BEGIN
    INSERT INTO due_dirty (ref_type, ref_id) VALUES (TG_ARGV[0], NEW.id);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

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
        INSERT INTO due_dirty (ref_type, ref_id) VALUES (t, i);
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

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
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_due_tickets ON tickets;
CREATE TRIGGER trg_pdh_due_tickets AFTER INSERT OR UPDATE OF due_date, plant_stopped, status, assigned_to ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_row('ticket');
DROP TRIGGER IF EXISTS trg_pdh_due_tasks ON tasks;
CREATE TRIGGER trg_pdh_due_tasks AFTER INSERT OR UPDATE OF due_date, stop_from, stop_to, status ON tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_row('task');
DROP TRIGGER IF EXISTS trg_pdh_due_maintenance ON maintenance_tasks;
CREATE TRIGGER trg_pdh_due_maintenance AFTER INSERT OR UPDATE OF due_date, stop_from, stop_to, status, assigned_to ON maintenance_tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_row('maintenance_task');
DROP TRIGGER IF EXISTS trg_pdh_due_visits ON maintenance_visits;
CREATE TRIGGER trg_pdh_due_visits AFTER UPDATE OF assigned_to ON maintenance_visits
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_row('maintenance_visit');
DROP TRIGGER IF EXISTS trg_pdh_due_assignees ON record_assignees;
CREATE TRIGGER trg_pdh_due_assignees AFTER INSERT OR UPDATE OR DELETE ON record_assignees
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_assignee();
DROP TRIGGER IF EXISTS trg_pdh_due_downtimes ON downtimes;
CREATE TRIGGER trg_pdh_due_downtimes AFTER INSERT OR UPDATE OR DELETE ON downtimes
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_downtime();
DROP TRIGGER IF EXISTS trg_pdh_due_absences ON absences;
CREATE TRIGGER trg_pdh_due_absences AFTER INSERT OR UPDATE OR DELETE ON absences
    FOR EACH STATEMENT EXECUTE FUNCTION pdh_due_dirty_all();
DROP TRIGGER IF EXISTS trg_pdh_due_closures ON planner_closures;
CREATE TRIGGER trg_pdh_due_closures AFTER INSERT OR UPDATE OR DELETE ON planner_closures
    FOR EACH STATEMENT EXECUTE FUNCTION pdh_due_dirty_all();
DROP TRIGGER IF EXISTS trg_pdh_due_holiday_state ON app_settings;
CREATE TRIGGER trg_pdh_due_holiday_state AFTER INSERT OR UPDATE ON app_settings
    FOR EACH ROW WHEN (NEW.key = 'planner_holiday_state') EXECUTE FUNCTION pdh_due_dirty_all();

-- Liste und Widget „Verschobene Fälligkeiten“: Seitenrecht. Was darin steht, bestimmt allein die Sicht auf die
-- Vorgänge. Es bekommt, wer Tickets, Aufgaben oder Wartungen ansehen, bearbeiten oder abschließen darf.
-- Je Rolle bzw. Person gibt es nur einen Eintrag (Primärschlüssel), also nur eine Abteilung: kommen mehrere
-- zusammen oder ein Eintrag ohne Abteilung, gilt die Seite ohne Abteilung. Die Terminal-Rolle bleibt schmal.
INSERT INTO permissions (key, label, category) VALUES
    ('due.view', 'Verschobene Fälligkeiten ansehen', 'Vorgänge')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, n.id,
       CASE WHEN bool_or(rp.department_id IS NULL) OR count(DISTINCT rp.department_id) > 1 THEN NULL
            ELSE (array_agg(rp.department_id))[1] END
  FROM role_permissions rp
  JOIN permissions p ON p.id = rp.permission_id AND p.key IN
       ('tickets.view', 'tickets.edit', 'tickets.resolve', 'tickets.admin', 'tasks.view', 'tasks.edit', 'tasks.admin',
        'maintenance.view', 'maintenance.edit', 'maintenance.complete', 'maintenance.admin')
 CROSS JOIN (SELECT id FROM permissions WHERE key = 'due.view') n
 WHERE rp.role_id NOT IN (SELECT id FROM roles WHERE key = 'terminal')
 GROUP BY rp.role_id, n.id
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- eigene (erlaubte) Einzelrechte einer Person entsprechend
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, n.id, true,
       CASE WHEN bool_or(up.department_id IS NULL) OR count(DISTINCT up.department_id) > 1 THEN NULL
            ELSE (array_agg(up.department_id))[1] END
  FROM user_permissions up
  JOIN permissions p ON p.id = up.permission_id AND p.key IN
       ('tickets.view', 'tickets.edit', 'tickets.resolve', 'tickets.admin', 'tasks.view', 'tasks.edit', 'tasks.admin',
        'maintenance.view', 'maintenance.edit', 'maintenance.complete', 'maintenance.admin')
  JOIN users u ON u.id = up.user_id AND u.role::text <> 'terminal'
 CROSS JOIN (SELECT id FROM permissions WHERE key = 'due.view') n
 WHERE up.granted
 GROUP BY up.user_id, n.id
ON CONFLICT (user_id, permission_id) DO NOTHING;
