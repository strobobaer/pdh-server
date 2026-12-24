-- Statistik nur für die eigene Abteilung (Entwurf 2026-12-24): Je Abteilung eine Leserolle pdh_stat_d<Kennzeichen>
-- (internal/core/grafanadb/dept.go). Die Sichten filtern nach dem angemeldeten Datenbankbenutzer – ein Betrachter kann
-- das auch mit eigenem SQL nicht umgehen. Alle anderen Rollen (pdh_stat) sehen wie bisher alles. Ohne Abteilung
-- (Anlage ohne Abteilung, keine Anlage) sieht eine Abteilungsrolle nichts; Zeiten zählen zur Abteilung der Person.
-- Wiederholbar: nur CREATE OR REPLACE.

CREATE OR REPLACE VIEW stat_base.my_departments WITH (security_barrier = true) AS
WITH RECURSIVE t(id, depth) AS (
    SELECT d.id, 0 FROM departments d WHERE 'pdh_stat_d' || left(md5(d.id::text), 20) = current_user::text
    UNION ALL
    SELECT c.id, t.depth + 1 FROM departments c JOIN t ON c.parent_id = t.id WHERE t.depth < 30
)
SELECT id FROM t;

CREATE OR REPLACE VIEW stat.assets WITH (security_barrier = true) AS
SELECT asset_name, asset_type, department_name FROM stat_base.asset_dim WHERE NOT excluded AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.faults WITH (security_barrier = true) AS
SELECT f.created_at, f.resolved_at, f.due_date,
       f.severity::text AS severity, f.status::text AS status,
       (f.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(f.plant_stopped, false) AS plant_stopped,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM faults f
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = f.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.tickets WITH (security_barrier = true) AS
SELECT t.created_at, t.resolved_at, t.due_date,
       t.priority::text AS priority, t.status::text AS status,
       (t.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM tickets t
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.tasks WITH (security_barrier = true) AS
SELECT t.created_at, t.resolved_at, t.due_date::timestamptz AS due_date,
       t.priority::text AS priority, t.status::text AS status,
       (t.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM tasks t
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.maintenance WITH (security_barrier = true) AS
SELECT m.created_at, m.completed_at AS resolved_at, m.due_date,
       m.type::text AS kind, m.priority::text AS priority, m.status::text AS status,
       (m.status::text IN ('open', 'in_progress', 'pending')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM maintenance_tasks m
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = m.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.downtimes WITH (security_barrier = true) AS
SELECT d.started_at, d.ended_at,
       (d.ended_at IS NULL) AS is_running,
       (extract(epoch FROM (COALESCE(d.ended_at, now()) - d.started_at)) / 60.0)::float8 AS duration_min,
       COALESCE(NULLIF(d.reason_name, ''), r.name, 'ohne Grund')::text AS reason_name,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM downtimes d
  LEFT JOIN downtime_reasons r ON r.id = d.reason_id
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = d.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.energy_hourly WITH (security_barrier = true) AS
SELECT date_trunc('hour', v.ts) AS hour,
       m.name::text AS meter_name, m.kind AS meter_kind, m.unit::text AS unit,
       a.asset_name, a.department_name,
       sum(v.value)::float8 AS total,
       avg(v.value)::float8 AS average
  FROM energy_values v
  JOIN energy_meters m ON m.id = v.meter_id AND m.active
  JOIN stat_base.asset_dim a ON a.asset_id = m.infrastructure_id AND NOT a.excluded
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)))
 GROUP BY 1, m.name, m.kind, m.unit, a.asset_name, a.department_name;

CREATE OR REPLACE VIEW stat.time_weekly WITH (security_barrier = true) AS
SELECT date_trunc('week', te.started_at) AS week,
       CASE te.ref_type::text WHEN 'fault' THEN 'Störung' WHEN 'ticket' THEN 'Ticket' WHEN 'maintenance' THEN 'Wartung'
            WHEN 'task' THEN 'Aufgabe' WHEN 'project' THEN 'Projekt' ELSE 'Sonstiges' END AS kind,
       (sum(COALESCE(te.duration_min, 0)) / 60.0)::float8 AS hours,
       count(*) AS entries
  FROM time_entries te
  LEFT JOIN users u ON u.id = te.user_id
 WHERE NOT COALESCE(te.pending, false) AND te.ended_at IS NOT NULL
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR u.department_id IN (SELECT id FROM stat_base.my_departments))
 GROUP BY 1, 2;

CREATE OR REPLACE VIEW stat.time_daily WITH (security_barrier = true) AS
SELECT date_trunc('day', te.started_at) AS day,
       CASE te.ref_type::text WHEN 'fault' THEN 'Störung' WHEN 'ticket' THEN 'Ticket' WHEN 'maintenance' THEN 'Wartung'
            WHEN 'task' THEN 'Aufgabe' WHEN 'project' THEN 'Projekt' ELSE 'Sonstiges' END AS kind,
       NULLIF(TRIM(a.number || ' ' || a.name), '') AS activity_name,
       COALESCE(c.number || ' ' || c.name, 'ohne Kostenstelle') AS cost_center_name,
       (sum(COALESCE(te.duration_min, 0)) / 60.0)::float8 AS hours
  FROM time_entries te
  LEFT JOIN users u ON u.id = te.user_id
  LEFT JOIN cost_activities a ON a.id = te.activity_id
  LEFT JOIN cost_centers c ON c.id = COALESCE(te.cost_center_id, (SELECT ca.cost_center_id FROM cost_activities ca WHERE ca.id = te.activity_id), ((WITH RECURSIVE e(id, cc, d) AS ( SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL UNION ALL SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id WHERE c.cost_center_id IS NULL AND e.d < 50) SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e) ->> (te.infrastructure_id)::text)::uuid, CASE te.ref_type::text WHEN 'ticket' THEN (SELECT x.cost_center_id FROM tickets x WHERE x.id = te.ref_id) WHEN 'fault' THEN (SELECT x.cost_center_id FROM faults x WHERE x.id = te.ref_id) WHEN 'maintenance' THEN (SELECT x.cost_center_id FROM maintenance_tasks x WHERE x.id = te.ref_id) WHEN 'project' THEN (SELECT x.cost_center_id FROM projects x WHERE x.id = te.ref_id) END, ((WITH RECURSIVE e(id, cc, d) AS ( SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL UNION ALL SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id WHERE c.cost_center_id IS NULL AND e.d < 50) SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e) ->> (CASE te.ref_type::text WHEN 'ticket' THEN (SELECT x.infrastructure_id FROM tickets x WHERE x.id = te.ref_id) WHEN 'fault' THEN (SELECT x.infrastructure_id FROM faults x WHERE x.id = te.ref_id) WHEN 'task' THEN (SELECT x.infrastructure_id FROM tasks x WHERE x.id = te.ref_id) WHEN 'maintenance' THEN (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = te.ref_id) WHEN 'plant' THEN te.ref_id END)::text)::uuid)
 WHERE NOT COALESCE(te.pending, false)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR u.department_id IN (SELECT id FROM stat_base.my_departments))
 GROUP BY 1, 2, 3, 4;
