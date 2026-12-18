-- Sicherheitspaket 5b: Kennwortänderung, Rollenwechsel und Sperren beenden bestehende Sitzungen.
-- users.tokens_valid_after: Tokens, die vor diesem Zeitpunkt (Sekunde) ausgestellt wurden, gelten nicht mehr.
-- Gesetzt wird der Wert von einem Auslöser – damit gilt er für jeden Weg (Oberfläche, Schnittstelle, SQL):
-- Kennwort geändert/zurückgesetzt, Rolle gewechselt, Konto gesperrt oder wieder freigegeben, in einen Systembenutzer
-- umgestellt (oder zurück) oder die Karte (RFID) getauscht.
-- Wiederholbar.

ALTER TABLE users ADD COLUMN IF NOT EXISTS tokens_valid_after timestamptz;

CREATE OR REPLACE FUNCTION pdh_users_session_epoch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('pdh.rehash', true) = 'on' AND NEW.role::text IS NOT DISTINCT FROM OLD.role::text AND NEW.active IS NOT DISTINCT FROM OLD.active THEN
        RETURN NEW; -- nur Kosten des Hashes angehoben (Anmeldung): keine Sitzung beenden
    END IF;
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash
       OR NEW.role::text IS DISTINCT FROM OLD.role::text
       OR NEW.active IS DISTINCT FROM OLD.active
       OR NEW.is_system_user IS DISTINCT FROM OLD.is_system_user
       OR NEW.rfid_uid IS DISTINCT FROM OLD.rfid_uid THEN
        NEW.tokens_valid_after := date_trunc('second', now());
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS users_session_epoch ON users;
CREATE TRIGGER users_session_epoch BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_users_session_epoch();
