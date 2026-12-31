-- ESPPDH-Vorlagen: Stand der Firmware an Bau und Kalibrierung, berechnete Werte ohne gültige Kalibrierung halten an,
-- Kalibrierungen und freigegebene Vorlagen lassen sich auch nicht mehr einzeln löschen.

-- Bausteine, mit denen gebaut wurde: nur so ist zu sehen, ob die Firmware auf dem Gerät zu den gespeicherten Angaben passt.
-- NULL = Bau vor dieser Migration, unbekannt.
ALTER TABLE esppdh_builds ADD COLUMN IF NOT EXISTS blocks JSONB;

-- Bau, den das Gerät beim Kalibrieren gemeldet hat. Kein Fremdschlüssel: alte Bauten werden aufgeräumt.
ALTER TABLE esppdh_calibrations ADD COLUMN IF NOT EXISTS build_id UUID;

-- Grund, warum diese Fassung zurzeit keinen Wert liefern soll ('' = rechnet). Eine neue Fassung beginnt ohne.
ALTER TABLE calc_versions ADD COLUMN IF NOT EXISTS hold TEXT NOT NULL DEFAULT '';

CREATE OR REPLACE FUNCTION esppdh_calibrations_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF NOT EXISTS (SELECT 1 FROM esppdh_devices WHERE id = OLD.device_id) THEN
            RETURN OLD; -- mit dem Gerät
        END IF;
        RAISE EXCEPTION 'Kalibrierungen lassen sich nicht löschen – bitte neu kalibrieren.';
    END IF;
    IF NEW.created_by IS NULL AND to_jsonb(NEW) - 'created_by' = to_jsonb(OLD) - 'created_by' THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Kalibrierungen lassen sich nicht ändern – bitte neu kalibrieren.';
END $$;
DROP TRIGGER IF EXISTS esppdh_calibrations_frozen ON esppdh_calibrations;
CREATE TRIGGER esppdh_calibrations_frozen BEFORE UPDATE OR DELETE ON esppdh_calibrations
    FOR EACH ROW EXECUTE FUNCTION esppdh_calibrations_frozen();

CREATE OR REPLACE FUNCTION esppdh_template_versions_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Freigegebene Vorlagen lassen sich nicht löschen – bitte die Vorlage zurückziehen.';
    END IF;
    IF NEW.released_by IS NULL AND to_jsonb(NEW) - 'released_by' = to_jsonb(OLD) - 'released_by' THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Freigegebene Vorlagen lassen sich nicht ändern – bitte eine neue Fassung freigeben.';
END $$;
DROP TRIGGER IF EXISTS esppdh_template_versions_frozen ON esppdh_template_versions;
CREATE TRIGGER esppdh_template_versions_frozen BEFORE UPDATE OR DELETE ON esppdh_template_versions
    FOR EACH ROW EXECUTE FUNCTION esppdh_template_versions_frozen();
