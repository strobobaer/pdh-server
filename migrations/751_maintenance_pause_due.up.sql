-- Unterbrechen, während am Auftrag noch die Uhr oder Terminal-Arbeit einer anderen Person läuft: Der Auftrag bleibt
-- „in Arbeit“. pause_due merkt, dass er auf „wartet“ geht, sobald dort nichts mehr läuft (maint_session_job.go).
-- Jeder Statuswechsel macht den Merker gegenstandslos, deshalb leert ihn der Auslöser und nicht jeder einzelne Weg.
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS pause_due boolean NOT NULL DEFAULT false;

CREATE INDEX IF NOT EXISTS idx_mt_pause_due ON maintenance_tasks (id) WHERE pause_due;

CREATE OR REPLACE FUNCTION pdh_mt_pause_due_clear() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.pause_due := false;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS mt_pause_due_clear ON maintenance_tasks;
CREATE TRIGGER mt_pause_due_clear BEFORE UPDATE OF status ON maintenance_tasks
    FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION pdh_mt_pause_due_clear();
