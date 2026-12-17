-- Plausibilitätsprüfung der Messwerte: Ab dem zweiten Wert wird die Abweichung zum Vorwert (in Prozent
-- und/oder absolut) und Min/Max geprüft; ein unplausibler Wert wird rot angezeigt und nur nach Bestätigung
-- mit Grund gespeichert. Vorgabe am Feld (field_measures), je Anlage abweichend (infra_measures, NULL = Vorgabe).
-- Am Verlaufseintrag steht das Ergebnis samt Text („Vorwert 4,1 bar (17.12.), erlaubt ±20 %“).
-- Nur hinzufügend und wiederholbar.
ALTER TABLE field_measures ADD COLUMN IF NOT EXISTS plausible boolean NOT NULL DEFAULT false;
ALTER TABLE field_measures ADD COLUMN IF NOT EXISTS plausible_pct double precision CHECK (plausible_pct > 0);
ALTER TABLE field_measures ADD COLUMN IF NOT EXISTS plausible_abs double precision CHECK (plausible_abs > 0);

ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS plausible boolean;
ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS plausible_pct double precision CHECK (plausible_pct > 0);
ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS plausible_abs double precision CHECK (plausible_abs > 0);

-- '' = nicht geprüft/in Ordnung, 'implausible' = unplausibel, 'unchecked' = nicht prüfbar (Vorwert nicht lesbar)
ALTER TABLE asset_readings ADD COLUMN IF NOT EXISTS plaus_state text NOT NULL DEFAULT '' CHECK (plaus_state IN ('', 'implausible', 'unchecked'));
ALTER TABLE asset_readings ADD COLUMN IF NOT EXISTS plaus_text text NOT NULL DEFAULT '' CHECK (char_length(plaus_text) <= 500);
