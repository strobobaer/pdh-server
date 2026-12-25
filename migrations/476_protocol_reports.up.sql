-- Protokollierung Stufe 2: Wochenbericht Vorgänge und Vorgangsplanung. Wiederholbar.

-- Die Vorgänge eines Berichts, damit die Sicht je Betrachter geprüft werden kann.
CREATE TABLE IF NOT EXISTS protocol_records (
    protocol_id       uuid NOT NULL REFERENCES protocols(id) ON DELETE CASCADE,
    ref_type          text NOT NULL,
    ref_id            uuid NOT NULL,
    infrastructure_id uuid,
    PRIMARY KEY (protocol_id, ref_type, ref_id)
);

-- Zeitplan-Regeln für Berichte: gewählte Vorgangsarten (leer = alle). Der Bereich
-- „ganzes Unternehmen“ hat keine Kennung.
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS record_types text[] NOT NULL DEFAULT '{}';
ALTER TABLE doc_schedules ALTER COLUMN subject_id DROP NOT NULL;
