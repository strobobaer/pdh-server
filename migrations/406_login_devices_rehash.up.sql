-- Sicherheitspaket 5b: Das stille Anheben des Kennwort-Hashs bei der Anmeldung (Kostenfaktor 12, Sitzungsvariable
-- pdh.rehash) darf die gemerkten Geräte („Angemeldet bleiben“) und die pausierten Bildschirmschoner-Zeilen nicht
-- löschen. Der Auslöser aus 280 reagiert auf jede Änderung von password_hash; hier wird er für diesen einen Fall
-- übersprungen (280 selbst bleibt unverändert). Wiederholbar.
CREATE OR REPLACE FUNCTION pdh_forget_login_devices() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('pdh.rehash', true) = 'on' AND NEW.active IS NOT DISTINCT FROM OLD.active THEN
        RETURN NEW; -- nur Kosten des Hashs angehoben: Geräte bleiben
    END IF;
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash OR (OLD.active AND NOT NEW.active) THEN
        DELETE FROM login_devices WHERE user_id = NEW.id;
    END IF;
    RETURN NEW;
END $$;