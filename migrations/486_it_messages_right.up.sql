-- Geräte im Netz (0.82.433, Entwurf 2026-12-24-protokoll-alle-quellen-design.md, Paket 3): neues Recht
-- „Geräte-Meldungen ansehen“. Anfangs nur die Rolle admin und wer den Bereich IT verwaltet (it.admin),
-- jeweils in derselben Abteilung. Die Meldungen selbst liegen in Dateien, nicht in der Datenbank.
-- Rein hinzufügend und wiederholbar.

INSERT INTO permissions (key, label, category) VALUES
    ('it.messages', 'IT: Geräte-Meldungen ansehen', 'IT')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL FROM roles r, permissions p
 WHERE r.key = 'admin' AND p.key = 'it.messages'
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id AND po.key = 'it.admin'
  JOIN permissions pn ON pn.key = 'it.messages'
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = rp.role_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM rp.department_id)
ON CONFLICT DO NOTHING;

-- Einzelrechte: Erlaubnis wie Verbot der Bereichsverwaltung IT
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, pn.id, bool_and(up.granted), up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id AND po.key = 'it.admin'
  JOIN permissions pn ON pn.key = 'it.messages'
 WHERE NOT EXISTS (SELECT 1 FROM user_permissions x
                    WHERE x.user_id = up.user_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM up.department_id)
 GROUP BY up.user_id, pn.id, up.department_id
ON CONFLICT DO NOTHING;
