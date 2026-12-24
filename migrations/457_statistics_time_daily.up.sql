-- Statistik-Sicht für „PDH Übersicht“: gebuchte Stunden je Tag, Art, Tätigkeit und Kostenstelle – ohne Person
-- und ohne Anlage. Kostenstelle nach derselben Regel wie das PDH (timeCostCenterSQL).
CREATE OR REPLACE VIEW stat.time_daily WITH (security_barrier = true) AS
SELECT date_trunc('day', te.started_at) AS day,
       CASE te.ref_type::text WHEN 'fault' THEN 'Störung' WHEN 'ticket' THEN 'Ticket' WHEN 'maintenance' THEN 'Wartung'
            WHEN 'task' THEN 'Aufgabe' WHEN 'project' THEN 'Projekt' ELSE 'Sonstiges' END AS kind,
       NULLIF(TRIM(a.number || ' ' || a.name), '') AS activity_name,
       COALESCE(c.number || ' ' || c.name, 'ohne Kostenstelle') AS cost_center_name,
       (sum(COALESCE(te.duration_min, 0)) / 60.0)::float8 AS hours
  FROM time_entries te
  LEFT JOIN cost_activities a ON a.id = te.activity_id
  LEFT JOIN cost_centers c ON c.id = COALESCE(te.cost_center_id, (SELECT ca.cost_center_id FROM cost_activities ca WHERE ca.id = te.activity_id), ((WITH RECURSIVE e(id, cc, d) AS ( SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL UNION ALL SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id WHERE c.cost_center_id IS NULL AND e.d < 50) SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e) ->> (te.infrastructure_id)::text)::uuid, CASE te.ref_type::text WHEN 'ticket' THEN (SELECT x.cost_center_id FROM tickets x WHERE x.id = te.ref_id) WHEN 'fault' THEN (SELECT x.cost_center_id FROM faults x WHERE x.id = te.ref_id) WHEN 'maintenance' THEN (SELECT x.cost_center_id FROM maintenance_tasks x WHERE x.id = te.ref_id) WHEN 'project' THEN (SELECT x.cost_center_id FROM projects x WHERE x.id = te.ref_id) END, ((WITH RECURSIVE e(id, cc, d) AS ( SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL UNION ALL SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id WHERE c.cost_center_id IS NULL AND e.d < 50) SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e) ->> (CASE te.ref_type::text WHEN 'ticket' THEN (SELECT x.infrastructure_id FROM tickets x WHERE x.id = te.ref_id) WHEN 'fault' THEN (SELECT x.infrastructure_id FROM faults x WHERE x.id = te.ref_id) WHEN 'task' THEN (SELECT x.infrastructure_id FROM tasks x WHERE x.id = te.ref_id) WHEN 'maintenance' THEN (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = te.ref_id) WHEN 'plant' THEN te.ref_id END)::text)::uuid)
 WHERE NOT COALESCE(te.pending, false)
 GROUP BY 1, 2, 3, 4;
