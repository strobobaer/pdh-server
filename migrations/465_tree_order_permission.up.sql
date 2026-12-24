-- 465_tree_order_permission.up.sql
-- Verwaltungsbaum ordnen (0.82.407, Entwurf 2026-12-24-baum-stammdaten-design.md, Teil 3). Die Ordnung gilt für
-- alle, das Recht wirkt nur überall. Wer die Oberflächen-Vorgaben (system.ui_defaults) überall hat, bekommt es –
-- Rollen und Einzelrechte (auch Verbote). Nie an die Systemrollen „bildschirmschoner“ und „terminal“. Wiederholbar.
INSERT INTO permissions (key, label, category) VALUES
    ('system.tree_order', 'Verwaltungsbaum ordnen', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, n.id, NULL::uuid
  FROM role_permissions rp
  JOIN roles r ON r.id = rp.role_id AND r.key NOT IN ('bildschirmschoner', 'terminal')
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.ui_defaults'
  JOIN permissions n ON n.key = 'system.tree_order'
 WHERE rp.department_id IS NULL
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, n.id, up.granted, NULL::uuid
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.ui_defaults'
  JOIN permissions n ON n.key = 'system.tree_order'
 WHERE up.department_id IS NULL
ON CONFLICT DO NOTHING;
