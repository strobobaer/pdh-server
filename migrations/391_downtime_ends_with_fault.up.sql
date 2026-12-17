-- Ein Stillstand, der aus einer Störmeldung entstanden ist (downtimes.fault_id, z. B. aus dem
-- Abgleich mit einem Fremdsystem), endet mit der Störung: Wird die Störung erledigt (resolved,
-- closed), endet ein noch laufender Stillstand dazu zum selben Zeitpunkt. Vorher blieb er auf
-- „läuft“ stehen, wenn das Fremdsystem kein Stillstandsende lieferte. Ein bereits gesetztes
-- Ende wird nie geändert, archivierte Stillstände bleiben unberührt.
CREATE OR REPLACE FUNCTION pdh_downtime_end_with_fault() RETURNS trigger AS $$
BEGIN
    IF NEW.status::text NOT IN ('resolved', 'closed')
       OR OLD.status::text IN ('resolved', 'closed') THEN
        RETURN NEW;
    END IF;
    UPDATE downtimes
       SET ended_at = GREATEST(COALESCE(NEW.resolved_at, now()), started_at + interval '1 second')
     WHERE fault_id = NEW.id AND ended_at IS NULL AND archived_at IS NULL;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_downtime_end_with_fault ON faults;
CREATE TRIGGER trg_downtime_end_with_fault AFTER UPDATE OF status ON faults
    FOR EACH ROW EXECUTE FUNCTION pdh_downtime_end_with_fault();

-- Bestand: laufende Stillstände erledigter Störungen beenden (zum Zeitpunkt der Erledigung,
-- sonst zur letzten Änderung der Störung).
UPDATE downtimes d
   SET ended_at = GREATEST(COALESCE(f.resolved_at, f.updated_at), d.started_at + interval '1 second')
  FROM faults f
 WHERE d.fault_id = f.id AND d.ended_at IS NULL AND d.archived_at IS NULL
   AND f.status::text IN ('resolved', 'closed');
