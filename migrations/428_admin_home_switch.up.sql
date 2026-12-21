-- 428_admin_home_switch.up.sql
-- Abteilungsgrenze der Administratoren: Schalter in der Oberfläche (Verwaltung -> Security, Karte „Abteilungsgrenze“).
--
-- 1. Neues Recht „Abteilungsgrenze der Administratoren umschalten“ (system.admin_home_switch). Es gilt nur überall
--    (department_id NULL). Wer bisher Rollen verwalten darf (system.manage_roles, überall), bekommt es mit – niemand
--    verliert etwas, und wer die Rechte vergibt, kann auch diese Grenze verwalten. Einzelrechte je Benutzer genauso
--    (auch ausdrückliche Verweigerungen).
-- 2. Ersteinstellung des Schalters rights.admin_home ist künftig „aus“ (fehlt die Zeile, gilt „off“). Bestehende
--    Installationen behalten ihren bisherigen Stand: Wo die Zeile fehlt und schon echte Benutzer (keine Bots, keine
--    Systembenutzer) existieren, wird sie mit dem bisherigen Wert „report“ (nur melden) angelegt. Auf einer neuen
--    Installation (noch keine echten Benutzer) bleibt sie leer.

INSERT INTO permissions (key, label, category) VALUES
    ('system.admin_home_switch', 'Abteilungsgrenze der Administratoren umschalten', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, p.id, NULL::uuid FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_roles'
  CROSS JOIN permissions p WHERE p.key = 'system.admin_home_switch' AND rp.department_id IS NULL
ON CONFLICT (role_id, permission_id) DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, up.granted, NULL::uuid FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.manage_roles'
  CROSS JOIN permissions p WHERE p.key = 'system.admin_home_switch' AND up.department_id IS NULL
ON CONFLICT (user_id, permission_id) DO NOTHING;

INSERT INTO app_settings (key, value, updated_at)
SELECT 'rights.admin_home', 'report', NOW()
 WHERE EXISTS (SELECT 1 FROM users WHERE NOT COALESCE(is_bot, false) AND NOT COALESCE(is_system_user, false))
ON CONFLICT (key) DO NOTHING;