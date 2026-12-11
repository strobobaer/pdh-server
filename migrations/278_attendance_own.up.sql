-- 278: Eigene Anwesenheitszeiten korrigieren (laufender Monat). Alle Rollen außer Terminal
-- und Bildschirmschoner (Systemrollen ohne Person) bekommen das Recht; Vorgesetzte und
-- attendance.edit gelten unabhängig davon.
INSERT INTO permissions (key, label, category) VALUES
    ('attendance.correct_own', 'Eigene Anwesenheitszeiten im laufenden Monat korrigieren', 'Personal')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'attendance.correct_own' AND r.key NOT IN ('terminal', 'bildschirmschoner')
ON CONFLICT DO NOTHING;