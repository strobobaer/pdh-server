-- Rechtskataster, Etappe 3 (Entwurf 28.12.2026): betriebliche Pflichten ohne Anlage – eigene Frist, Zuständige,
-- Abteilung und Nachweise. Wiederholbar, ändert keine Rechte.

ALTER TABLE legal_duties
    ADD COLUMN IF NOT EXISTS scope                TEXT NOT NULL DEFAULT 'plant',  -- plant = Vorlage für Anlagen, company = betrieblich
    -- RESTRICT: ohne Abteilung wäre die Pflicht auf einmal für alle sichtbar
    ADD COLUMN IF NOT EXISTS department_id        UUID REFERENCES departments(id) ON DELETE RESTRICT,
    ADD COLUMN IF NOT EXISTS assigned_to          UUID REFERENCES users(id) ON DELETE SET NULL, -- hauptzuständig (record_assignees)
    ADD COLUMN IF NOT EXISTS needs_file           BOOLEAN NOT NULL DEFAULT FALSE, -- „erledigt“ nur mit Datei
    ADD COLUMN IF NOT EXISTS last_done            DATE,
    ADD COLUMN IF NOT EXISTS next_due             DATE,                           -- die Frist; der Arbeitstag davor steht in due_shifts
    ADD COLUMN IF NOT EXISTS reminded_due         DATE,
    ADD COLUMN IF NOT EXISTS overdue_reminded_due DATE,
    ADD COLUMN IF NOT EXISTS ended_at             TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS ended_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS end_reason           TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS rev                  INT NOT NULL DEFAULT 1;         -- Stand: zählt bei jeder Änderung hoch

ALTER TABLE legal_duties DROP CONSTRAINT IF EXISTS legal_duties_kind_check;
ALTER TABLE legal_duties DROP CONSTRAINT IF EXISTS legal_duties_scope_kind;
ALTER TABLE legal_duties ADD CONSTRAINT legal_duties_scope_kind CHECK (
    (scope = 'plant' AND kind IN ('inspection', 'replacement', 'risk_assessment', 'acceptance')) OR
    (scope = 'company' AND kind IN ('instruction', 'report', 'risk_assessment', 'organization')));
ALTER TABLE legal_duties DROP CONSTRAINT IF EXISTS legal_duties_scope_fields;
ALTER TABLE legal_duties ADD CONSTRAINT legal_duties_scope_fields CHECK (
    scope = 'company' OR (department_id IS NULL AND assigned_to IS NULL AND last_done IS NULL AND next_due IS NULL AND ended_at IS NULL));
CREATE INDEX IF NOT EXISTS legal_duties_due ON legal_duties (next_due) WHERE scope = 'company' AND ended_at IS NULL;

-- Nachweise: bleiben erhalten. Eine Pflicht (und damit ihre Vorschrift) mit Nachweis ist nicht löschbar.
CREATE TABLE IF NOT EXISTS legal_duty_log (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    duty_id      UUID NOT NULL REFERENCES legal_duties(id) ON DELETE RESTRICT,
    done_on      DATE NOT NULL,
    result       TEXT NOT NULL CHECK (result IN ('done', 'partial')), -- partial: die Frist bleibt stehen
    note         TEXT NOT NULL DEFAULT '',
    done_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    done_by_name TEXT NOT NULL DEFAULT '',  -- bleibt, wenn das Konto gelöscht wird
    duty_title   TEXT NOT NULL DEFAULT '',  -- Bezeichnung und Fundstelle beim Erledigen
    duty_basis   TEXT NOT NULL DEFAULT '',
    due_before   DATE,                      -- Frist vorher und nachher
    due_after    DATE,
    token        UUID NOT NULL UNIQUE,      -- Kennung des Formulars: der zweite Klick bucht nichts
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS legal_duty_log_duty ON legal_duty_log (duty_id, done_on DESC);

-- ── Zuständige (record_assignees, wie 547) ──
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
        WHEN 'setup' THEN 'setup_times' WHEN 'project' THEN 'projects' WHEN 'it_asset' THEN 'it_assets'
        WHEN 'legal_duty' THEN 'legal_duties' END;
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

-- Die Pflicht ist kein Vorgang: den Hinweis „zuständig“ gibt das Programm selbst
CREATE OR REPLACE FUNCTION pdh_queue_task_assignees() RETURNS trigger AS $$
DECLARE rt text := COALESCE(NEW.ref_type, OLD.ref_type);
BEGIN
    IF current_setting('pdh.sync_silent', true) = '1'
        OR rt IN ('maintenance_plan', 'maintenance_visit', 'setup', 'it_asset', 'legal_duty') THEN
        RETURN NULL;
    END IF;
    IF rt = 'task' OR COALESCE(current_setting('pdh.assignee_sync', true), '') <> '1' THEN
        INSERT INTO record_change_queue (module, record_id, kind)
        VALUES (rt, COALESCE(NEW.ref_id, OLD.ref_id), 'assignees');
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_assignee_col_legal_duties ON legal_duties;
CREATE TRIGGER trg_assignee_col_legal_duties AFTER INSERT OR UPDATE OF assigned_to ON legal_duties
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_from_column('legal_duty');
DROP TRIGGER IF EXISTS trg_assignee_gone_legal_duties ON legal_duties;
CREATE TRIGGER trg_assignee_gone_legal_duties AFTER DELETE ON legal_duties
    FOR EACH ROW EXECUTE FUNCTION pdh_assignee_cleanup('legal_duty');

-- ── Fälligkeit nur an Arbeitstagen (wie 517) ──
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
    ELSIF t = 'legal_duty' THEN
        INSERT INTO due_dirty (ref_type, ref_id) VALUES (t, i);
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_due_legal_duties ON legal_duties;
CREATE TRIGGER trg_pdh_due_legal_duties AFTER INSERT OR UPDATE OF next_due, ended_at ON legal_duties
    FOR EACH ROW WHEN (NEW.scope = 'company') EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'legal_duty');
