-- 435_user_cards_drop_legacy.up.sql
-- Das alte Kartenfeld users.rfid_uid entfällt (0.82.319). Karten stehen nur noch als Hash in user_cards (Migration 429);
-- eingelernt und gelöscht werden sie über die Seiten „Karten“ und „Meine Karten“, nicht mehr im Benutzerformular.
--
-- 1. Steht in users.rfid_uid eine Karte, die noch nicht in user_cards steht, wird sie vorher als Karte der Person
--    übernommen (nur der Hash). Wiederholbar: ist die Spalte schon weg, tut der Schritt nichts.
-- 2. Gehört dieselbe Karte (Groß-/Kleinschreibung und Leerraum zählen nicht) mehreren Personen, bricht die Migration mit
--    einer klaren Meldung ab – es geht nichts verloren, die Spalte bleibt bestehen. Genannt werden nur Benutzernamen,
--    nie die Karten-ID.
-- 3. Die Auslöser und Funktionen, die users.rfid_uid lesen (Migrationen 272, 404, 420), bekommen eine Fassung ohne das
--    Feld; Karten, die gelöscht werden, beenden Anmeldungen weiterhin über pdh_card_deleted() (Migration 429).
-- 4. Danach wird die Spalte samt ihren Indizes und der Eindeutigkeit entfernt.

DO $$
DECLARE
    clash text;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                    WHERE table_schema = current_schema() AND table_name = 'users' AND column_name = 'rfid_uid') THEN
        RETURN;
    END IF;

    -- Dieselbe Karte bei mehreren Personen (im alten Feld oder zusätzlich als angelernte Karte einer anderen Person)?
    EXECUTE $q$
        SELECT string_agg(DISTINCT x.names, '; ')
          FROM (
            SELECT string_agg(DISTINCT u.username, ', ') AS names
              FROM (
                SELECT pdh_card_hash(l.rfid_uid) AS h, l.id AS uid FROM users l
                 WHERE l.rfid_uid IS NOT NULL AND btrim(l.rfid_uid) <> ''
                UNION
                SELECT c.uid_hash, c.user_id FROM user_cards c
                 WHERE c.uid_hash IN (SELECT pdh_card_hash(l.rfid_uid) FROM users l
                                       WHERE l.rfid_uid IS NOT NULL AND btrim(l.rfid_uid) <> '')
              ) k
              JOIN users u ON u.id = k.uid
             GROUP BY k.h
            HAVING count(DISTINCT k.uid) > 1
          ) x
    $q$ INTO clash;
    IF clash IS NOT NULL THEN
        RAISE EXCEPTION 'Migration 435 abgebrochen: Dieselbe RFID-Karte steht bei mehreren Benutzern (Konten: %). Bitte das alte Kartenfeld bei allen bis auf einen Benutzer leeren (z. B. UPDATE users SET rfid_uid = NULL WHERE username = ''…'';) und das Update wiederholen. Es wurde nichts verändert.', clash;
    END IF;

    -- Karten übernehmen, die noch nicht angelernt sind (dieselbe Person: schon übernommen, nichts doppelt).
    EXECUTE $q$
        INSERT INTO user_cards (user_id, uid_hash, created_at)
        SELECT u.id, pdh_card_hash(u.rfid_uid), u.created_at
          FROM users u
         WHERE u.rfid_uid IS NOT NULL AND btrim(u.rfid_uid) <> ''
        ON CONFLICT (uid_hash) DO NOTHING
    $q$;
END $$;

-- Funktionen und Auslöser ohne das alte Feld (vor dem Entfernen der Spalte, sonst hängt der Auslöser an ihr).
CREATE OR REPLACE FUNCTION pdh_users_session_epoch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('pdh.rehash', true) = 'on' AND NEW.role::text IS NOT DISTINCT FROM OLD.role::text AND NEW.active IS NOT DISTINCT FROM OLD.active THEN
        RETURN NEW; -- nur Kosten des Hashes angehoben (Anmeldung): keine Sitzung beenden
    END IF;
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash
       OR NEW.role::text IS DISTINCT FROM OLD.role::text
       OR NEW.active IS DISTINCT FROM OLD.active
       OR NEW.is_system_user IS DISTINCT FROM OLD.is_system_user THEN
        NEW.tokens_valid_after := date_trunc('second', now());
    END IF;
    RETURN NEW;
END
$$;

CREATE OR REPLACE FUNCTION pdh_forget_login_devices() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('pdh.rehash', true) = 'on'
       AND NEW.active IS NOT DISTINCT FROM OLD.active
       AND NEW.role IS NOT DISTINCT FROM OLD.role THEN
        RETURN NEW; -- nur Kosten des Hashs angehoben: Geräte bleiben
    END IF;
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash
       OR (OLD.active AND NOT NEW.active)
       OR NEW.role IS DISTINCT FROM OLD.role THEN
        DELETE FROM login_devices WHERE user_id = NEW.id;
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS users_forget_login_devices ON users;
CREATE TRIGGER users_forget_login_devices AFTER UPDATE OF password_hash, active, role ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_forget_login_devices();

CREATE OR REPLACE FUNCTION pdh_guest_account_guard() RETURNS trigger AS $$
BEGIN
    IF current_setting('pdh.allow_guest_change', true) = 'on' THEN
        IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Das Gast-Konto ist geschützt';
    END IF;
    IF (NEW.id, NEW.username, NEW.email, NEW.password_hash, NEW.first_name, NEW.last_name, NEW.role, NEW.active,
        NEW.is_bot, NEW.is_system_user, NEW.department_id)
       IS DISTINCT FROM
       (OLD.id, OLD.username, OLD.email, OLD.password_hash, OLD.first_name, OLD.last_name, OLD.role, OLD.active,
        OLD.is_bot, OLD.is_system_user, OLD.department_id) THEN
        RAISE EXCEPTION 'Das Gast-Konto ist geschützt';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Neues Recht people.cards.add: Karten anderer anlernen. Bisher trugen Benutzerverwalter die Karte im Benutzerformular ein;
-- das Feld entfällt. Wer Karten löschen darf (Migration 429 gab es allen, die Benutzer verwalten dürfen), bekommt das
-- Anlernen mit – Rolle, Abteilung und Einzelrecht (auch ausdrückliche Verweigerungen) werden übernommen.
INSERT INTO permissions (key, label, category) VALUES
    ('people.cards.add', 'Karten: Karten für andere Personen anlernen (Benutzerseite, Abteilung der Person)', 'Personal')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'people.cards.delete'
  CROSS JOIN permissions p WHERE p.key = 'people.cards.add'
ON CONFLICT (role_id, permission_id) DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'people.cards.delete'
  CROSS JOIN permissions p WHERE p.key = 'people.cards.add'
ON CONFLICT (user_id, permission_id) DO NOTHING;

DROP INDEX IF EXISTS idx_users_rfid_uid_upper_all;
DROP INDEX IF EXISTS idx_users_rfid_uid_upper;
DROP INDEX IF EXISTS idx_users_rfid_uid;
ALTER TABLE users DROP COLUMN IF EXISTS rfid_uid;
