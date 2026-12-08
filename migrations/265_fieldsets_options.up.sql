-- 264_fieldsets_options.up.sql
-- Recht „Auswahlwerte ergänzen“: das „+“ neben Auswahlfeldern aus Feldsätzen legt einen neuen
-- Wert an. Auswahlwerte gelten für alle, deshalb ohne Abteilungsebene (department_id NULL).
-- Wer bisher Feldsätze verwalten durfte, darf auch Werte ergänzen – niemand verliert etwas.

INSERT INTO permissions (key, label, category) VALUES
    ('fieldsets.options', 'Auswahlwerte in Auswahlfeldern ergänzen', 'Stammdaten')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'fieldsets.manage'
  CROSS JOIN permissions p WHERE p.key = 'fieldsets.options'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL;
