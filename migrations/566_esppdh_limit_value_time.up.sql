-- Meldung bei Grenzwert: Zeit des Messwerts, der als erster außerhalb lag. Gemeldet wird erst mit einem
-- neueren Wert außerhalb – derselbe Wert zählt nie zweimal.
ALTER TABLE esppdh_devices ADD COLUMN IF NOT EXISTS limit_out_at TIMESTAMPTZ;
