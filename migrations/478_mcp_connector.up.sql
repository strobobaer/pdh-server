-- 478_mcp_connector.up.sql
-- KI-Zugang: Claude verbindet sich über die Anmeldung am PDH (OAuth, Entwurf
-- docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md, Paket 1).
--
--   mcp_tokens.kind          'key' = Zugangsschlüssel (wie bisher), 'connector' = Verbindung über die Anmeldung
--   mcp_connect_windows      „Mit Claude verbinden“: 15 Minuten Freigabe für das eigene Konto
--   mcp_oauth_requests       angefragte Freigabe (10 Minuten), an den Browser gebunden
--   mcp_oauth_codes          Einmal-Code (60 Sekunden), nur als SHA-256
--   mcp_oauth_pairs          Zugriffs- und Erneuerungs-Token einer Verbindung, nur als SHA-256
--   Recht mcp.connect        an alle Rollen mit mcp.use (auch je Abteilung wie dort).
--                            Niemand verliert etwas; die Funktion ist neu und ab Werk ausgeschaltet
--                            (app_settings „mcp_connector“ fehlt = aus).
-- Nur hinzufügend.

ALTER TABLE mcp_tokens ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'key';
ALTER TABLE mcp_tokens ADD COLUMN IF NOT EXISTS client_id text NOT NULL DEFAULT '';
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'mcp_tokens_kind_check') THEN
        ALTER TABLE mcp_tokens ADD CONSTRAINT mcp_tokens_kind_check CHECK (kind IN ('key', 'connector'));
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS mcp_connect_windows (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id    uuid NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS mcp_oauth_requests (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    ref_hash       char(64) NOT NULL UNIQUE,
    cookie_hash    char(64) NOT NULL,
    client_id      text NOT NULL,
    redirect_uri   text NOT NULL,
    state          text NOT NULL DEFAULT '',
    code_challenge text NOT NULL,
    scope          text NOT NULL DEFAULT '',
    sender         text NOT NULL DEFAULT '', -- Absender (IPv4 bzw. IPv6-/64) für die Obergrenze je Absender
    created_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS mcp_oauth_codes (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    code_hash      char(64) NOT NULL UNIQUE,
    token_id       uuid NOT NULL REFERENCES mcp_tokens(id) ON DELETE CASCADE,
    client_id      text NOT NULL,
    redirect_uri   text NOT NULL,
    code_challenge text NOT NULL,
    expires_at     timestamptz NOT NULL,
    used_at        timestamptz
);
CREATE INDEX IF NOT EXISTS idx_mcp_oauth_codes_token ON mcp_oauth_codes (token_id);

CREATE TABLE IF NOT EXISTS mcp_oauth_pairs (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    token_id       uuid NOT NULL REFERENCES mcp_tokens(id) ON DELETE CASCADE,
    access_hash    char(64) NOT NULL UNIQUE,
    refresh_hash   char(64) NOT NULL UNIQUE,
    access_expires timestamptz NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    rotated_at     timestamptz
);
CREATE INDEX IF NOT EXISTS idx_mcp_oauth_pairs_token ON mcp_oauth_pairs (token_id);

INSERT INTO permissions (key, label, category) VALUES
    ('mcp.connect', 'KI-Zugang (MCP): Claude über die Anmeldung verbinden', 'KI-Zugang')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
FROM role_permissions rp
JOIN permissions o ON o.id = rp.permission_id AND o.key = 'mcp.use'
CROSS JOIN permissions p
WHERE p.key = 'mcp.connect'
ON CONFLICT DO NOTHING;
