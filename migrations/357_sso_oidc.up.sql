-- Anmeldung per SSO (OpenID Connect), 0.82.214 (gebaut als 276).
-- kind 'entra' nimmt Tenant/Client-ID/Secret aus den Server-Einstellungen (PDH_MICROSOFT_*),
-- kind 'oidc' hat eigene Werte (Secret verschlüsselt, enc:v1:).
CREATE TABLE IF NOT EXISTS sso_providers (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind           text NOT NULL CHECK (kind IN ('entra','oidc')),
    label          text NOT NULL,
    issuer         text NOT NULL DEFAULT '',
    tenant_guid    text NOT NULL DEFAULT '',
    client_id      text NOT NULL DEFAULT '',
    client_secret  text NOT NULL DEFAULT '',
    scopes         text NOT NULL DEFAULT 'openid profile email',
    prompt_login   boolean NOT NULL DEFAULT true,
    enabled        boolean NOT NULL DEFAULT false,
    sort           int NOT NULL DEFAULT 0,
    checked_at     timestamptz,
    checked_fp     text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    updated_by     uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS sso_providers_one_entra ON sso_providers (kind) WHERE kind = 'entra';

-- Bindung PDH-Konto <-> Identität beim Anbieter (Entra: issuer mit Tenant-GUID, subject = oid).
CREATE TABLE IF NOT EXISTS sso_identities (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    provider_id    uuid NOT NULL REFERENCES sso_providers(id) ON DELETE CASCADE,
    issuer         text NOT NULL,
    subject        text NOT NULL,
    user_id        uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    bound_via      text NOT NULL CHECK (bound_via IN ('expected','self')), -- vorgemerkte Kennung (Administrator) oder selbst verbunden
    display_name   text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_login_at  timestamptz,
    UNIQUE (issuer, subject),
    UNIQUE (provider_id, user_id)
);

-- Vormerkung: Ein Administrator trägt am Benutzer die erwartete Kennung ein (keine Zuordnung über E-Mail, UPN oder Graph-Mail).
-- Die erste Anmeldung mit genau dieser Kennung bindet das Konto einmalig; danach gilt nur die feste Bindung (issuer + sub),
-- die Vormerkung wird gelöscht. Sie gilt nur für den Anbieter, für den sie angelegt wurde.
CREATE TABLE IF NOT EXISTS sso_expected (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    provider_id uuid NOT NULL REFERENCES sso_providers(id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('oid','upn','sub','email')),
    value       text NOT NULL CHECK (value <> ''),
    created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_id, user_id),
    UNIQUE (provider_id, kind, value)
);

-- Verbrauchte Start-Links aus Nextcloud (einmalig je Signatur, bis zum Ablauf).
CREATE TABLE IF NOT EXISTS sso_nextcloud_used (
    sig        text PRIMARY KEY,
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sso_nextcloud_used_exp ON sso_nextcloud_used (expires_at);

-- Stand des Anbieters: zählt bei jedem Wechsel von Aussteller oder Mandant hoch. Ein laufender Rückruf
-- schreibt seine Bindung nur, wenn der Stand noch derselbe ist.
ALTER TABLE sso_providers ADD COLUMN IF NOT EXISTS rev integer NOT NULL DEFAULT 1;

-- Kartensitzung am Terminal: wurde sie mit Benutzer und Kennwort gestartet? Unter „Nur SSO“ öffnet das kein PDH.
ALTER TABLE terminal_card_sessions ADD COLUMN IF NOT EXISTS via_password boolean NOT NULL DEFAULT false;

-- Nextcloud-Benutzerkennung eindeutig (Anmeldung per SSO aus Nextcloud ordnet darüber zu). Gibt es schon Dubletten,
-- bleibt der Index aus (Warnung im Protokoll der Migration); die Anmeldung lehnt mehrdeutige Kennungen ohnehin ab.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM users WHERE coalesce(nextcloud_user_id, '') <> '' GROUP BY nextcloud_user_id HAVING count(*) > 1) THEN
        RAISE WARNING 'users.nextcloud_user_id hat Dubletten – eindeutiger Index nicht angelegt; Dubletten bereinigen und Index users_nextcloud_user_id_uniq von Hand anlegen';
    ELSE
        CREATE UNIQUE INDEX IF NOT EXISTS users_nextcloud_user_id_uniq ON users (nextcloud_user_id) WHERE coalesce(nextcloud_user_id, '') <> '';
    END IF;
END $$;

-- Ausnahme von „Nur SSO“ je Benutzer.
ALTER TABLE users ADD COLUMN IF NOT EXISTS sso_password_exempt boolean NOT NULL DEFAULT false;

INSERT INTO permissions (key, label, category) VALUES
    ('system.sso', 'Anmeldung per SSO einrichten, „Nur SSO“ schalten, Ausnahmen festlegen', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'system.sso' AND EXISTS (
    SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
    WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'system.server_config')
ON CONFLICT DO NOTHING;

-- Damit niemand ausgesperrt wird: aktive Administratoren sind zunächst Ausnahme von „Nur SSO“.
UPDATE users SET sso_password_exempt = true WHERE active AND role = 'admin';

-- Ändern sich Rolle oder Einzelrechte eines Kontos, verfallen seine Vormerkungen: Sie wurden für den alten Stand
-- angelegt. Wird ein Konto befördert (Rolle mit höherer Stufe), werden Bindungen gelöst, die über eine Vormerkung
-- entstanden sind – wer sie angelegt hat, steht vielleicht nicht über dem neuen Rang. Selbst verbundene bleiben.
CREATE OR REPLACE FUNCTION pdh_sso_user_role_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.role IS DISTINCT FROM OLD.role THEN
        DELETE FROM sso_expected WHERE user_id = NEW.id;
        IF coalesce((SELECT level FROM roles WHERE key = NEW.role), 0) > coalesce((SELECT level FROM roles WHERE key = OLD.role), 0) THEN
            DELETE FROM sso_identities WHERE user_id = NEW.id AND bound_via = 'expected';
        END IF;
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_sso_user_role_change ON users;
CREATE TRIGGER trg_sso_user_role_change AFTER UPDATE OF role ON users
    FOR EACH ROW EXECUTE FUNCTION pdh_sso_user_role_change();

CREATE OR REPLACE FUNCTION pdh_sso_user_perm_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        DELETE FROM sso_expected WHERE user_id = OLD.user_id;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        DELETE FROM sso_expected WHERE user_id = NEW.user_id;
    END IF;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_sso_user_perm_change ON user_permissions;
CREATE TRIGGER trg_sso_user_perm_change AFTER INSERT OR UPDATE OR DELETE ON user_permissions
    FOR EACH ROW EXECUTE FUNCTION pdh_sso_user_perm_change();