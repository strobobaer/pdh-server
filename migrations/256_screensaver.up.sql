-- 256_screensaver.up.sql
-- Bildschirmschoner Weg 1 (0.82.113): Rechte, Schoner-Profile mit eigenem Systembenutzer,
-- zugeordnete Browser, Freigabe je Folie (nach dem Update für alle Folien aus).

INSERT INTO permissions (key, label, category) VALUES
    ('screensaver.release', 'Folien für den Bildschirmschoner freigeben', 'Leitstand & Dashboards'),
    ('screensaver.assign',  'Browser einem Bildschirmschoner-Profil zuordnen', 'Leitstand & Dashboards')
ON CONFLICT (key) DO NOTHING;

-- Folien freigeben geht nur mit dem Recht überall: nur Rollen mit "Infobildschirm bearbeiten" überall
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, NULL FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'terminal.slides.edit'
  CROSS JOIN permissions p WHERE p.key = 'screensaver.release' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL;

-- Weitergabe mit Abteilungsebene, "überall" gewinnt (Muster Migration 254)
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.ui_defaults'
  CROSS JOIN permissions p WHERE p.key = 'screensaver.assign'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL;

-- Rolle der Schoner-Benutzer: ohne Rechte; Rechte nur als Einzelrechte mit Abteilung
INSERT INTO roles (key, label, is_builtin, level) VALUES ('bildschirmschoner', 'Bildschirmschoner', true, 0)
ON CONFLICT (key) DO NOTHING;

CREATE TABLE IF NOT EXISTS screensaver_profiles (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name           VARCHAR(100) NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    department_id  UUID REFERENCES departments(id) ON DELETE SET NULL,
    system_user_id UUID UNIQUE REFERENCES users(id) ON DELETE RESTRICT,
    is_default     BOOLEAN NOT NULL DEFAULT false,
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_screensaver_profiles_name ON screensaver_profiles (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS idx_screensaver_profiles_default ON screensaver_profiles (is_default) WHERE is_default;

CREATE TABLE IF NOT EXISTS screensaver_devices (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id   UUID NOT NULL REFERENCES screensaver_profiles(id) ON DELETE RESTRICT,
    name         VARCHAR(100) NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    secret_hash  TEXT NOT NULL UNIQUE,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_screensaver_devices_profile ON screensaver_devices (profile_id);

ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS screensaver_release BOOLEAN NOT NULL DEFAULT false;

-- Vorgabe-Profil "Allgemein" samt Systembenutzer (kein Kennwort: '!' passt zu keinem bcrypt-Hash)
DO $$
DECLARE uid UUID;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM screensaver_profiles WHERE is_default) THEN
        INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, is_system_user, active)
        VALUES ('schoner-' || substr(md5(random()::text), 1, 12), 'schoner-allgemein@schoner.invalid', '!',
                'Bildschirmschoner', 'Allgemein', 'bildschirmschoner', '', '', true, true)
        RETURNING id INTO uid;
        INSERT INTO screensaver_profiles (name, system_user_id, is_default) VALUES ('Allgemein', uid, true);
    END IF;
END $$;
