-- Rüstzeiten: Art „Ordnung & Sauberkeit“ (kind = 'clean') und Herkunft Abgleich.
ALTER TABLE setup_times ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'setup' CHECK (kind IN ('setup','clean'));
ALTER TABLE setup_times DROP CONSTRAINT IF EXISTS setup_times_origin_check;
ALTER TABLE setup_times ADD CONSTRAINT setup_times_origin_check CHECK (origin IN ('easy','manual','sync')) NOT VALID;
DROP INDEX IF EXISTS uq_setup_times_running;
CREATE UNIQUE INDEX IF NOT EXISTS uq_setup_times_running ON setup_times (infrastructure_id, kind) WHERE status = 'running';
ALTER TABLE setup_reasons DROP CONSTRAINT IF EXISTS setup_reasons_grp_check;
ALTER TABLE setup_reasons ADD CONSTRAINT setup_reasons_grp_check CHECK (grp IN ('setup','clean')) NOT VALID;
INSERT INTO setup_reasons (key, name, grp, sort) VALUES ('clean_default', 'Ordnung & Sauberkeit', 'clean', 900)
  ON CONFLICT (key) DO NOTHING;
