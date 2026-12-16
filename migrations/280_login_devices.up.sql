-- Angemeldet bleiben: gemerkte Geräte (internal/web/remember_device.go). Gespeichert wird nur der
-- Fingerabdruck des Cookies, nie sein Wert.
CREATE TABLE login_devices (
    id           uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   text NOT NULL UNIQUE,
    label        text NOT NULL DEFAULT '',
    -- Bildschirmschoner läuft an diesem Gerät: nicht von selbst anmelden, bis entsperrt wurde
    paused       boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX login_devices_user_idx ON login_devices (user_id);

-- Neues Passwort oder gesperrtes Konto: alle gemerkten Geräte vergessen, auf jedem Weg.
CREATE FUNCTION pdh_forget_login_devices() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash OR (OLD.active AND NOT NEW.active) THEN
        DELETE FROM login_devices WHERE user_id = NEW.id;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER users_forget_login_devices AFTER UPDATE OF password_hash, active ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_forget_login_devices();
