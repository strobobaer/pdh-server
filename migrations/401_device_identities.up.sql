-- 401_device_identities.up.sql
-- Geräteidentität (0.82.248, Entwurf 2026-12-18-pdh-netz-geraeteidentitaet-design.md): je Gerät eine unveränderliche
-- Kennung und ein stabiler Name (<art>-<name>.pipinet), ein Zertifikat der PDH-CA mit kurzer Laufzeit und ein
-- rollierender Schlüssel-Fingerabdruck (aktuell und vorher). Nur hinzufügend und wiederholbar.

CREATE TABLE IF NOT EXISTS device_identities (
    id               UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    art              TEXT NOT NULL CHECK (art IN ('schoner-pc', 'terminal', 'app', 'lieferant', 'server')),
    name             TEXT NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}\.pipinet$'),
    label            TEXT NOT NULL DEFAULT '',
    department_id    UUID REFERENCES departments(id) ON DELETE SET NULL,
    ref_id           UUID,                         -- zugehörige Zeile der Geräteart (z. B. terminal_devices.id)
    pub_cur          BYTEA NOT NULL CHECK (octet_length(pub_cur) = 32),
    fp_cur           TEXT NOT NULL CHECK (fp_cur ~ '^[0-9a-f]{64}$'),
    pub_prev         BYTEA CHECK (pub_prev IS NULL OR octet_length(pub_prev) = 32),
    fp_prev          TEXT CHECK (fp_prev IS NULL OR fp_prev ~ '^[0-9a-f]{64}$'),
    prev_valid_until TIMESTAMPTZ,
    cert_pem         TEXT NOT NULL,
    serial           TEXT NOT NULL,
    issued_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at       TIMESTAMPTZ NOT NULL,
    renewed_at       TIMESTAMPTZ,
    expiry_warned_at TIMESTAMPTZ,
    last_seen_at     TIMESTAMPTZ,
    cur_used_at      TIMESTAMPTZ,                  -- erste Anfrage mit dem aktuellen Schlüssel (NULL = noch nie benutzt)
    revoked_at       TIMESTAMPTZ,
    revoked_reason   TEXT CHECK (revoked_reason IS NULL OR revoked_reason IN ('hand', 'selbst', 'ohne-kontakt', 'ersetzt', 'entfernt')),
    revoked_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    created_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK ((fp_prev IS NULL) = (pub_prev IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_device_identities_art ON device_identities (art);
CREATE INDEX IF NOT EXISTS idx_device_identities_ref ON device_identities (ref_id) WHERE ref_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_device_identities_expiry ON device_identities (expires_at) WHERE revoked_at IS NULL;

-- Kennung, Art und Name sind unveränderlich; Namen werden nie wiederverwendet, deshalb auch kein Löschen
-- (Ausnahme für Aufräumläufe der Tests: pdh.allow_identity_delete = on in derselben Transaktion).
CREATE OR REPLACE FUNCTION pdh_device_identity_guard() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF COALESCE(current_setting('pdh.allow_identity_delete', true), '') = 'on' THEN
            RETURN OLD;
        END IF;
        RAISE EXCEPTION 'Geräteidentitäten werden nie gelöscht (Name bleibt reserviert)' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.id <> OLD.id OR NEW.art <> OLD.art OR NEW.name <> OLD.name OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'Kennung, Art und Name einer Geräteidentität sind unveränderlich' USING ERRCODE = 'P0001';
    END IF;
    -- eine Sperre von Hand (Grund 'hand') ist unumkehrbar – auch mit den Ausnahmen für Tests und Neu-Koppeln
    IF OLD.revoked_reason = 'hand' AND (NEW.revoked_at IS NULL OR NEW.revoked_reason IS DISTINCT FROM 'hand') THEN
        RAISE EXCEPTION 'Eine von Hand gesperrte Geräteidentität bleibt gesperrt' USING ERRCODE = 'P0001';
    END IF;
    -- eine Sperre wird nie von selbst aufgehoben (nur das bewusste Wiederverwenden desselben Namens beim Neu-Koppeln)
    IF OLD.revoked_at IS NOT NULL AND NEW.revoked_at IS NULL AND COALESCE(current_setting('pdh.allow_identity_reuse', true), '') <> 'on' THEN
        RAISE EXCEPTION 'Eine gesperrte Geräteidentität bleibt gesperrt' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS pdh_device_identity_guard ON device_identities;
CREATE TRIGGER pdh_device_identity_guard BEFORE UPDATE OR DELETE ON device_identities
    FOR EACH ROW EXECUTE FUNCTION pdh_device_identity_guard();

-- Ereignisse (Ausstellen, Erneuern, Sperren, Meldungen) – nur anhängen
CREATE TABLE IF NOT EXISTS device_identity_events (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    identity_id UUID NOT NULL REFERENCES device_identities(id),
    at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    event       TEXT NOT NULL CHECK (event IN ('ausgestellt', 'erneuert', 'gesperrt', 'wiederverwendet', 'ablauf-gemeldet', 'abweichung')),
    by_user     UUID REFERENCES users(id) ON DELETE SET NULL,
    note        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_device_identity_events ON device_identity_events (identity_id, at DESC);

-- Alle je ausgestellten Seriennummern einer Identität (die Sperrliste muss auch frühere Zertifikate kennen: beim
-- Erneuern/Weiterführen wechselt die Seriennummer, die alte bleibt bis zum Ablauf gültig, solange nichts gesperrt ist).
CREATE TABLE IF NOT EXISTS device_identity_serials (
    serial      TEXT PRIMARY KEY,
    identity_id UUID NOT NULL REFERENCES device_identities(id) ON DELETE CASCADE,
    not_after   TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_device_identity_serials_rev ON device_identity_serials (not_after) WHERE revoked_at IS NOT NULL;

CREATE OR REPLACE FUNCTION pdh_device_identity_serials() RETURNS trigger AS $$
BEGIN
    IF NEW.serial <> '' THEN
        INSERT INTO device_identity_serials (serial, identity_id, not_after) VALUES (NEW.serial, NEW.id, NEW.expires_at)
        ON CONFLICT (serial) DO UPDATE SET not_after = GREATEST(device_identity_serials.not_after, EXCLUDED.not_after);
    END IF;
    IF NEW.revoked_at IS NOT NULL THEN
        UPDATE device_identity_serials SET revoked_at = NEW.revoked_at WHERE identity_id = NEW.id AND revoked_at IS NULL;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS pdh_device_identity_serials ON device_identities;
CREATE TRIGGER pdh_device_identity_serials AFTER INSERT OR UPDATE OF serial, expires_at, revoked_at ON device_identities
    FOR EACH ROW EXECUTE FUNCTION pdh_device_identity_serials();
INSERT INTO device_identity_serials (serial, identity_id, not_after, revoked_at)
SELECT serial, id, expires_at, revoked_at FROM device_identities WHERE serial <> ''
ON CONFLICT (serial) DO NOTHING;

-- Schlüssel der Pipinet-CA: eigene Tabelle (wie code_sign_keys, Migration 356) – die Spalte private_key_enc ist für
-- die Grafana-Rolle gesperrt; app_settings liest Grafana ganz.
CREATE TABLE IF NOT EXISTS pipinet_ca_keys (
    id              SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    cert_pem        TEXT NOT NULL,
    private_key_enc TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO pipinet_ca_keys (id, cert_pem, private_key_enc)
SELECT 1, c.value, k.value FROM app_settings c JOIN app_settings k ON k.key = 'pipinet.ca_key'
 WHERE c.key = 'pipinet.ca_cert' AND c.value <> '' AND k.value <> ''
ON CONFLICT (id) DO NOTHING;
DELETE FROM app_settings WHERE key IN ('pipinet.ca_cert', 'pipinet.ca_key');
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pdh_grafana') THEN
        REVOKE ALL ON pipinet_ca_keys FROM pdh_grafana;
        GRANT SELECT (id, cert_pem, created_at) ON pipinet_ca_keys TO pdh_grafana;
    END IF;
END $$;

-- Recht „Geräteidentitäten verwalten“ (nur überall): wer bisher Netze verwalten durfte (system.network_admin),
-- und Administratoren. Niemand wird durch das Update ausgesperrt.
DO $$
DECLARE pid uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('devices.admin', 'Geräteidentitäten verwalten (ansehen, sperren)', 'System & Sicherheit')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT DISTINCT rp.role_id, pid
      FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.network_admin'
     WHERE rp.department_id IS NULL
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, pid FROM roles r WHERE r.key = 'admin'
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted)
    SELECT DISTINCT up.user_id, pid, true
      FROM user_permissions up JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.network_admin'
     WHERE up.granted AND up.department_id IS NULL
    ON CONFLICT (user_id, permission_id) DO NOTHING;

    -- ein Einzelverbot von system.network_admin gilt auch für das neue Recht
    INSERT INTO user_permissions (user_id, permission_id, granted)
    SELECT DISTINCT up.user_id, pid, false
      FROM user_permissions up JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.network_admin'
     WHERE NOT up.granted
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;
