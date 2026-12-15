-- 271_service_update.up.sql
-- Recht „Updates der Zusatzdienste sehen“: neue Versionen von Grafana, code-server, n8n, pgAdmin, Ollama und weitere
-- Dienste auf diesem Server melden und die fertigen Befehle zum Aktualisieren sehen (Server-Einstellungen → Karte
-- „Zusatzdienste und Updates“). Das PDH führt kein Update selbst aus. Die Karte zeigt den ganzen Server, deshalb
-- gilt das Recht nur überall (department_id NULL).
-- Wer bisher Cloudflare verwalten darf (das Programm cloudflared aktualisiert sich ebenso), darf auch die
-- Updates der Zusatzdienste sehen – niemand verliert etwas. Nur überall geltende Rechte werden übernommen.

INSERT INTO permissions (key, label, category) VALUES
    ('system.service_update', 'Updates der Zusatzdienste sehen (Grafana, code-server, n8n, Ollama …)', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.cloudflare'
  CROSS JOIN permissions p WHERE p.key = 'system.service_update' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Einzelrechte je Benutzer genauso (überall geltende) – auch ausdrückliche Verweigerungen (granted = false).
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, up.granted, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.cloudflare'
  CROSS JOIN permissions p WHERE p.key = 'system.service_update' AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;
