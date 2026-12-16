-- Wiedervorlage bei wartenden Vorgängen (Entwurf 2026-12-16): Termin, Wartegrund und der
-- Termin, zu dem schon benachrichtigt wurde.
ALTER TABLE faults ADD COLUMN IF NOT EXISTS wait_until DATE, ADD COLUMN IF NOT EXISTS wait_reason TEXT, ADD COLUMN IF NOT EXISTS wait_notified DATE;
ALTER TABLE tickets ADD COLUMN IF NOT EXISTS wait_until DATE, ADD COLUMN IF NOT EXISTS wait_reason TEXT, ADD COLUMN IF NOT EXISTS wait_notified DATE;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS wait_until DATE, ADD COLUMN IF NOT EXISTS wait_reason TEXT, ADD COLUMN IF NOT EXISTS wait_notified DATE;
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS wait_until DATE, ADD COLUMN IF NOT EXISTS wait_reason TEXT, ADD COLUMN IF NOT EXISTS wait_notified DATE;

-- Außerhalb von „Wartet“ (und im Archiv) gibt es keine Wiedervorlage. Der Auslöser räumt nur
-- auf und bricht nie ein Speichern ab; die Historie behält den Termin.
CREATE OR REPLACE FUNCTION pdh_wait_clear() RETURNS trigger AS $$
BEGIN
    IF NEW.status::text IS DISTINCT FROM 'pending' OR NEW.archived_at IS NOT NULL THEN
        NEW.wait_until := NULL;
        NEW.wait_reason := NULL;
        NEW.wait_notified := NULL;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Name nach trg_pdh_reopen_*: Auslöser laufen alphabetisch.
DROP TRIGGER IF EXISTS trg_wait_clear ON faults;
CREATE TRIGGER trg_wait_clear BEFORE INSERT OR UPDATE ON faults FOR EACH ROW EXECUTE FUNCTION pdh_wait_clear();
DROP TRIGGER IF EXISTS trg_wait_clear ON tickets;
CREATE TRIGGER trg_wait_clear BEFORE INSERT OR UPDATE ON tickets FOR EACH ROW EXECUTE FUNCTION pdh_wait_clear();
DROP TRIGGER IF EXISTS trg_wait_clear ON tasks;
CREATE TRIGGER trg_wait_clear BEFORE INSERT OR UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION pdh_wait_clear();
DROP TRIGGER IF EXISTS trg_wait_clear ON maintenance_tasks;
CREATE TRIGGER trg_wait_clear BEFORE INSERT OR UPDATE ON maintenance_tasks FOR EACH ROW EXECUTE FUNCTION pdh_wait_clear();

CREATE INDEX IF NOT EXISTS idx_faults_wait ON faults (wait_until) WHERE wait_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tickets_wait ON tickets (wait_until) WHERE wait_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_wait ON tasks (wait_until) WHERE wait_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_maintenance_tasks_wait ON maintenance_tasks (wait_until) WHERE wait_until IS NOT NULL;

-- Bestand: wartende Vorgänge, deren letzte Leitstand-Aktion „Warten“ mit Datum war, bekommen
-- dieses Datum als Wiedervorlage (die damals überschriebene Fälligkeit bleibt, wie sie ist) –
-- nur, wenn der Status laut Verlauf seit dieser Aktion nicht mehr geändert wurde. Vergangene
-- Termine gelten als schon gemeldet: kein Nachrichtenschwall nach dem Einspielen, die Marke
-- „Wiedervorlage fällig“ erscheint trotzdem. Ohne Änderungshinweise an die Benutzer.
SELECT set_config('pdh.sync_silent', '1', true);
CREATE TEMP TABLE pdh_wait_backfill ON COMMIT DROP AS
    SELECT b.ref_type, b.ref_id, b.follow_up_date FROM (
        SELECT DISTINCT ON (ref_type, ref_id) ref_type, ref_id, action, follow_up_date, created_at
          FROM global_dashboard_actions ORDER BY ref_type, ref_id, created_at DESC) b
     WHERE b.action = 'wait' AND b.follow_up_date IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM record_history h
         WHERE h.ref_type = CASE b.ref_type WHEN 'maintenance' THEN 'maintenance_task' ELSE b.ref_type END
           AND h.ref_id = b.ref_id AND h.created_at > b.created_at
           AND (h.field_name = 'status' OR h.action IN ('status', 'resolved', 'reopen')));
UPDATE faults x SET wait_until = b.follow_up_date,
       wait_notified = CASE WHEN b.follow_up_date < CURRENT_DATE THEN b.follow_up_date END
  FROM pdh_wait_backfill b
 WHERE b.ref_type = 'fault' AND b.ref_id = x.id AND x.status::text = 'pending' AND x.archived_at IS NULL;
UPDATE tickets x SET wait_until = b.follow_up_date,
       wait_notified = CASE WHEN b.follow_up_date < CURRENT_DATE THEN b.follow_up_date END
  FROM pdh_wait_backfill b
 WHERE b.ref_type = 'ticket' AND b.ref_id = x.id AND x.status::text = 'pending' AND x.archived_at IS NULL;
UPDATE tasks x SET wait_until = b.follow_up_date,
       wait_notified = CASE WHEN b.follow_up_date < CURRENT_DATE THEN b.follow_up_date END
  FROM pdh_wait_backfill b
 WHERE b.ref_type = 'task' AND b.ref_id = x.id AND x.status::text = 'pending' AND x.archived_at IS NULL;
UPDATE maintenance_tasks x SET wait_until = b.follow_up_date,
       wait_notified = CASE WHEN b.follow_up_date < CURRENT_DATE THEN b.follow_up_date END
  FROM pdh_wait_backfill b
 WHERE b.ref_type = 'maintenance' AND b.ref_id = x.id AND x.status::text = 'pending' AND x.archived_at IS NULL;
SELECT set_config('pdh.sync_silent', '', true);
