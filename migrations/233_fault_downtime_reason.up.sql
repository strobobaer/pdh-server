-- 233_fault_downtime_reason.up.sql
-- Stillstandsgrund an der Störmeldung (0.82.79).
--
-- Der Abgleich ordnet seit 0.82.74 die Nummer des Stillstandsgrunds aus dem
-- Fremdsystem einem Grund aus dem Katalog zu (sync_map_entries, Art
-- „downtime_reason“) und schreibt ihn an die Störmeldung. Die Spalte dafür
-- fehlte: jeder Abgleich in Störmeldungen scheiterte mit „column
-- downtime_reason_id does not exist“.
--
-- Nur hinzufügend. Wird ein Grund im Katalog gelöscht, bleibt die Störmeldung
-- und verliert nur den Verweis (wie bei downtimes.reason_id).

ALTER TABLE faults ADD COLUMN IF NOT EXISTS downtime_reason_id uuid
    REFERENCES downtime_reasons(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_faults_downtime_reason ON faults (downtime_reason_id)
    WHERE downtime_reason_id IS NOT NULL;
