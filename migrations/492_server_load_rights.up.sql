-- 492_server_load_rights.up.sql
-- Serverauslastung (0.82.436): neue Rechte „ansehen“ und „Warnungen einstellen“, anfangs nur Administratoren,
-- nur überall. Wiederholbar.

INSERT INTO permissions (key, label, category) VALUES
    ('system.load_view', 'Serverauslastung ansehen', 'System & Sicherheit'),
    ('system.load_manage', 'Serverauslastung: Warnungen einstellen', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key IN ('system.load_view', 'system.load_manage')
   AND NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = r.id AND x.permission_id = p.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;
