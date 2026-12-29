-- IT-Assets samt Vorgängen löschen (Entwurf 2026-12-29-it-assets-loeschen-design.md, Abschnitt 4): Gebuchte Zeit bleibt. Damit
-- keine Auswertung sich ändert, hält die Buchung fest, was bisher live aus dem Vorgang kam. Geschrieben nur beim Löschen
-- (timecheck.MarkGone). Wiederholbar.

ALTER TABLE time_entries ADD COLUMN IF NOT EXISTS gone_label TEXT;
ALTER TABLE time_entries ADD COLUMN IF NOT EXISTS gone_infrastructure_id UUID REFERENCES infrastructure(id);
ALTER TABLE time_entries ADD COLUMN IF NOT EXISTS gone_cost_center_id UUID REFERENCES cost_centers(id) ON DELETE SET NULL;
COMMENT ON COLUMN time_entries.gone_label IS 'Name des gelöschten IT-Assets, zu dem der Vorgang gehörte';
COMMENT ON COLUMN time_entries.gone_infrastructure_id IS 'Anlage des gelöschten Vorgangs';
COMMENT ON COLUMN time_entries.gone_cost_center_id IS 'Kostenstelle des gelöschten Vorgangs';
CREATE INDEX IF NOT EXISTS idx_time_entries_gone_infra ON time_entries (gone_infrastructure_id) WHERE gone_infrastructure_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_time_entries_gone_cc ON time_entries (gone_cost_center_id) WHERE gone_cost_center_id IS NOT NULL;

DROP TRIGGER IF EXISTS trg_0_pdh_follow_gone_cost_center ON time_entries;
CREATE TRIGGER trg_0_pdh_follow_gone_cost_center BEFORE INSERT OR UPDATE OF gone_cost_center_id ON time_entries
    FOR EACH ROW EXECUTE FUNCTION pdh_master_ref_follow('cost_centers', 'gone_cost_center_id');

-- Statistik: dieselbe Regel wie im PDH (timeCostCenterSQL, timeRecInfraSQL). Grundlage: die Fassung aus 471.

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
   AND NOT EXISTS (SELECT 1 FROM stat_base.asset_dim x WHERE x.excluded AND x.asset_id = COALESCE(te.infrastructure_id, CASE te.ref_type::text
       WHEN 'ticket' THEN (SELECT r.infrastructure_id FROM tickets r WHERE r.id = te.ref_id)
       WHEN 'fault' THEN (SELECT r.infrastructure_id FROM faults r WHERE r.id = te.ref_id)
       WHEN 'task' THEN (SELECT r.infrastructure_id FROM tasks r WHERE r.id = te.ref_id)
       WHEN 'maintenance' THEN (SELECT r.infrastructure_id FROM maintenance_tasks r WHERE r.id = te.ref_id)
       WHEN 'plant' THEN te.ref_id END, te.gone_infrastructure_id))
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
  LEFT JOIN cost_centers c ON c.id = COALESCE(te.cost_center_id, (SELECT ca.cost_center_id FROM cost_activities ca WHERE ca.id = te.activity_id), ((WITH RECURSIVE e(id, cc, d) AS ( SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL UNION ALL SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id WHERE c.cost_center_id IS NULL AND e.d < 50) SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e) ->> (te.infrastructure_id)::text)::uuid, CASE te.ref_type::text WHEN 'ticket' THEN (SELECT x.cost_center_id FROM tickets x WHERE x.id = te.ref_id) WHEN 'fault' THEN (SELECT x.cost_center_id FROM faults x WHERE x.id = te.ref_id) WHEN 'maintenance' THEN (SELECT x.cost_center_id FROM maintenance_tasks x WHERE x.id = te.ref_id) WHEN 'project' THEN (SELECT x.cost_center_id FROM projects x WHERE x.id = te.ref_id) END, te.gone_cost_center_id, ((WITH RECURSIVE e(id, cc, d) AS ( SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL UNION ALL SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id WHERE c.cost_center_id IS NULL AND e.d < 50) SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e) ->> (COALESCE(CASE te.ref_type::text WHEN 'ticket' THEN (SELECT x.infrastructure_id FROM tickets x WHERE x.id = te.ref_id) WHEN 'fault' THEN (SELECT x.infrastructure_id FROM faults x WHERE x.id = te.ref_id) WHEN 'task' THEN (SELECT x.infrastructure_id FROM tasks x WHERE x.id = te.ref_id) WHEN 'maintenance' THEN (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = te.ref_id) WHEN 'plant' THEN te.ref_id END, te.gone_infrastructure_id))::text)::uuid)
 WHERE NOT COALESCE(te.pending, false)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR u.department_id IN (SELECT id FROM stat_base.my_departments))
   AND NOT EXISTS (SELECT 1 FROM stat_base.asset_dim x WHERE x.excluded AND x.asset_id = COALESCE(te.infrastructure_id, CASE te.ref_type::text
       WHEN 'ticket' THEN (SELECT r.infrastructure_id FROM tickets r WHERE r.id = te.ref_id)
       WHEN 'fault' THEN (SELECT r.infrastructure_id FROM faults r WHERE r.id = te.ref_id)
       WHEN 'task' THEN (SELECT r.infrastructure_id FROM tasks r WHERE r.id = te.ref_id)
       WHEN 'maintenance' THEN (SELECT r.infrastructure_id FROM maintenance_tasks r WHERE r.id = te.ref_id)
       WHEN 'plant' THEN te.ref_id END, te.gone_infrastructure_id))
 GROUP BY 1, 2, 3, 4;
