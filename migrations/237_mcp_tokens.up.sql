-- 237_mcp_tokens.up.sql
-- KI-Zugang (MCP) für das PDH (0.82.91): KI-Werkzeuge wie Claude Desktop oder Claude
-- Code fragen das PDH über den Endpunkt /mcp ab (Model Context Protocol), mit genau den
-- Rechten der Person, der der Zugangsschlüssel gehört. Gespeichert wird nur der
-- SHA-256 des Schlüssels; der Schlüssel selbst erscheint einmal beim Anlegen.
--
-- Rechte: mcp.use (eigene Schlüssel anlegen und den Zugang nutzen) und mcp.admin
-- (Bereichsadministrator: alle Schlüssel sehen und zurückziehen) bekommen die Rollen
-- mit systemweiter Rollenverwaltung. Der Zugang ist neu – niemand verliert etwas,
-- weitere Rollen schaltet der Administrator frei. Nur hinzufügend.

CREATE TABLE IF NOT EXISTS mcp_tokens (
    id           uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id      uuid         NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         varchar(80)  NOT NULL,
    token_hash   char(64)     NOT NULL UNIQUE,
    prefix       varchar(16)  NOT NULL,
    created_at   timestamptz  NOT NULL DEFAULT now(),
    expires_at   timestamptz  NOT NULL,
    last_used_at timestamptz,
    revoked_at   timestamptz
);

CREATE INDEX IF NOT EXISTS idx_mcp_tokens_user ON mcp_tokens (user_id);

INSERT INTO permissions (key, label, category) VALUES
    ('mcp.use', 'KI-Zugang (MCP): eigene Zugangsschlüssel anlegen und nutzen', 'KI-Zugang'),
    ('mcp.admin', 'KI-Zugang (MCP): alle Zugangsschlüssel sehen und zurückziehen (Bereichsadministrator)', 'KI-Zugang')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key IN ('mcp.use', 'mcp.admin') AND EXISTS (
    SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
    WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'system.manage_roles')
ON CONFLICT DO NOTHING;
