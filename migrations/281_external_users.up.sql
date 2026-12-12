-- Zeitarbeitskräfte: abgespeckter Benutzerstamm ohne E-Mail-Pflicht.
-- Die E-Mail darf fehlen (NULL); UNIQUE bleibt, mehrere NULL sind erlaubt. Leere Eingaben werden
-- als NULL gespeichert, nie als ''.
ALTER TABLE users ALTER COLUMN email DROP NOT NULL;
UPDATE users SET email = NULL WHERE email IS NOT NULL AND btrim(email) = '';

ALTER TABLE users ADD COLUMN IF NOT EXISTS is_external  boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN IF NOT EXISTS agency_name  text    NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS valid_until  date;
-- Anmeldeart: password | card | both. Vorgabe "both": Bestehende Konten melden sich wie bisher mit
-- Kennwort und Karte an; erzwungen wird die Anmeldeart nur bei Zeitarbeitskräften (is_external).
ALTER TABLE users ADD COLUMN IF NOT EXISTS login_mode   text    NOT NULL DEFAULT 'both';
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'users_login_mode_check') THEN
        ALTER TABLE users ADD CONSTRAINT users_login_mode_check CHECK (login_mode IN ('password', 'card', 'both'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_users_external_valid ON users (valid_until) WHERE is_external AND active;
