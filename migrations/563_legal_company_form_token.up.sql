-- Betriebliche Pflichten: Kennung und Inhalt des Formulars. Der zweite Klick legt nichts doppelt an; dieselbe Kennung mit
-- anderem Inhalt erkennt das Programm und meldet es. Wiederholbar, ändert keine Rechte.
ALTER TABLE legal_duties
    ADD COLUMN IF NOT EXISTS form_token UUID,                    -- Kennung des Formulars beim Anlegen
    ADD COLUMN IF NOT EXISTS form_sum   TEXT NOT NULL DEFAULT ''; -- Prüfsumme der Angaben dazu
CREATE UNIQUE INDEX IF NOT EXISTS legal_duties_form_token ON legal_duties (form_token);
ALTER TABLE legal_duty_log
    ADD COLUMN IF NOT EXISTS form_sum   TEXT NOT NULL DEFAULT ''; -- Prüfsumme von Tag, Ergebnis, Notiz und Dateien
