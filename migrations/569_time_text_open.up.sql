-- 569_time_text_open.up.sql
--
-- Zeiterfassung: Am Team-Gerät (Migration 568) wird die Zeit für alle Gewählten gebucht, den Text dazu trägt jede Person
-- selbst am PC nach. text_open = der Text fehlt noch. Die Zeit zählt trotzdem.
ALTER TABLE time_entries ADD COLUMN IF NOT EXISTS text_open boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS idx_time_entries_text_open ON time_entries (user_id) WHERE text_open;
