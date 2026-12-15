-- 262_saver_pass_lock.up.sql
-- Bildschirmschoner: Der Ausweis einer Sitzung hat immer denselben Cookie-Wert; die Sperre steht serverseitig an der
-- Zeile des zurückgezogenen Tokens (session_revocations, gemeinsam für beide Server) und wird nur hochgestuft.
-- saver_unlocked_at: entsperrt am – danach stuft kein Start die Sperre dieser Sitzung wieder hoch.
-- Kein neues Recht.
ALTER TABLE session_revocations
    ADD COLUMN IF NOT EXISTS saver_device     text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS saver_issued_at  timestamptz,
    ADD COLUMN IF NOT EXISTS saver_exp        timestamptz,
    ADD COLUMN IF NOT EXISTS saver_lock_until timestamptz,
    ADD COLUMN IF NOT EXISTS saver_unlocked_at timestamptz;
