-- 455_terminal_formular.up.sql
-- Ausfüllformulare am Terminal (0.82.387, D9d): Schalter je Terminal, Grundwert aus. Nur hinzufügend.
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS fn_formular BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS fn_formular_at TIMESTAMPTZ;
