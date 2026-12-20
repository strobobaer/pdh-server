-- 427_branding_sounds.up.sql
-- Recht „Klänge hochladen“ (Verwaltung → Gestaltung, Karte „Klänge“): eigene Klangdateien für den Willkommensklang und
-- den Störungsklang hochladen und wieder entfernen. Die Klänge gelten für die ganze Firma, darum nur überall
-- (department_id NULL). Wer die Gestaltung ändern darf (system.ui_defaults), darf auch die Klänge ändern – niemand
-- verliert oder gewinnt etwas Unerwartetes; die eigene Wahl je Benutzer (Mein Konto) braucht kein Recht.

INSERT INTO permissions (key, label, category) VALUES
    ('branding.sounds', 'Klänge hochladen (Willkommens- und Störungsklang)', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.ui_defaults'
  CROSS JOIN permissions p WHERE p.key = 'branding.sounds' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Einzelrechte je Benutzer genauso (überall geltende) – auch ausdrückliche Verweigerungen (granted = false).
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, up.granted, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.ui_defaults'
  CROSS JOIN permissions p WHERE p.key = 'branding.sounds' AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;
