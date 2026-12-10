-- 275_gauge_stations.up.sql
-- Messmittel (0.82.151): „Einsatzort (fest verbaut)“ als Aufbewahrungsort und Kalibrierstelle
-- extern oder intern. Interne Prüfstelle = gekennzeichnete Abteilung mit namentlich genannten
-- Prüfverantwortlichen; extern = Lieferant oder Hersteller mit dem Kennzeichen „Prüfdienst“.
-- Nur hinzufügend und wiederholbar; ältere Server ignorieren die neuen Spalten. Alle bisher als
-- Kalibrierstelle verwendeten Partner bekommen „Prüfdienst“. Kein neues Recht.

ALTER TABLE departments ADD COLUMN IF NOT EXISTS is_test_lab BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS department_test_officers (
    department_id UUID NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (department_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_department_test_officers_user ON department_test_officers (user_id);

ALTER TABLE business_partners ADD COLUMN IF NOT EXISTS is_test_service BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE gauges ADD COLUMN IF NOT EXISTS fixed_in_place BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE gauges ADD COLUMN IF NOT EXISTS calib_department_id UUID REFERENCES departments(id) ON DELETE SET NULL;

-- Im Verlauf bleibt der Name der Prüfstelle stehen, auch wenn die Abteilung später entfernt wird.
ALTER TABLE gauge_calibrations ADD COLUMN IF NOT EXISTS calib_department_id UUID REFERENCES departments(id) ON DELETE SET NULL;
ALTER TABLE gauge_calibrations ADD COLUMN IF NOT EXISTS calib_department_name TEXT NOT NULL DEFAULT '';
ALTER TABLE gauge_moves ADD COLUMN IF NOT EXISTS calib_department_id UUID REFERENCES departments(id) ON DELETE SET NULL;
ALTER TABLE gauge_moves ADD COLUMN IF NOT EXISTS calib_department_name TEXT NOT NULL DEFAULT '';

-- Ein älterer Server (Spiegel, Rollentausch) kennt die neuen Spalten nicht. Wählt er einen Partner
-- oder einen Lagerort, weicht die neue Angabe; sonst scheiterte sein Speichern an der Prüfregel.
CREATE OR REPLACE FUNCTION pdh_gauge_station() RETURNS trigger AS $$
BEGIN
    IF NEW.calib_partner_id IS DISTINCT FROM OLD.calib_partner_id AND NEW.calib_partner_id IS NOT NULL
       AND NEW.calib_department_id IS NOT DISTINCT FROM OLD.calib_department_id THEN
        NEW.calib_department_id := NULL;
    END IF;
    IF NEW.storage_node_id IS DISTINCT FROM OLD.storage_node_id AND NEW.storage_node_id IS NOT NULL
       AND NEW.fixed_in_place = OLD.fixed_in_place THEN
        NEW.fixed_in_place := false;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_gauge_station ON gauges;
CREATE TRIGGER trg_gauge_station BEFORE UPDATE ON gauges FOR EACH ROW EXECUTE FUNCTION pdh_gauge_station();

ALTER TABLE gauges DROP CONSTRAINT IF EXISTS gauges_one_station;
ALTER TABLE gauges ADD CONSTRAINT gauges_one_station CHECK (calib_partner_id IS NULL OR calib_department_id IS NULL);
ALTER TABLE gauges DROP CONSTRAINT IF EXISTS gauges_fixed_no_storage;
ALTER TABLE gauges ADD CONSTRAINT gauges_fixed_no_storage CHECK (NOT fixed_in_place OR storage_node_id IS NULL);
ALTER TABLE gauge_calibrations DROP CONSTRAINT IF EXISTS gauge_calibrations_one_station;
ALTER TABLE gauge_calibrations ADD CONSTRAINT gauge_calibrations_one_station CHECK (partner_id IS NULL OR calib_department_id IS NULL);

UPDATE business_partners SET is_test_service = true
 WHERE NOT is_test_service
   AND id IN (SELECT calib_partner_id FROM gauges WHERE calib_partner_id IS NOT NULL
              UNION SELECT partner_id FROM gauge_calibrations WHERE partner_id IS NOT NULL);
