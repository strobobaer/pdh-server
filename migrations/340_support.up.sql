-- Verwaltung → Support: Recht support.manage (nur Rolle admin) und die gestellten
-- Anfragen zum Supportvertrag mit ihrem Versandstand. Wiederholbar.

INSERT INTO permissions (key, label, category)
VALUES ('support.manage', 'Support: Vertrag ansehen und Supportvertrag anfragen', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'support.manage' AND r.key = 'admin'
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS support_requests (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    company      TEXT NOT NULL,
    contact      TEXT NOT NULL,
    email        TEXT NOT NULL,
    phone        TEXT NOT NULL DEFAULT '',
    tier         TEXT NOT NULL CHECK (tier IN ('klein', 'mittel', 'gross')),
    start_date   DATE,
    onboarding   BOOLEAN NOT NULL DEFAULT FALSE,
    message      TEXT NOT NULL DEFAULT '',
    version      TEXT NOT NULL DEFAULT '',   -- PDH-Version beim Absenden
    active_users INT,                        -- aktive Benutzer beim Absenden (NULL = unbekannt)
    sent_at      TIMESTAMPTZ,                -- NULL = nicht verschickt
    error        TEXT NOT NULL DEFAULT ''    -- Grund, wenn nicht verschickt
);

CREATE INDEX IF NOT EXISTS support_requests_created ON support_requests (created_at DESC);
