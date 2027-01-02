-- 792_app_desktop.up.sql
--
-- Recht „App: zum PDH-Server wechseln“ (internal/web/app_view.go). Unter der Adresse der Web-App (PDH_APP_URL) öffnet das
-- volle PDH nur, wer es hat; ohne das Recht bleibt man dort in der App. Die öffentliche Adresse ist davon nicht betroffen,
-- deshalb bekommt es beim Update nur die Rolle Administrator. Alle weiteren Haken setzt der Betrieb selbst.
INSERT INTO permissions (key, label, category) VALUES
    ('app.desktop', 'App: zum PDH-Server wechseln', 'App')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key = 'app.desktop'
ON CONFLICT DO NOTHING;
