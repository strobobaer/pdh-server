-- 393_host_terminal.up.sql
-- Terminal zum Linux-Host (Entwurf 2026-12-17-host-terminal, 0.82.233): Ein Administrator öffnet im
-- Bereich „Dienste“ eine Shell auf dem Server, auf dem er angemeldet ist (als Dienstbenutzer des PDH).
-- Das entspricht root auf diesem Server, unabhängig von sudo: der Dienstbenutzer kann das PDH, seine
-- Einstellungsdatei und damit den Update-Agenten (root) steuern. Das Recht gilt nur überall, bekommt per Migration
-- nur die Rolle Administrator und ist NICHT im Bereichsadministrator „services.admin“ enthalten
-- (Ausnahme in rbac.AreaAdminKey).
--
-- host_terminal_sessions: wer wann eine Shell hatte (Start, Ende, Grund, Absender). Keine Tastenanschläge.
-- Aufbewahrung 365 Tage (aufgeräumt beim Öffnen jeder neuen Sitzung, host_terminal.go).

INSERT INTO permissions (key, label, category) VALUES
    ('services.terminal', 'Terminal zum Linux-Host öffnen (entspricht root auf diesem Server, unabhängig von sudo; nur überall, nicht im Bereichsadministrator „Dienste“ enthalten)', 'Dienste')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key = 'admin' AND p.key = 'services.terminal'
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS host_terminal_sessions (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id     uuid REFERENCES users(id) ON DELETE SET NULL,
    user_name   text NOT NULL DEFAULT '',
    server      text NOT NULL DEFAULT '',
    shell_user  text NOT NULL DEFAULT '',
    started_at  timestamptz NOT NULL DEFAULT now(),
    ended_at    timestamptz,
    end_reason  text NOT NULL DEFAULT '',
    remote_addr text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_host_terminal_sessions_started ON host_terminal_sessions (started_at DESC);
