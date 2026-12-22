-- 441_sync_ack_reply.up.sql
-- Abgleich: Eingangsbestätigung (0.82.337). Legt der Abgleich eine Störmeldung oder ein
-- Ticket NEU an, kann er zusätzlich einen frei eingegebenen Kommentar daran anlegen
-- (und, wenn das Profil Kommentare ins Fremdsystem zurückschreibt, dorthin melden).
--
-- ack_reply: {"enabled": bool, "text": "…"}; NULL = nie eingerichtet (aus). Optionales
-- Merkmal ohne Wirkung auf bestehende Profile. Kein neues Recht (Einrichten mit
-- sync.edit am Profil wie die übrigen Schritte).
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS ack_reply jsonb;
