-- 265_fieldsets_options.up.sql
-- Recht „Auswahlwerte ergänzen“: das „+“ neben Auswahlfeldern aus Feldsätzen legt einen neuen
-- Wert an. Auswahlwerte gelten für alle, deshalb ohne Abteilungsebene (department_id NULL).
-- Wer bisher Feldsätze überall verwalten durfte, darf auch Werte ergänzen – niemand verliert
-- etwas. Wer Feldsätze nur in einer Abteilung verwalten darf, bekommt das Recht nicht: es würde
-- sonst für alle Abteilungen gelten.

INSERT INTO permissions (key, label, category) VALUES
    ('fieldsets.options', 'Auswahlwerte in Auswahlfeldern ergänzen', 'Stammdaten')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'fieldsets.manage'
  CROSS JOIN permissions p WHERE p.key = 'fieldsets.options' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Einzelrechte je Benutzer genauso (nur ausdrücklich erteilte, überall geltende).
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, TRUE, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'fieldsets.manage'
  CROSS JOIN permissions p WHERE p.key = 'fieldsets.options' AND up.granted AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;