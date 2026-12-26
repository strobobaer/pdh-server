-- 516_mcp_setup_right.up.sql
-- Recht mcp.setup „KI-Zugang (MCP): Einrichten“. Nur an Rollen mit system.manage_roles (auch je
-- Abteilung wie dort); weitere gibt der Administrator frei. Zusätzlich gilt immer das Recht der Seite.

INSERT INTO permissions (key, label, category) VALUES
    ('mcp.setup', 'KI-Zugang (MCP): Einrichten – Checklisten, Wartungspläne, Kategorien und Kataloge anlegen und ändern', 'KI-Zugang')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
FROM role_permissions rp
JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_roles'
CROSS JOIN permissions p
WHERE p.key = 'mcp.setup'
ON CONFLICT DO NOTHING;
