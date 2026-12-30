-- 631_terminal_werkzeug.up.sql
-- Werkzeugwechsel am Terminal (Werkzeugarchiv, Paket 4): Schalter je Terminal, Grundwert aus. Nur hinzufügend.
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS fn_werkzeug BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS fn_werkzeug_at TIMESTAMPTZ;
