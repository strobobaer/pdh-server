-- 468_planned_stop.up.sql
-- Geplanter Stillstand bei Wartung und Aufgabe (0.82.414, Entwurf 2026-12-25-geplanter-stillstand-design.md).
-- Der Vorgang trägt den geplanten Zeitraum; ein echter Stillstand entsteht erst auf die Antwort „Ja“.
-- Rein hinzufügend und wiederholbar. stat.downtimes und stat.downtimes_production bleiben unverändert (sonst
-- scheitert das erneute Anwenden von 453/458/461 nach einer Wiederherstellung) – deshalb eine eigene Sicht.

ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS stop_from timestamptz;
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS stop_to   timestamptz;
ALTER TABLE tasks             ADD COLUMN IF NOT EXISTS stop_from timestamptz;
ALTER TABLE tasks             ADD COLUMN IF NOT EXISTS stop_to   timestamptz;

ALTER TABLE maintenance_tasks DROP CONSTRAINT IF EXISTS maintenance_tasks_stop_range;
ALTER TABLE maintenance_tasks ADD CONSTRAINT maintenance_tasks_stop_range
    CHECK ((stop_from IS NULL AND stop_to IS NULL) OR (stop_from IS NOT NULL AND stop_to IS NOT NULL AND stop_to > stop_from));
ALTER TABLE tasks DROP CONSTRAINT IF EXISTS tasks_stop_range;
ALTER TABLE tasks ADD CONSTRAINT tasks_stop_range
    CHECK ((stop_from IS NULL AND stop_to IS NULL) OR (stop_from IS NOT NULL AND stop_to IS NOT NULL AND stop_to > stop_from));

CREATE INDEX IF NOT EXISTS idx_maintenance_tasks_stop ON maintenance_tasks (stop_to) WHERE stop_to IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_stop ON tasks (stop_to) WHERE stop_to IS NOT NULL;

ALTER TABLE downtimes ADD COLUMN IF NOT EXISTS planned      boolean NOT NULL DEFAULT false;
ALTER TABLE downtimes ADD COLUMN IF NOT EXISTS planned_kind text;
ALTER TABLE downtimes ADD COLUMN IF NOT EXISTS planned_id   uuid;
ALTER TABLE downtimes DROP CONSTRAINT IF EXISTS downtimes_planned_ref;
ALTER TABLE downtimes ADD CONSTRAINT downtimes_planned_ref
    CHECK ((planned_kind IS NULL AND planned_id IS NULL) OR (planned_kind IN ('maintenance', 'task') AND planned_id IS NOT NULL));
CREATE INDEX IF NOT EXISTS idx_downtimes_planned_ref ON downtimes (planned_id) WHERE planned_id IS NOT NULL;

-- planned ist abgeleitet: aus einem Vorgang begonnen oder Grund „Geplanter Stillstand“. Wird der Grund später
-- gelöscht (reason_id leer), bleibt das Kennzeichen.
CREATE OR REPLACE FUNCTION pdh_downtime_planned() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.planned_id IS NOT NULL THEN
        NEW.planned := true;
    ELSIF NEW.reason_id IS NOT NULL THEN
        NEW.planned := EXISTS (SELECT 1 FROM downtime_reasons WHERE id = NEW.reason_id AND key = 'planned');
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS trg_downtime_planned ON downtimes;
CREATE TRIGGER trg_downtime_planned BEFORE INSERT OR UPDATE OF reason_id, planned_id ON downtimes
    FOR EACH ROW EXECUTE FUNCTION pdh_downtime_planned();

UPDATE downtimes d SET planned = true
  FROM downtime_reasons r
 WHERE r.id = d.reason_id AND r.key = 'planned' AND NOT d.planned;

CREATE TABLE IF NOT EXISTS planned_stop_answers (
    record_kind text        NOT NULL CHECK (record_kind IN ('maintenance', 'task')),
    record_id   uuid        NOT NULL,
    phase       text        NOT NULL CHECK (phase IN ('start', 'end')),
    user_id     uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    answered_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (record_kind, record_id, phase, user_id)
);

-- Grafana: wie stat.downtimes_production (461), dazu geplant/ungeplant. Sichtgrenze wie in 458.
CREATE OR REPLACE VIEW stat.downtimes_planned WITH (security_barrier = true) AS
SELECT d.started_at, d.ended_at,
       (d.ended_at IS NULL) AS is_running,
       (extract(epoch FROM (COALESCE(d.ended_at, now()) - d.started_at)) / 60.0)::float8 AS duration_min,
       COALESCE(NULLIF(d.reason_name, ''), r.name, 'ohne Grund')::text AS reason_name,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name,
       CASE WHEN EXISTS (SELECT 1 FROM production_calendar_state s
                          WHERE s.covered_from <= d.started_at AND s.covered_to >= COALESCE(d.ended_at, now()))
            THEN COALESCE((SELECT sum(extract(epoch FROM (LEAST(c.ended_at, COALESCE(d.ended_at, now())) - GREATEST(c.started_at, d.started_at)))) / 60.0
                             FROM production_calendar c
                            WHERE c.calendar_id = COALESCE(pc.calendar_id, '00000000-0000-0000-0000-000000000000'::uuid)
                              AND c.started_at > d.started_at - interval '1 day'
                              AND c.started_at < COALESCE(d.ended_at, now())
                              AND c.ended_at > d.started_at), 0)::float8
       END AS production_min,
       d.planned
  FROM downtimes d
  LEFT JOIN downtime_reasons r ON r.id = d.reason_id
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = d.infrastructure_id
  LEFT JOIN production_calendar_plant pc ON pc.infrastructure_id = d.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));
