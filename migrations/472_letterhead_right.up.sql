-- Firmenweiter Kopf und Fuß (0.82.422): neues Recht „Firmenkopf gestalten“ (forms.letterhead). Es gilt nur überall.
-- Wer alle Formularrechte hat (forms.admin, ohne Abteilung), bekommt es: Rollen und Einzelrechte, Erlaubnisse und
-- Verbote gleich. Wiederholbar: nur Zeilen, die es noch nicht gibt.

INSERT INTO permissions (key, label, category) VALUES
    ('forms.letterhead', 'Firmenkopf gestalten', 'Formulare')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, pn.id, NULL
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id AND po.key = 'forms.admin'
  JOIN permissions pn ON pn.key = 'forms.letterhead'
 WHERE rp.department_id IS NULL
   AND NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = rp.role_id AND x.permission_id = pn.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, pn.id, up.granted, NULL
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id AND po.key = 'forms.admin'
  JOIN permissions pn ON pn.key = 'forms.letterhead'
 WHERE up.department_id IS NULL
   AND NOT EXISTS (SELECT 1 FROM user_permissions x
                    WHERE x.user_id = up.user_id AND x.permission_id = pn.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;
