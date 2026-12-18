-- Dokumenten-Designer D6: Das Recht „Infobildschirm bearbeiten“ (terminal.slides.edit) wird durch die Rechte
-- „Formulare“ abgelöst (Entwurf 8.5): Folien sind Dokumente der Art „Folie“. Wer das alte Recht hatte
-- (Rolle oder Einzelrecht, mit derselben Abteilungsebene), hat forms.create. Die alte Zeile bleibt stehen
-- (Rückfall beim Zurückspielen der Programmversion); das Programm prüft sie nicht mehr.
-- Wiederholbar: ON CONFLICT DO NOTHING.

-- Rollen: je Rolle die weiteste Abteilungsebene (NULL = überall).
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (rp.role_id) rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id AND po.key = 'terminal.slides.edit'
  JOIN permissions pn ON pn.key = 'forms.create'
  JOIN roles r ON r.id = rp.role_id AND r.key <> 'bildschirmschoner'
 ORDER BY rp.role_id, rp.department_id NULLS FIRST
ON CONFLICT DO NOTHING;

-- Einzelrechte: Erlaubnis und Verbot mit derselben Abteilungsebene; bei gleichem Ziel gewinnt das Verbot.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (up.user_id) up.user_id, pn.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id AND po.key = 'terminal.slides.edit'
  JOIN permissions pn ON pn.key = 'forms.create'
 ORDER BY up.user_id, up.granted, up.department_id NULLS FIRST
ON CONFLICT DO NOTHING;
