-- 537_terminal_erfassen.up.sql
-- Tanken und Zählerstände am Terminal (0.82.468, Betriebsmittel Teil 2): Schalter je Terminal, Grundwert aus. Nur hinzufügend.
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS fn_erfassen BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS fn_erfassen_at TIMESTAMPTZ;
