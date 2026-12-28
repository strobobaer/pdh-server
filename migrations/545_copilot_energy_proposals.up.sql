-- 545_copilot_energy_proposals.up.sql
--
-- Vorschläge des Copilot für Fassungen berechneter Messstellen
-- (internal/web/energy_copilot.go) liegen in derselben Tabelle wie die zum
-- Zuordnen (Migration 204), gehören aber zu keiner Verbindung.

ALTER TABLE copilot_proposals ALTER COLUMN connection_id DROP NOT NULL;
ALTER TABLE copilot_proposals DROP CONSTRAINT IF EXISTS copilot_proposals_direction_check;
ALTER TABLE copilot_proposals ADD CONSTRAINT copilot_proposals_direction_check
    CHECK (direction IN ('import', 'export', 'energy'));
ALTER TABLE copilot_proposals DROP CONSTRAINT IF EXISTS copilot_proposals_connection_check;
ALTER TABLE copilot_proposals ADD CONSTRAINT copilot_proposals_connection_check
    CHECK ((direction = 'energy') = (connection_id IS NULL));
