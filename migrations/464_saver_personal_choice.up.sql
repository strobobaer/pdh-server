-- Bildschirmschoner: Die Firma gibt nur noch die Vorgabe; jede Person kann ihn im Benutzermenü für sich ein- oder
-- ausschalten (users.ui_areas, Schlüssel saver). Dafür das Recht profile.saver_choice für alle bestehenden Rollen.

INSERT INTO permissions (key, label, category) VALUES
    ('profile.saver_choice', 'Bildschirmschoner für sich selbst ein- oder ausschalten (Benutzermenü)', 'Leitstand & Dashboards')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE p.key = 'profile.saver_choice' AND r.key NOT IN ('bildschirmschoner', 'terminal')
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;

-- Die Vorgabe steht ab diesem Update einmalig auf „aus“. Nicht, wenn Windows-PCs mit dem Schoner gekoppelt sind:
-- Sie haben keine Person, die ihn einschalten könnte, und würden sonst keine Folien mehr zeigen.
UPDATE app_settings SET value = 'false'
 WHERE key = 'screensaver.on'
   AND NOT EXISTS (SELECT 1 FROM terminal_devices WHERE client_kind = 'schoner-pc' AND revoked_at IS NULL);
