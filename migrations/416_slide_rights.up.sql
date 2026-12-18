-- Dokumenten-Designer D6: Das Recht „Infobildschirm bearbeiten“ (terminal.slides.edit) wird durch das eigene
-- Recht „Folien gestalten“ (forms.slides, Kategorie Formulare) abgelöst. Es wird 1:1 übernommen: jede Rolle und
-- jedes Einzelrecht mit dem alten Recht bekommt forms.slides mit derselben Abteilungsebene, Erlaubnisse und
-- Verbote gleich. Andere Rechte (auch forms.create) bleiben unberührt, niemand bekommt mehr als vorher.
-- Die alte Zeile bleibt stehen (Rückfall beim Zurückspielen der Programmversion); das Programm prüft sie nicht mehr.
-- Wiederholbar: nur Zeilen, die es noch nicht gibt.

INSERT INTO permissions (key, label, category) VALUES
    ('forms.slides', 'Folien des Infobildschirms gestalten', 'Formulare')
ON CONFLICT (key) DO NOTHING;

-- Rollen: jede Zeile des alten Rechts (je Abteilungsebene) wird übernommen.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id AND po.key = 'terminal.slides.edit'
  JOIN permissions pn ON pn.key = 'forms.slides'
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = rp.role_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM rp.department_id)
ON CONFLICT DO NOTHING;

-- Einzelrechte: Erlaubnis und Verbot mit derselben Abteilungsebene.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, pn.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id AND po.key = 'terminal.slides.edit'
  JOIN permissions pn ON pn.key = 'forms.slides'
 WHERE NOT EXISTS (SELECT 1 FROM user_permissions x
                    WHERE x.user_id = up.user_id AND x.permission_id = pn.id
                      AND x.department_id IS NOT DISTINCT FROM up.department_id)
ON CONFLICT DO NOTHING;
