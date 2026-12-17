-- Dokumenten-Designer D1a: Rechte „Formulare“ (forms.*) lösen die Rechte der Protokollierung
-- (protocols.*) ab. Wer ein altes Recht hatte (Rolle oder Einzelrecht, mit derselben
-- Abteilungsebene), hat das abgebildete neue Recht. Die alten Rechte bleiben als Zeilen stehen
-- (Rückfall bei Zurückspielen der Programmversion), das Programm prüft sie nicht mehr.
-- Wiederholbar: ON CONFLICT DO NOTHING.

INSERT INTO permissions (key, label, category) VALUES
    ('forms.view',    'Formulare lesen und verwenden', 'Formulare'),
    ('forms.create',  'Formulare erstellen',           'Formulare'),
    ('forms.print',   'Formulare drucken',             'Formulare'),
    ('forms.release', 'Formulare freigeben',           'Formulare'),
    ('forms.admin',   'Formular-Administrator (alle Rechte, löschen, Einstellungen)', 'Formulare')
ON CONFLICT (key) DO NOTHING;

-- Abbildung alt -> neu. prio: 1 = unmittelbare Entsprechung, 2 = nur Erlaubnis (protocols.send
-- meint intern „erstellen“, extern „freigeben“).
DROP TABLE IF EXISTS forms_map;
CREATE TEMP TABLE forms_map (old_key text, new_key text, prio int);
INSERT INTO forms_map VALUES
    ('protocols.view',    'forms.view',    1),
    ('protocols.create',  'forms.create',  1),
    ('protocols.release', 'forms.release', 1),
    ('protocols.admin',   'forms.admin',   1),
    ('protocols.send',    'forms.create',  2),
    ('protocols.send',    'forms.release', 2),
    ('protocols.view',    'forms.print',   1),
    ('protocols.create',  'forms.print',   2),
    ('protocols.release', 'forms.print',   2),
    ('protocols.admin',   'forms.print',   2),
    ('protocols.send',    'forms.print',   2);

-- Rolle admin: alle fünf überall.
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key = 'admin' AND p.key LIKE 'forms.%'
ON CONFLICT DO NOTHING;

-- Rollen: je Rolle und neuem Recht die weiteste Abteilungsebene (NULL = überall).
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (rp.role_id, pn.id) rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id
  JOIN forms_map m ON m.old_key = po.key
  JOIN permissions pn ON pn.key = m.new_key
  JOIN roles r ON r.id = rp.role_id AND r.key <> 'bildschirmschoner'
 ORDER BY rp.role_id, pn.id, rp.department_id NULLS FIRST
ON CONFLICT DO NOTHING;

-- Einzelrechte: Erlaubnis und Verbot mit derselben Abteilungsebene. Unmittelbare Entsprechung
-- geht vor; ein Verbot von protocols.send fällt weg (es meinte je nach Empfänger erstellen oder
-- freigeben), wer es hatte, kann künftig an interne Empfänger mit forms.create versenden.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (up.user_id, pn.id) up.user_id, pn.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id
  JOIN forms_map m ON m.old_key = po.key
  JOIN permissions pn ON pn.key = m.new_key
 WHERE up.granted OR m.prio = 1
 ORDER BY up.user_id, pn.id, m.prio, up.granted DESC, up.department_id NULLS FIRST
ON CONFLICT DO NOTHING;

DROP TABLE IF EXISTS forms_map;
