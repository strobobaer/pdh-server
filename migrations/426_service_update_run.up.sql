-- 426_service_update_run.up.sql
-- Recht „Zusatzdienste aktualisieren“: das PDH aktualisiert Grafana, code-server, n8n und pgAdmin selbst (Knopf
-- „Jetzt aktualisieren“ und Haken „beim PDH-Update mit aktualisieren“ auf der Karte „Zusatzdienste und Updates“ in den
-- Server-Einstellungen). Das Recht schließt das Sehen der Updates ein (Hierarchie: system.service_update_run →
-- system.service_update) und gilt nur überall (department_id NULL), weil der Update-Agent in den ganzen Server eingreift.
-- Wer bisher das Betriebssystem aktualisieren darf (system.os_update, ebenfalls ein Eingriff in den ganzen Server),
-- darf auch die Zusatzdienste aktualisieren – niemand verliert etwas. Das Sehen-Recht (system.service_update) bekommen sie
-- gleich mit, damit „schließt das Sehen ein“ nicht davon abhängt, ob die Rechte-Hierarchie schon scharf ist.

INSERT INTO permissions (key, label, category) VALUES
    ('system.service_update_run', 'Zusatzdienste aktualisieren (Grafana, code-server, n8n, pgAdmin)', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.os_update'
  CROSS JOIN permissions p WHERE p.key = 'system.service_update_run' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.os_update'
  CROSS JOIN permissions p WHERE p.key = 'system.service_update' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Einzelrechte je Benutzer genauso (überall geltende) – auch ausdrückliche Verweigerungen (granted = false).
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, up.granted, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.os_update'
  CROSS JOIN permissions p WHERE p.key = 'system.service_update_run' AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, true, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.os_update'
  CROSS JOIN permissions p WHERE p.key = 'system.service_update' AND up.department_id IS NULL AND up.granted
ON CONFLICT (user_id, permission_id) DO NOTHING;
