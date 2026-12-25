-- 469_statistics_planned_records.up.sql
-- Grafana zählt Störungen, Tickets und Aufgaben mit dem Kennzeichen „geplant in produktionsfreier Zeit“ (463)
-- wie das PDH getrennt. Wieder eigene Sichten: stat.faults, stat.tickets, stat.tasks und die *_production-Sichten
-- dürfen keine Spalte dazubekommen, sonst scheitert das erneute Anwenden von 453/458/461 nach einer
-- Wiederherstellung. Spalten wie dort, dazu planned; Sichtgrenze wie in 458. Wiederholbar: nur CREATE OR REPLACE.

CREATE OR REPLACE VIEW stat.faults_planned WITH (security_barrier = true) AS
SELECT f.created_at, f.resolved_at, f.due_date,
       f.severity::text AS severity, f.status::text AS status,
       (f.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(f.plant_stopped, false) AS plant_stopped,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name,
       (extract(epoch FROM (e.ended_at - f.detected_at)) / 60.0)::float8 AS duration_min,
       CASE WHEN EXISTS (SELECT 1 FROM production_calendar_state s
                          WHERE s.covered_from <= f.detected_at AND s.covered_to >= e.ended_at)
            THEN COALESCE((SELECT sum(extract(epoch FROM (LEAST(c.ended_at, e.ended_at) - GREATEST(c.started_at, f.detected_at)))) / 60.0
                             FROM production_calendar c
                            WHERE c.calendar_id = COALESCE(pc.calendar_id, '00000000-0000-0000-0000-000000000000'::uuid)
                              AND c.started_at > f.detected_at - interval '1 day'
                              AND c.started_at < e.ended_at
                              AND c.ended_at > f.detected_at), 0)::float8
       END AS production_min,
       f.planned_offhours AS planned
  FROM faults f
  CROSS JOIN LATERAL (SELECT COALESCE(f.resolved_at, CASE WHEN f.archived_at IS NULL
          AND f.status::text NOT IN ('resolved', 'closed', 'done', 'skipped') THEN now() END) AS done_at) v
  CROSS JOIN LATERAL (SELECT CASE WHEN v.done_at > f.detected_at THEN v.done_at END AS ended_at) e
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = f.infrastructure_id
  LEFT JOIN production_calendar_plant pc ON pc.infrastructure_id = f.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.tickets_planned WITH (security_barrier = true) AS
SELECT t.created_at, t.resolved_at, t.due_date,
       t.priority::text AS priority, t.status::text AS status,
       (t.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name,
       (extract(epoch FROM (e.ended_at - t.created_at)) / 60.0)::float8 AS duration_min,
       CASE WHEN EXISTS (SELECT 1 FROM production_calendar_state s
                          WHERE s.covered_from <= t.created_at AND s.covered_to >= e.ended_at)
            THEN COALESCE((SELECT sum(extract(epoch FROM (LEAST(c.ended_at, e.ended_at) - GREATEST(c.started_at, t.created_at)))) / 60.0
                             FROM production_calendar c
                            WHERE c.calendar_id = COALESCE(pc.calendar_id, '00000000-0000-0000-0000-000000000000'::uuid)
                              AND c.started_at > t.created_at - interval '1 day'
                              AND c.started_at < e.ended_at
                              AND c.ended_at > t.created_at), 0)::float8
       END AS production_min,
       t.planned_offhours AS planned
  FROM tickets t
  CROSS JOIN LATERAL (SELECT COALESCE(t.resolved_at, CASE WHEN t.archived_at IS NULL
          AND t.status::text NOT IN ('resolved', 'closed', 'done', 'skipped') THEN now() END) AS done_at) v
  CROSS JOIN LATERAL (SELECT CASE WHEN v.done_at > t.created_at THEN v.done_at END AS ended_at) e
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
  LEFT JOIN production_calendar_plant pc ON pc.infrastructure_id = t.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.tasks_planned WITH (security_barrier = true) AS
SELECT t.created_at, t.resolved_at, t.due_date::timestamptz AS due_date,
       t.priority::text AS priority, t.status::text AS status,
       (t.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name,
       t.planned_offhours AS planned
  FROM tasks t
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));
