-- Grafana: Dashboards und Datenquellen im Bearbeiten-Modus ändern (Editor) nur mit statistics.edit.
-- Vorgabe: Administrator, Bereichsadministratoren (Rolle mit einem <bereich>.admin überall) und
-- Instandhaltungsleiter. Alle anderen sehen die Dashboards nur an.
INSERT INTO permissions (key, label, category) VALUES
    ('statistics.edit', 'Statistik: Dashboards in Grafana bearbeiten', 'Daten')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE p.key IN ('statistics.view', 'statistics.edit')
   AND (r.key = 'admin'
        OR r.label ILIKE '%instandhaltungsleit%'
        OR EXISTS (SELECT 1 FROM role_permissions a JOIN permissions ap ON ap.id = a.permission_id
                    WHERE a.role_id = r.id AND a.department_id IS NULL AND ap.key LIKE '%.admin'))
   AND NOT EXISTS (SELECT 1 FROM role_permissions x
                    WHERE x.role_id = r.id AND x.permission_id = p.id AND x.department_id IS NULL);
