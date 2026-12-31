-- Werkzeugauswertung (0.82.527): eigenes Recht für die Arbeitszeit in Euro. Aus Euro und Minuten ließe sich der Stundensatz
-- ausrechnen; Geld für Arbeitszeit sieht sonst nur, wer das Projektbudget sieht. Das Recht bekommt deshalb, wer
-- projects.budget_view heute wirksam hat: ausdrücklich oder als Bereichsadministrator der Projekte (projects.admin schließt es
-- ein, scope.go). Rollen und Einzelrechte, in derselben Abteilung; ein Einzelverbot bleibt ein Verbot. Je Rolle und je Person gibt
-- es nur eine Zeile: „überall“ geht vor, sonst gilt die Abteilung von projects.budget_view.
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

    -- Person mit eigenem Eintrag zu projects.budget_view (gilt vor der Rolle). Eine Erlaubnis wird mit projects.admin – dem
    -- eigenen Eintrag, sonst dem der Rolle – zu „überall“.
    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT v.user_id, n.id, v.granted,
           CASE WHEN NOT v.granted THEN v.department_id
                WHEN a.user_id IS NOT NULL AND a.granted AND a.department_id IS NULL THEN NULL
                WHEN a.user_id IS NULL AND t.has_admin AND t.admin_dept IS NULL THEN NULL
                ELSE v.department_id END
      FROM user_permissions v
      JOIN permissions pv ON pv.id = v.permission_id AND pv.key = 'projects.budget_view'
      JOIN permissions pa ON pa.key = 'projects.admin'
      JOIN permissions n ON n.key = 'tooling.cost_view'
      JOIN users u ON u.id = v.user_id
      LEFT JOIN user_permissions a ON a.user_id = v.user_id AND a.permission_id = pa.id
      LEFT JOIN roles r ON r.key = u.role::text
      LEFT JOIN tooling_690_role t ON t.role_id = r.id
    ON CONFLICT (user_id, permission_id) DO NOTHING;

    -- Person nur mit eigenem Eintrag zu projects.admin: Hat die Rolle projects.budget_view selbst, genügt die Rolle, außer die
    -- Person hat es überall. Sonst zählt der eigene Eintrag, auch als Verbot.
    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT a.user_id, n.id, a.granted, a.department_id
      FROM user_permissions a
      JOIN permissions pa ON pa.id = a.permission_id AND pa.key = 'projects.admin'
      JOIN permissions n ON n.key = 'tooling.cost_view'
      JOIN users u ON u.id = a.user_id
      LEFT JOIN roles r ON r.key = u.role::text
      LEFT JOIN tooling_690_role t ON t.role_id = r.id
     WHERE NOT EXISTS (SELECT 1 FROM user_permissions v JOIN permissions pv ON pv.id = v.permission_id AND pv.key = 'projects.budget_view'
                        WHERE v.user_id = a.user_id)
       AND (NOT COALESCE(t.has_view, false) OR (a.granted AND a.department_id IS NULL))
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;
