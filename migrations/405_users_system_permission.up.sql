-- Sicherheitspaket 5b: Systembenutzer (Terminal- und Leitstand-Konten mit sehr langen Anmeldungen)
-- legt und ändert nur noch, wer das Recht users.system hat (nur überall).
-- Rolle admin, alle Rollen mit dem Terminal-Recht hmi.manage überall und Einzelrechte mit hmi.manage überall
-- behalten damit ihren Zugang. Wiederholbar.

INSERT INTO permissions (key, label, category) VALUES
    ('users.system', 'Systembenutzer (Terminal, Leitstand) anlegen und ändern', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'users.system' AND (
    r.key = 'admin' OR EXISTS (
        SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
         WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'hmi.manage'))
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, true, NULL::uuid
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'hmi.manage'
  CROSS JOIN permissions p
 WHERE p.key = 'users.system' AND up.granted AND up.department_id IS NULL
ON CONFLICT DO NOTHING;
