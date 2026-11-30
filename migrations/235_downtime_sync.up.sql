-- 235_downtime_sync.up.sql
-- Stillstand aus dem Abgleich (Entwurf 3.5, 0.82.81).
--
-- Anwender 26.11.2026: „Der Stillstand wird erfasst mit Grund und Zeiten in der
-- bisherigen Stillstandserfassung der Anlage.“ Der Abgleich legt zu einer
-- Störmeldung mit Stillstand Beginn (und Ende) einen Eintrag in downtimes an der
-- Anlage an und führt ihn nach – je Störmeldung genau einer (fault_id).
--
-- Nur hinzufügend: neue Spalte, Herkunft „sync“ zusätzlich erlaubt. Wird die
-- Störmeldung gelöscht, bleibt der Stillstand und verliert nur den Verweis.
-- downtimes ist klein (Terminal-Erfassung), der Teilindex ist deshalb unkritisch.

ALTER TABLE downtimes ADD COLUMN IF NOT EXISTS fault_id uuid REFERENCES faults(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_downtimes_fault ON downtimes (fault_id) WHERE fault_id IS NOT NULL;

ALTER TABLE downtimes DROP CONSTRAINT IF EXISTS downtimes_origin_check;
ALTER TABLE downtimes ADD CONSTRAINT downtimes_origin_check CHECK (origin IN ('terminal', 'manual', 'sync'));
