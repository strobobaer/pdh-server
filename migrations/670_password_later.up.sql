-- 670_password_later.up.sql
-- Passwortwechsel verschieben („Später“ auf der Wechselseite, internal/web/password_policy.go):
--   password_assigned    das heutige Passwort hat ein Administrator vergeben und verlangt den Wechsel (Konto angelegt,
--                        im Benutzerstamm zurückgesetzt): sofort wechseln, nie verschieben
--   password_later_used  so oft wurde „Später“ seit dem letzten Wechsel bzw. der letzten Aufforderung gedrückt
-- Bestehende Konten mit offenem Wechselzwang gelten als „vergeben“ (streng). Ausnahme: Ein Konto ohne Eintrag im
-- Passwortverlauf hat seit Migration 107 kein Passwort über das PDH bekommen – dort kam der Zwang nur aus einer
-- Aufforderung (an alle oder einzeln verlangt).
-- Wiederholbar: Der Bestand wird nur beim Anlegen der Spalte eingeordnet.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                   WHERE table_schema = current_schema() AND table_name = 'users' AND column_name = 'password_assigned') THEN
        ALTER TABLE users ADD COLUMN password_assigned BOOLEAN NOT NULL DEFAULT false;
        UPDATE users u SET password_assigned = true
        WHERE u.must_change_password AND EXISTS (SELECT 1 FROM password_history p WHERE p.user_id = u.id);
    END IF;
END
$$;
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_later_used INTEGER NOT NULL DEFAULT 0;
