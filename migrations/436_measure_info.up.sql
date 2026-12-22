-- 436_measure_info.up.sql
-- Messwert an der Anlage: Beschreibung/Info (was, wo, Hinweise) und eine eigene Kennung, an der die
-- Vergleichsbilder (attachments, ref_type 'infra_measure') hängen. Nur hinzufügend und wiederholbar.
ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000);
ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS id uuid NOT NULL DEFAULT pdh_uuid_v7();
CREATE UNIQUE INDEX IF NOT EXISTS idx_infra_measures_id ON infra_measures (id);
