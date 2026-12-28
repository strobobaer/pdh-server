-- Zwei-Faktor-Anmeldung (0.82.469, Entwurf 2026-12-28-zwei-faktor-design.md): TOTP je Person, Ersatzcodes,
-- Kennzeichen „mit zweitem Faktor gekoppelt“ an Zugängen ohne eigene Anmeldung, Schalter (ab Werk aus) und
-- Schutz des letzten Administrators mit zweitem Faktor. Rein hinzufügend und wiederholbar.

CREATE TABLE IF NOT EXISTS user_totp (
    user_id       uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    secret_enc    text NOT NULL,            -- verschlüsselt, nie im Klartext
    confirmed_at  timestamptz,              -- NULL: Einrichtung noch nicht mit einem Code bestätigt
    last_step     bigint NOT NULL DEFAULT 0, -- jeder Code gilt nur einmal
    used_steps    bigint[] NOT NULL DEFAULT '{}', -- zuletzt benutzte Schritte (falls die Uhr einmal vorging)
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

-- Zählt dieses Konto als Administrator, der sich mit zweitem Faktor anmelden kann? Nie Systembenutzer, Bots und
-- abgelaufene Zeitarbeitskräfte.
CREATE OR REPLACE FUNCTION pdh_totp_admin_counts(u users) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT u.role::text = 'admin' AND COALESCE(u.active, false) AND NOT COALESCE(u.is_system_user, false)
       AND NOT COALESCE(u.is_bot, false) AND (u.valid_until IS NULL OR u.valid_until >= CURRENT_DATE)
$$;

-- Solange der Schalter an ist, bleibt der letzte aktive Administrator mit zweitem Faktor Administrator und aktiv.
CREATE OR REPLACE FUNCTION pdh_users_totp_admin_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF pdh_totp_admin_counts(OLD)
       AND (TG_OP = 'DELETE' OR NOT pdh_totp_admin_counts(NEW))
       AND EXISTS (SELECT 1 FROM app_settings WHERE key = 'security.two_factor' AND value = 'on')
       AND EXISTS (SELECT 1 FROM user_totp WHERE user_id = OLD.id AND confirmed_at IS NOT NULL) THEN
        PERFORM pg_advisory_xact_lock(7364610021);
        IF NOT EXISTS (SELECT 1 FROM users u JOIN user_totp t ON t.user_id = u.id AND t.confirmed_at IS NOT NULL
                       WHERE u.id <> OLD.id AND pdh_totp_admin_counts(u)) THEN
            RAISE EXCEPTION 'Der letzte Administrator mit Zwei-Faktor-Anmeldung kann nicht deaktiviert, gelöscht oder herabgestuft werden, solange die Zwei-Faktor-Pflicht eingeschaltet ist.';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS users_totp_admin_guard ON users;
CREATE TRIGGER users_totp_admin_guard BEFORE UPDATE OF role, active, is_system_user, is_bot, valid_until OR DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_users_totp_admin_guard();

-- Neues Kennwort: eine noch nicht bestätigte Einrichtung verfällt – ihren Schlüssel kann gesehen haben, wer das alte
-- Kennwort kannte.
CREATE OR REPLACE FUNCTION pdh_users_totp_drop_open() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM user_totp WHERE user_id = NEW.id AND confirmed_at IS NULL;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS users_totp_drop_open ON users;
CREATE TRIGGER users_totp_drop_open AFTER UPDATE OF password_hash ON users
    FOR EACH ROW WHEN (OLD.password_hash IS DISTINCT FROM NEW.password_hash) EXECUTE FUNCTION pdh_users_totp_drop_open();
