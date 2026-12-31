-- Vorschläge des Copiloten für eigene ESPPDH-Vorlagen (internal/web/esppdh_copilot.go) liegen in derselben Tabelle wie die
-- übrigen (Migration 204 und 545) und gehören wie die der Messstellen zu keiner Verbindung.
ALTER TABLE copilot_proposals DROP CONSTRAINT IF EXISTS copilot_proposals_direction_check;
ALTER TABLE copilot_proposals ADD CONSTRAINT copilot_proposals_direction_check
    CHECK (direction IN ('import', 'export', 'energy', 'esppdh'));
ALTER TABLE copilot_proposals DROP CONSTRAINT IF EXISTS copilot_proposals_connection_check;
ALTER TABLE copilot_proposals ADD CONSTRAINT copilot_proposals_connection_check
    CHECK ((direction IN ('energy', 'esppdh')) = (connection_id IS NULL));
