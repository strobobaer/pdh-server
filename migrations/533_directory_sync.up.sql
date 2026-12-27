-- Schnittstelle domainctl ↔ PDH (0.82.463, Entwurf 2026-12-27-domainctl-schnittstelle-design.md, Pakete 1–3):
-- Zustand „Kopie“, Verknüpfung mit dem Domänen-Konto, Urheber „domainctl“ und das Recht system.directory_sync.
-- Vorgabe aus: ohne Einschalten ändert sich nichts. Rein hinzufügend und wiederholbar.

-- „Kopie“: ein Konto, das nicht anmeldbar ist (active = false), aber auch nicht gesperrt – der Nextcloud-Abgleich
-- fasst es nicht an. directory_lock merkt sich, dass die Sperre über die Schnittstelle kam und was vorher galt
-- ('aktiv' oder 'kopie'). directory_nc_release: der nächste Abgleich gibt das Nextcloud-Konto einmal frei.
ALTER TABLE users ADD COLUMN IF NOT EXISTS directory_copy boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN IF NOT EXISTS directory_lock text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS directory_nc_release boolean NOT NULL DEFAULT false;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'users_directory_state_check' AND conrelid = 'users'::regclass) THEN
        ALTER TABLE users ADD CONSTRAINT users_directory_state_check
            CHECK (directory_lock IN ('', 'aktiv', 'kopie') AND NOT (active AND (directory_copy OR directory_lock <> '')));
    END IF;
END $$;

-- Aktiv wird eine Kopie oder eine über die Schnittstelle gesperrte Person nur auf den dafür vorgesehenen Wegen
-- (Benutzerverwaltung „Freischalten“, Schnittstelle „Sperre aufheben“), nie nebenbei durch ein Skript oder SQL.
CREATE OR REPLACE FUNCTION pdh_users_directory_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.active AND NOT OLD.active AND (OLD.directory_copy OR OLD.directory_lock <> '') THEN
        IF current_setting('pdh.directory_release', true) IS DISTINCT FROM 'on' THEN
            RAISE EXCEPTION 'Dieses Konto ist eine Kopie oder über domainctl gesperrt: Freischalten nur in der Benutzerverwaltung des PDH';
        END IF;
        NEW.directory_copy := false;
        NEW.directory_lock := '';
        NEW.directory_nc_release := false;
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS users_directory_guard ON users;
CREATE TRIGGER users_directory_guard BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_users_directory_guard();

-- Verknüpfung PDH-Konto ↔ objectGUID des Domänen-Kontos (klein, mit Bindestrichen), beide Seiten eindeutig.
CREATE TABLE IF NOT EXISTS directory_links (
    user_id    uuid        PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    kennung    text        NOT NULL UNIQUE CHECK (kennung ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Urheber „domainctl“ im Änderungsverlauf: ein Bot-Konto ohne Anmeldung (wie „Gast“).
INSERT INTO users (id, username, password_hash, first_name, last_name, role, active, is_bot)
VALUES ('00000000-0000-4000-8000-00000000d0d3', 'pdh-domainctl', '!', 'domainctl', '', 'worker', false, true)
ON CONFLICT DO NOTHING;

-- Feste Kennung dieser Datenbank (im Verbund auf beiden Servern gleich).
INSERT INTO app_settings (key, value) VALUES ('directory.server_id', pdh_uuid_v7()::text)
ON CONFLICT (key) DO NOTHING;

INSERT INTO permissions (key, label, category) VALUES
    ('system.directory_sync', 'Abgleich mit domainctl einrichten', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL FROM roles r, permissions p
 WHERE r.key = 'admin' AND p.key = 'system.directory_sync'
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;
