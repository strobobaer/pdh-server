-- 559_attachment_cleanup_right.up.sql
-- Anhänge gelöschter Vorgänge aufräumen (0.82.488): neues Recht, nur Administratoren, nur überall. Wiederholbar.

INSERT INTO permissions (key, label, category) VALUES
    ('system.attachments_cleanup', 'Anhänge gelöschter Vorgänge aufräumen (nur Administratoren)', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key = 'system.attachments_cleanup'
   AND NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = r.id AND x.permission_id = p.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;
