-- 429_user_cards.up.sql
-- RFID-Karten einlernen (0.82.306, Entwurf docs/superpowers/specs/2026-12-21-rfid-karten-einlernen-design.md).
--
-- 1. Tabelle user_cards: mehrere Karten je Person. Gespeichert wird nur der Hash der Karten-ID (nie die ID selbst); der
--    Hash ist eindeutig – eine Karte gehört genau einer Person. Die Spalte last_used_at hält die letzte Anmeldung mit der
--    Karte fest (die Seite „Karten“ zeigt sie, nie den Karteninhalt).
-- 2. Funktion pdh_card_hash(text): derselbe Hash für Migration, Anlernen und Anmeldung (Großschreibung und Leerraum am Rand
--    zählen nicht, wie bisher beim Vergleich mit users.rfid_uid).
-- 3. Die bisher am Benutzer hinterlegte Karte (users.rfid_uid) wird als Karte der Person übernommen – nichts geht verloren.
--    Das alte Feld bleibt bis zur Folgeversion bestehen und wird bei der Anmeldung weiter mitgelesen.
-- 4. terminal_devices.cards_enroll: Einstellung je Terminal „Karten anlernen erlaubt“ (Vorgabe: nein). Nur an solchen
--    Terminals gibt es im Benutzermenü den Eintrag „Meine Karten“.
-- 5. Rechte people.cards.view (Seite „Karten“ unter Personal ansehen), people.cards.delete (Karten löschen) und
--    people.admin (Bereichsadministrator Personal). Wer bisher Benutzer verwalten darf (system.manage_users, überall),
--    durfte die Karte am Benutzer ändern und bekommt beide Rechte mit – niemand verliert etwas. Einzelrechte je Benutzer
--    genauso (auch ausdrückliche Verweigerungen).

CREATE OR REPLACE FUNCTION pdh_card_hash(uid text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT encode(sha256(convert_to('pdh-card:' || upper(btrim(uid)), 'UTF8')), 'hex')
$$;

CREATE TABLE IF NOT EXISTS user_cards (
    id                   uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id              uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    uid_hash             text        NOT NULL UNIQUE,
    created_at           timestamptz NOT NULL DEFAULT now(),
    last_used_at         timestamptz,
    enrolled_at_terminal uuid        REFERENCES terminal_devices(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS user_cards_user ON user_cards(user_id);

-- Bisherige Karten übernehmen. Steht dieselbe Karte bei mehreren Personen (war bisher mehrdeutig und damit unbrauchbar),
-- bekommt sie die älteste Person; die Zeile am anderen Benutzer bleibt unverändert.
INSERT INTO user_cards (user_id, uid_hash, created_at)
SELECT DISTINCT ON (pdh_card_hash(u.rfid_uid)) u.id, pdh_card_hash(u.rfid_uid), u.created_at
  FROM users u
 WHERE u.rfid_uid IS NOT NULL AND btrim(u.rfid_uid) <> ''
 ORDER BY pdh_card_hash(u.rfid_uid), u.created_at, u.id
ON CONFLICT (uid_hash) DO NOTHING;

-- Wird eine Karte gelöscht (Seite „Karten“, Benutzerformular, Löschen des Benutzers), enden alle Anmeldungen der Person:
-- Sitzungen vor diesem Zeitpunkt gelten nicht mehr (users.tokens_valid_after, Migration 404) und gemerkte Geräte
-- (login_devices) werden vergessen – unabhängig vom alten Feld users.rfid_uid.
CREATE OR REPLACE FUNCTION pdh_card_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE users SET tokens_valid_after = date_trunc('second', now()) WHERE id = OLD.user_id;
    DELETE FROM login_devices WHERE user_id = OLD.user_id;
    RETURN OLD;
END
$$;
DROP TRIGGER IF EXISTS user_cards_deleted ON user_cards;
CREATE TRIGGER user_cards_deleted AFTER DELETE ON user_cards
    FOR EACH ROW EXECUTE FUNCTION pdh_card_deleted();

ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS cards_enroll boolean NOT NULL DEFAULT false;

INSERT INTO permissions (key, label, category) VALUES
    ('people.cards.view',   'Karten: Seite „Karten“ ansehen (Person, Anzahl, letzte Anmeldung – nie der Karteninhalt)', 'Personal'),
    ('people.cards.delete', 'Karten: angelernte Karten löschen', 'Personal'),
    ('people.admin',        'Personal: Bereichsadministrator', 'Personal')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_users'
  CROSS JOIN permissions p WHERE p.key IN ('people.cards.view', 'people.cards.delete') AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Bereichsadministrator Personal: wie bei den anderen Bereichen (147, 153) anfangs nur die Rolle admin.
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key = 'admin' AND p.key = 'people.admin'
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, up.granted, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.manage_users'
  CROSS JOIN permissions p WHERE p.key IN ('people.cards.view', 'people.cards.delete') AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;
