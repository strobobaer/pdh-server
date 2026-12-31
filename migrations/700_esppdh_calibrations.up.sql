-- ESPPDH-Vorlagen, Etappe 3: Kalibrierungen eines Messgeräts (Vorlage „Plattenstärke“). Nur anhängen: Jede Kalibrierung
-- ist eine eigene Zeile, es gilt die letzte. Mit dem Gerät verschwinden auch seine Kalibrierungen.
CREATE TABLE IF NOT EXISTS esppdh_calibrations (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    device_id  UUID NOT NULL REFERENCES esppdh_devices(id) ON DELETE CASCADE,
    block_kind TEXT NOT NULL,
    block_nr   INT  NOT NULL,
    nominal    DOUBLE PRECISION NOT NULL,             -- Sollmaß der aufgelegten Platte
    shown      DOUBLE PRECISION NOT NULL,             -- was das PDH davor anzeigte
    correction DOUBLE PRECISION NOT NULL,             -- seitdem geltende Korrektur (gesamt)
    settings   JSONB NOT NULL DEFAULT '{}',           -- Einstellungen, für die sie gilt (Messbereich, Grundmaß …)
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS esppdh_calibrations_device_idx ON esppdh_calibrations (device_id, created_at DESC, id DESC);

-- Geändert wird nie etwas; nur die Person darf entfallen, wenn ihr Konto gelöscht wird.
CREATE OR REPLACE FUNCTION esppdh_calibrations_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.created_by IS NULL AND to_jsonb(NEW) - 'created_by' = to_jsonb(OLD) - 'created_by' THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Kalibrierungen lassen sich nicht ändern – bitte neu kalibrieren.';
END $$;
DROP TRIGGER IF EXISTS esppdh_calibrations_frozen ON esppdh_calibrations;
CREATE TRIGGER esppdh_calibrations_frozen BEFORE UPDATE ON esppdh_calibrations
    FOR EACH ROW EXECUTE FUNCTION esppdh_calibrations_frozen();
