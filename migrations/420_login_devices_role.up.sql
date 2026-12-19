-- Sicherheitspaket 6f: Wechselt die Rolle einer Person oder ändert sich ihre Kartennummer, gelten die
-- gemerkten Geräte („Angemeldet bleiben“) nicht mehr – wie schon beim neuen Kennwort oder bei einem
-- gesperrten Konto. Ohne das bliebe ein Gerät mit der alten, stärkeren Rolle (oder einer abgelösten
-- Karte) angemeldet, bis es abläuft. Der Auslöser aus 280/406 bleibt unverändert; diese Fassung ersetzt die
-- Funktion und den Auslöser (wiederholbar). Das stille Anheben des Kennwort-Hashs (pdh.rehash) löscht
-- weiterhin nichts, solange sich sonst nichts ändert.
CREATE OR REPLACE FUNCTION pdh_forget_login_devices() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('pdh.rehash', true) = 'on'
       AND NEW.active IS NOT DISTINCT FROM OLD.active
       AND NEW.role IS NOT DISTINCT FROM OLD.role
       AND NEW.rfid_uid IS NOT DISTINCT FROM OLD.rfid_uid THEN
        RETURN NEW; -- nur Kosten des Hashs angehoben: Geräte bleiben
    END IF;
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash
       OR (OLD.active AND NOT NEW.active)
       OR NEW.role IS DISTINCT FROM OLD.role
       OR NEW.rfid_uid IS DISTINCT FROM OLD.rfid_uid THEN
        DELETE FROM login_devices WHERE user_id = NEW.id;
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS users_forget_login_devices ON users;
CREATE TRIGGER users_forget_login_devices AFTER UPDATE OF password_hash, active, role, rfid_uid ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_forget_login_devices();
