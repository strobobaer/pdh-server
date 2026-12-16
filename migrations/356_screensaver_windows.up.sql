-- 356_screensaver_windows.up.sql
-- Bildschirmschoner Weg 2 (0.82.215): Recht, PCs als eigene Geräteart, Verteilcodes, signierte Programmdateien.
-- Nur hinzufügend und wiederholbar; ältere Server ignorieren die neuen Spalten und Tabellen.

-- Recht „Bildschirmschoner für Windows“: wer bisher Geräte koppeln durfte (system.manage_users),
-- darf es auch für PCs – in derselben Abteilungsebene; „überall“ gewinnt. Administratoren immer überall.
DO $$
DECLARE pid uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('screensaver.windows', 'Bildschirmschoner für Windows einrichten und PCs verwalten', 'System & Sicherheit')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT DISTINCT ON (rp.role_id) rp.role_id, pid, rp.department_id
      FROM role_permissions rp
      JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_users'
     ORDER BY rp.role_id, rp.department_id NULLS FIRST
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, pid FROM roles r WHERE r.key = 'admin'
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT DISTINCT ON (up.user_id) up.user_id, pid, true, up.department_id
      FROM user_permissions up
      JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.manage_users'
     WHERE up.granted
     ORDER BY up.user_id, up.department_id NULLS FIRST
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;

-- PCs mit dem Bildschirmschoner sind eigene Geräte; Terminal-Wege nehmen nur client_kind = 'terminal'.
ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS client_kind TEXT NOT NULL DEFAULT 'terminal';
ALTER TABLE terminal_devices DROP CONSTRAINT IF EXISTS terminal_devices_client_kind_check;
ALTER TABLE terminal_devices ADD CONSTRAINT terminal_devices_client_kind_check CHECK (client_kind IN ('terminal', 'schoner-pc'));
ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS client_os TEXT;
-- Grund einer Sperre, sichtbar in der PC-Liste: von Hand, vom PC selbst, 180 Tage ohne Kontakt, Testkopie
ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS revoked_reason TEXT;
ALTER TABLE terminal_devices DROP CONSTRAINT IF EXISTS terminal_devices_revoked_reason_check;
ALTER TABLE terminal_devices ADD CONSTRAINT terminal_devices_revoked_reason_check
    CHECK (revoked_reason IS NULL OR revoked_reason IN ('hand', 'selbst', 'ohne-kontakt', 'testkopie'));
CREATE INDEX IF NOT EXISTS terminal_devices_kind ON terminal_devices (client_kind);

-- Verteilcodes: höchstens 50 PCs und 24 Stunden; gespeichert wird nur der Hash
CREATE TABLE IF NOT EXISTS screensaver_pc_codes (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    code_sha256 TEXT NOT NULL UNIQUE,
    profile_id  UUID NOT NULL REFERENCES screensaver_profiles(id) ON DELETE CASCADE,
    max_uses    INT NOT NULL CHECK (max_uses BETWEEN 1 AND 50),
    uses        INT NOT NULL DEFAULT 0 CHECK (uses >= 0 AND uses <= max_uses),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (expires_at <= created_at + interval '24 hours')
);
CREATE INDEX IF NOT EXISTS idx_screensaver_pc_codes_profile ON screensaver_pc_codes (profile_id);

-- Vom PDH signierte Fassungen des Programms (je Programmversion); die Datei liegt in der Datenbank, damit beide
-- Server sie haben. build_sha256 = Serverbau, aus dem signiert wurde; cert_sha256 = Fingerabdruck des
-- Signaturzertifikats. Passt eins davon nicht mehr, wird neu signiert.
CREATE TABLE IF NOT EXISTS screensaver_pc_programs (
    version      TEXT PRIMARY KEY CHECK (version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    sha256       TEXT NOT NULL,
    size         BIGINT NOT NULL CHECK (size > 0 AND size <= 33554432),
    data         BYTEA NOT NULL,
    build_sha256 TEXT NOT NULL DEFAULT '',
    cert_sha256  TEXT NOT NULL DEFAULT '',
    timestamped  BOOLEAN NOT NULL DEFAULT false,
    uploaded_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    uploaded_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Code-Signatur-Zertifikat des PDH (höchstens eins). Eigene Tabelle statt app_settings: Die Spalte private_key_enc
-- fällt unter die Regel für geheime Spalten (internal/core/grafanadb), Grafana liest sie nie.
CREATE TABLE IF NOT EXISTS code_sign_keys (
    id              SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    cert_pem        TEXT NOT NULL,
    private_key_enc TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- Ein schon in app_settings abgelegtes Zertifikat (Vorabstand) übernehmen und dort entfernen
INSERT INTO code_sign_keys (id, cert_pem, private_key_enc)
SELECT 1, c.value, k.value FROM app_settings c JOIN app_settings k ON k.key = 'pki.codesign_key'
 WHERE c.key = 'pki.codesign_cert' AND c.value <> '' AND k.value <> ''
ON CONFLICT (id) DO NOTHING;
DELETE FROM app_settings WHERE key IN ('pki.codesign_cert', 'pki.codesign_key');
-- Grafana (falls eingerichtet): sofort nur die öffentlichen Spalten – nicht erst beim nächsten Start des PDH
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pdh_grafana') THEN
        REVOKE ALL ON code_sign_keys FROM pdh_grafana;
        GRANT SELECT (id, cert_pem, created_at) ON code_sign_keys TO pdh_grafana;
    END IF;
END $$;

-- Einmal-Codes für den Download der Programmdatei per PowerShell-Befehl: 15 Minuten, genau einmal, nur für die
-- Datei mit dem SHA-256, den der Befehl prüft (file_sha256)
CREATE TABLE IF NOT EXISTS screensaver_pc_downloads (
    code_sha256 TEXT PRIMARY KEY,
    file_sha256 TEXT NOT NULL CHECK (file_sha256 ~ '^[0-9a-f]{64}$'),
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at  TIMESTAMPTZ NOT NULL,
    used_at     TIMESTAMPTZ,
    CHECK (expires_at <= created_at + interval '15 minutes')
);
