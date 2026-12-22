-- 440_pgadmin_sso.up.sql
-- pgAdmin-Anmeldung über das PDH (Webserver-Authentifizierung ohne zweite Anmeldung): Schalter in den Server-Einstellungen
-- (Reiter „Cloudflare-Tunnel“, Karte „pgAdmin-Anmeldung über das PDH“, Vorgabe aus).
--
-- Neues Recht „pgAdmin-Anmeldung über das PDH ein- und ausschalten“ (system.pgadmin_sso). Es gilt nur überall
-- (department_id NULL), weil der Schalter für den ganzen Server wirkt und eine Verwaltungsoberfläche für die Datenbank
-- öffnet. Wer die Server-Einstellungen bearbeiten darf (system.server_config, überall), bekommt es mit – niemand verliert
-- etwas, und wer dort schon Schutzschalter bedient, kann auch diesen bedienen. Einzelrechte je Benutzer genauso (auch
-- ausdrückliche Verweigerungen). Wiederholbar: nur Zeilen, die es noch nicht gibt. Der Schalter selbst steht in
-- app_settings (Schlüssel pgadmin.sso_login) und braucht keine Zeile: fehlt sie, gilt „aus“.

INSERT INTO permissions (key, label, category) VALUES
    ('system.pgadmin_sso', 'pgAdmin-Anmeldung über das PDH ein- und ausschalten', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.server_config'
  CROSS JOIN permissions p WHERE p.key = 'system.pgadmin_sso' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, up.granted, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.server_config'
  CROSS JOIN permissions p WHERE p.key = 'system.pgadmin_sso' AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;
