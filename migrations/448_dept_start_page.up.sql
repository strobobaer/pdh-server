-- Startseite und Rücksprung nach Leerlauf je Abteilung (0.82.363) und das Recht, beides selbst zu wählen.
--
-- start_page:  Seite nach der Anmeldung. 'default' = wie bisher (Oberabteilung, sonst Startseite), 'dashboard', 'leitstand'.
-- idle_target: Rücksprung nach Leerlauf. 'default' = wie bisher (Oberabteilung, sonst automatische Abmeldung),
--              'off' = kein Rücksprung (auch nicht von der Oberabteilung geerbt), 'dashboard', 'leitstand'.
-- Ohne Einstellung ändert sich nichts.

ALTER TABLE departments
    ADD COLUMN IF NOT EXISTS start_page  text NOT NULL DEFAULT 'default',
    ADD COLUMN IF NOT EXISTS idle_target text NOT NULL DEFAULT 'default';

ALTER TABLE departments DROP CONSTRAINT IF EXISTS departments_start_page_chk;
ALTER TABLE departments ADD CONSTRAINT departments_start_page_chk
    CHECK (start_page IN ('default', 'dashboard', 'leitstand'));

ALTER TABLE departments DROP CONSTRAINT IF EXISTS departments_idle_target_chk;
ALTER TABLE departments ADD CONSTRAINT departments_idle_target_chk
    CHECK (idle_target IN ('default', 'off', 'dashboard', 'leitstand'));

-- Eigene Wahl der Person (Mein Konto): nur mit diesem Recht. Die Startseiten-Wahl „Leitstand“ konnte bisher jede Person
-- treffen – deshalb bekommen alle bestehenden Rollen das Recht, niemand wird ausgesperrt.
INSERT INTO permissions (key, label, category) VALUES
    ('profile.start_choice', 'Startseite und Rücksprung nach Leerlauf selbst wählen (Mein Konto)', 'Leitstand & Dashboards')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE p.key = 'profile.start_choice'
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;
