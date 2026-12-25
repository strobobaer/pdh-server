-- 479_mcp_work.up.sql
-- KI-Zugang: Störungen, Tickets und Aufgaben anlegen und ändern (Entwurf
-- docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md, Paket 2).
--
--   tickets/faults.origin  neuer Wert „ki“ (Schild „KI-Zugang“)
--   Recht mcp.work         an alle Rollen mit mcp.write (auch je Abteilung wie dort). Weitere Rollen
--                          gibt der Administrator frei. Zusätzlich gilt immer das Fachrecht am Vorgang.
-- Nur hinzufügend.

ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_origin_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_origin_check
    CHECK (origin IN ('', 'web', 'easy', 'terminal', 'app', 'sync', 'alarm', 'system', 'mail', 'telegram', 'ki'));
ALTER TABLE faults DROP CONSTRAINT IF EXISTS faults_origin_check;
ALTER TABLE faults ADD CONSTRAINT faults_origin_check
    CHECK (origin IN ('', 'web', 'easy', 'terminal', 'app', 'sync', 'alarm', 'system', 'mail', 'telegram', 'ki'));

INSERT INTO permissions (key, label, category) VALUES
    ('mcp.work', 'KI-Zugang (MCP): Störungen, Tickets und Aufgaben anlegen und ändern', 'KI-Zugang')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
FROM role_permissions rp
JOIN permissions o ON o.id = rp.permission_id AND o.key = 'mcp.write'
CROSS JOIN permissions p
WHERE p.key = 'mcp.work'
ON CONFLICT DO NOTHING;
