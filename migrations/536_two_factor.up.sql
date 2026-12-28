-- Zwei-Faktor-Anmeldung (0.82.466, Entwurf 2026-12-28-zwei-faktor-design.md): TOTP je Person, Ersatzcodes,
-- Kennzeichen „mit zweitem Faktor gekoppelt“ an Zugängen ohne eigene Anmeldung, Schalter (ab Werk aus) und
-- Schutz des letzten Administrators mit zweitem Faktor. Rein hinzufügend und wiederholbar.

CREATE TABLE IF NOT EXISTS user_totp (
    user_id       uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    secret_enc    text NOT NULL,            -- verschlüsselt, nie im Klartext
    confirmed_at  timestamptz,              -- NULL: Einrichtung noch nicht mit einem Code bestätigt
    last_step     bigint NOT NULL DEFAULT 0, -- jeder Code gilt nur einmal
    fails         integer NOT NULL DEFAULT 0,
    blocked_until timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS user_totp_backup (
    user_id   uuid NOT NULL REFERENCES user_totp(user_id) ON DELETE CASCADE,
    code_hash text NOT NULL,                 -- nur die Prüfsumme
    used_at   timestamptz,
    PRIMARY KEY (user_id, code_hash)
);

ALTER TABLE mcp_tokens ADD COLUMN IF NOT EXISTS mfa boolean NOT NULL DEFAULT false;
ALTER TABLE app_devices ADD COLUMN IF NOT EXISTS mfa boolean NOT NULL DEFAULT false;
ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS mfa boolean NOT NULL DEFAULT false;
ALTER TABLE terminal_pairing_codes ADD COLUMN IF NOT EXISTS mfa boolean NOT NULL DEFAULT false;

INSERT INTO app_settings (key, value) VALUES ('security.two_factor', 'off') ON CONFLICT (key) DO NOTHING;

-- Solange der Schalter an ist, bleibt der letzte aktive Administrator mit zweitem Faktor Administrator und aktiv.
CREATE OR REPLACE FUNCTION pdh_users_totp_admin_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.role::text = 'admin' AND OLD.active
       AND (TG_OP = 'DELETE' OR NEW.role::text <> 'admin' OR NOT NEW.active)
       AND EXISTS (SELECT 1 FROM app_settings WHERE key = 'security.two_factor' AND value = 'on')
       AND EXISTS (SELECT 1 FROM user_totp WHERE user_id = OLD.id AND confirmed_at IS NOT NULL) THEN
        PERFORM pg_advisory_xact_lock(7364610021);
        IF NOT EXISTS (SELECT 1 FROM users u JOIN user_totp t ON t.user_id = u.id AND t.confirmed_at IS NOT NULL
                       WHERE u.id <> OLD.id AND u.role::text = 'admin' AND u.active) THEN
            RAISE EXCEPTION 'Der letzte Administrator mit Zwei-Faktor-Anmeldung kann nicht deaktiviert, gelöscht oder herabgestuft werden, solange die Zwei-Faktor-Pflicht eingeschaltet ist.';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS users_totp_admin_guard ON users;
CREATE TRIGGER users_totp_admin_guard BEFORE UPDATE OF role, active OR DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_users_totp_admin_guard();
