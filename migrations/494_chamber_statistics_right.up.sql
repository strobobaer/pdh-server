-- Statistik Trockenkammern (0.82.438): neues Recht „Statistik Trockenkammern ansehen“.
-- Es bekommt, wer heute Anlagen ansieht (oder bearbeitet) UND Auswertungen sieht (statistics.view),
-- in der Abteilung des Anlagenrechts, sowie die Bereichsverwaltung der Anlagen (infrastructure.admin).
-- Rollen und Einzelrechte. Wiederholbar: nur Zeilen, die es noch nicht gibt.

INSERT INTO permissions (key, label, category) VALUES
    ('infrastructure.statistics', 'Statistik Trockenkammern ansehen', 'Infrastruktur & Anlagen')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id
   AND po.key IN ('infrastructure.view', 'infrastructure.edit', 'infrastructure.admin')
  JOIN permissions pn ON pn.key = 'infrastructure.statistics'
 WHERE (po.key = 'infrastructure.admin'
        OR EXISTS (SELECT 1 FROM role_permissions s JOIN permissions ps ON ps.id = s.permission_id
                    WHERE s.role_id = rp.role_id AND ps.key = 'statistics.view'))
   AND NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = rp.role_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM rp.department_id)
ON CONFLICT DO NOTHING;

-- Einzelrechte: Personen, die eines der beiden Rechte einzeln haben und das andere einzeln oder
-- über die Rolle. Ein einzelnes Verbot bleibt ein Verbot (dann entsteht hier keine Erlaubnis).
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, pn.id, true, up.department_id
  FROM user_permissions up
  JOIN users u ON u.id = up.user_id
  JOIN permissions po ON po.id = up.permission_id
   AND po.key IN ('infrastructure.view', 'infrastructure.edit', 'infrastructure.admin', 'statistics.view')
  JOIN permissions pn ON pn.key = 'infrastructure.statistics'
 WHERE up.granted
   AND (po.key = 'infrastructure.admin' OR (
        (EXISTS (SELECT 1 FROM user_permissions a JOIN permissions pa ON pa.id = a.permission_id
                  WHERE a.user_id = up.user_id AND a.granted AND pa.key IN ('infrastructure.view', 'infrastructure.edit'))
         OR EXISTS (SELECT 1 FROM roles r JOIN role_permissions rp ON rp.role_id = r.id JOIN permissions pa ON pa.id = rp.permission_id
                  WHERE r.key = u.role::text AND pa.key IN ('infrastructure.view', 'infrastructure.edit')))
    AND (EXISTS (SELECT 1 FROM user_permissions a JOIN permissions pa ON pa.id = a.permission_id
                  WHERE a.user_id = up.user_id AND a.granted AND pa.key = 'statistics.view')
         OR EXISTS (SELECT 1 FROM roles r JOIN role_permissions rp ON rp.role_id = r.id JOIN permissions pa ON pa.id = rp.permission_id
                  WHERE r.key = u.role::text AND pa.key = 'statistics.view'))))
   AND NOT EXISTS (SELECT 1 FROM user_permissions x
                    WHERE x.user_id = up.user_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM up.department_id)
 GROUP BY up.user_id, pn.id, up.department_id
ON CONFLICT DO NOTHING;
