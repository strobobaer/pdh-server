-- Rechte der Protokollierung (Abteilungsebene wie alle Rechte über role_permissions.department_id).
INSERT INTO permissions (key, label, category) VALUES
    ('protocols.view',    'Protokolle ansehen und drucken',                    'Protokollierung'),
    ('protocols.create',  'Protokolle erstellen und neu erzeugen',             'Protokollierung'),
    ('protocols.release', 'Protokolle freigeben',                              'Protokollierung'),
    ('protocols.send',    'Protokolle versenden',                              'Protokollierung'),
    ('protocols.admin',   'Protokollierung verwalten (löschen, Automatik, Zeitplan, Trigger)', 'Protokollierung')
ON CONFLICT (key) DO NOTHING;

-- Ansehen und erstellen: wer Wartung bearbeiten darf, mit derselben Abteilungsebene.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
FROM role_permissions rp
JOIN permissions old ON old.id = rp.permission_id AND old.key = 'maintenance.edit'
JOIN roles r ON r.id = rp.role_id AND r.key <> 'bildschirmschoner'
CROSS JOIN permissions p
WHERE p.key IN ('protocols.view', 'protocols.create')
ON CONFLICT DO NOTHING;

-- Freigeben: Admin, Manager, Anlagenverantwortliche/r und eine Rolle „Meister“, falls es sie gibt.
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE (r.key IN ('admin', 'manager', 'asset_manager', 'meister') OR lower(r.label) = 'meister')
  AND p.key IN ('protocols.view', 'protocols.release')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key IN ('admin', 'manager') AND p.key IN ('protocols.view', 'protocols.create', 'protocols.send')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key = 'admin' AND p.key = 'protocols.admin'
ON CONFLICT DO NOTHING;
