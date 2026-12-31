-- Werkzeugauswertung (0.82.527): eigenes Recht für die Arbeitszeit in Euro. Aus Euro und Minuten ließe sich der Stundensatz
-- ausrechnen; Geld für Arbeitszeit sieht sonst nur, wer das Projektbudget sieht. Das Recht bekommt deshalb, wer
-- projects.budget_view heute wirksam hat: ausdrücklich oder als Bereichsadministrator der Projekte (projects.admin schließt es
-- ein, scope.go). Rollen und Einzelrechte, in derselben Abteilung; ein Einzelverbot bleibt ein Verbot, eine Einschränkung
-- bleibt eine. Je Rolle und je Person gibt es nur eine Zeile: „überall“ geht vor, sonst gilt die Abteilung von projects.budget_view.
-- Vergeben wird nur beim ersten Anlegen: Ein erneuter Lauf gibt Entzogenes nicht zurück.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM permissions WHERE key = 'tooling.cost_view') THEN
        RETURN;
    END IF;

    INSERT INTO permissions (key, label, category) VALUES
        ('tooling.cost_view', 'Werkzeuge: Arbeitszeit in Euro und Kosten je Einheit sehen', 'Werkzeuge');

    CREATE TEMP TABLE tooling_690_role ON COMMIT DROP AS
    SELECT rp.role_id,
           bool_or(p.key = 'projects.budget_view') AS has_view,
           (array_agg(rp.department_id) FILTER (WHERE p.key = 'projects.budget_view'))[1] AS view_dept,
           bool_or(p.key = 'projects.admin') AS has_admin,
           (array_agg(rp.department_id) FILTER (WHERE p.key = 'projects.admin'))[1] AS admin_dept
      FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
     WHERE p.key IN ('projects.budget_view', 'projects.admin')
     GROUP BY rp.role_id;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT t.role_id, n.id,
           CASE WHEN NOT t.has_view THEN t.admin_dept
                WHEN t.has_admin AND t.admin_dept IS NULL THEN NULL
                ELSE t.view_dept END
      FROM tooling_690_role t JOIN permissions n ON n.key = 'tooling.cost_view'
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    -- Personen mit eigenem Eintrag zu projects.budget_view oder projects.admin. Ein eigener Eintrag gilt vor dem der Rolle, je Recht
    -- für sich; ein Verbot von projects.budget_view geht allem vor (scope.go). Daraus ergibt sich, wo die Person das Budget heute
    -- sieht. Weicht das von dem ab, was sie mit tooling.cost_view über ihre Rolle bekäme, erhält sie eine eigene Zeile – auch ein
    -- Verbot oder eine engere Abteilung. Niemand sieht so mehr als vorher.
    CREATE TEMP TABLE tooling_690_user ON COMMIT DROP AS
    SELECT u.id AS user_id, v.user_id IS NOT NULL AS own_view,
           COALESCE(v.granted, t.has_view, false) AS has_view,
           CASE WHEN v.user_id IS NOT NULL THEN v.department_id ELSE t.view_dept END AS view_dept,
           COALESCE(a.granted, t.has_admin, false) AND COALESCE(v.granted, true) AS has_admin,
           CASE WHEN a.user_id IS NOT NULL THEN a.department_id ELSE t.admin_dept END AS admin_dept,
           rp.role_id IS NOT NULL AS role_has, rp.department_id AS role_dept
      FROM users u
      LEFT JOIN user_permissions v ON v.user_id = u.id AND v.permission_id = (SELECT id FROM permissions WHERE key = 'projects.budget_view')
      LEFT JOIN user_permissions a ON a.user_id = u.id AND a.permission_id = (SELECT id FROM permissions WHERE key = 'projects.admin')
      LEFT JOIN roles r ON r.key = u.role::text
      LEFT JOIN tooling_690_role t ON t.role_id = r.id
      LEFT JOIN role_permissions rp ON rp.role_id = r.id AND rp.permission_id = (SELECT id FROM permissions WHERE key = 'tooling.cost_view')
     WHERE v.user_id IS NOT NULL OR a.user_id IS NOT NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT x.user_id, n.id, x.granted, x.dept
      FROM (SELECT user_id, own_view, role_has, role_dept, has_view OR has_admin AS granted,
                   CASE WHEN NOT has_view THEN CASE WHEN has_admin THEN admin_dept END
                        WHEN has_admin AND admin_dept IS NULL THEN NULL
                        ELSE view_dept END AS dept
              FROM tooling_690_user) x
      JOIN permissions n ON n.key = 'tooling.cost_view'
     WHERE x.own_view OR x.granted <> x.role_has OR (x.granted AND x.dept IS DISTINCT FROM x.role_dept)
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;
