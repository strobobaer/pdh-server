-- 553_mcp_areas.up.sql
-- KI-Zugang: Wartung, Material und Zeiten (Entwurf
-- docs/superpowers/specs/2026-12-28-ki-zugang-wartung-material-zeiten-design.md).
--
-- Drei Rechte öffnen nur den Weg über die KI; das Fachrecht am Datensatz gilt immer zusätzlich. Sie gehen an
-- alle Rollen und Personen mit mcp.work (je Abteilung und mit Verboten wie dort). Die Bereiche selbst sind ab Werk
-- ausgeschaltet (app_settings mcp.area.*, fehlt = aus) – durch das Update darf kein Zugang mehr als vorher.

INSERT INTO permissions (key, label, category) VALUES
    ('mcp.maintenance', 'KI-Zugang (MCP): Wartungsaufträge anlegen, ausfüllen und abschließen', 'KI-Zugang'),
    ('mcp.stock',       'KI-Zugang (MCP): Material suchen, reservieren und Buchungen vorschlagen', 'KI-Zugang'),
    ('mcp.time',        'KI-Zugang (MCP): eigene Zeiten lesen und Buchungen vorschlagen', 'KI-Zugang')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
FROM role_permissions rp
JOIN permissions o ON o.id = rp.permission_id AND o.key = 'mcp.work'
CROSS JOIN permissions p
WHERE p.key IN ('mcp.maintenance', 'mcp.stock', 'mcp.time')
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id
FROM user_permissions up
JOIN permissions o ON o.id = up.permission_id AND o.key = 'mcp.work'
CROSS JOIN permissions p
WHERE p.key IN ('mcp.maintenance', 'mcp.stock', 'mcp.time')
ON CONFLICT (user_id, permission_id) DO NOTHING;
