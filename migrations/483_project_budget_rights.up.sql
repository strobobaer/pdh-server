-- 483_project_budget_rights.up.sql
-- Generalüberholung Teil 2 (0.82.430): neue Rechte „Projektbudget sehen“ und „Projektbudget bearbeiten“.
-- Sie bekommt nur, wer Projekte heute verwaltet (projects.edit oder projects.admin) – Rollen und
-- Einzelrechte, in derselben Abteilung, Erlaubnisse und Verbote gleich. Wiederholbar: nur Zeilen, die es
-- noch nicht gibt.

INSERT INTO permissions (key, label, category) VALUES
    ('projects.budget_view', 'Projekte: Budget sehen', 'Aufgaben & Projekte'),
    ('projects.budget_edit', 'Projekte: Budget bearbeiten', 'Aufgaben & Projekte')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id AND po.key IN ('projects.edit', 'projects.admin')
  JOIN permissions pn ON pn.key IN ('projects.budget_view', 'projects.budget_edit')
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = rp.role_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM rp.department_id)
ON CONFLICT DO NOTHING;

-- je Person und Abteilung höchstens eine Zeile; widersprechen sich projects.edit und projects.admin,
-- gilt das Verbot (bool_and)
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, pn.id, bool_and(up.granted), up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id AND po.key IN ('projects.edit', 'projects.admin')
  JOIN permissions pn ON pn.key IN ('projects.budget_view', 'projects.budget_edit')
 WHERE NOT EXISTS (SELECT 1 FROM user_permissions x
                    WHERE x.user_id = up.user_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM up.department_id)
 GROUP BY up.user_id, pn.id, up.department_id
ON CONFLICT DO NOTHING;
