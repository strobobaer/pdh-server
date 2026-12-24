-- 461_production_calendar.up.sql
-- Produktionszeit in Grafana (Entwurf 2026-12-24, Paket 2): Das PDH schreibt die Produktionszeiträume als Kalender,
-- die Statistik-Sicht liest ihn nur. Die Rechenregel bleibt allein im Programm (internal/web/production_calendar.go).
-- calendar_id ist die Anlage, an der die Arbeitszeiten hängen; die Null-Kennung ist die Vorgabe (auch „ohne Anlage“).
-- Abgeleitete Daten ohne Fremdschlüssel: Sie werden bei jedem Neuaufbau vollständig ersetzt.
-- Kein Zeitraum ist länger als 24 Stunden (darauf verlässt sich die Suche in der Sicht).
-- Wiederholbar: nur CREATE OR REPLACE / IF NOT EXISTS / DROP TRIGGER IF EXISTS.

CREATE TABLE IF NOT EXISTS production_calendar (
    calendar_id UUID        NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL,
    ended_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (calendar_id, started_at)
);

-- Nur Anlagen mit eigenen oder geerbten Zeiten; alle anderen nehmen die Vorgabe.
CREATE TABLE IF NOT EXISTS production_calendar_plant (
    infrastructure_id UUID PRIMARY KEY,
    calendar_id       UUID NOT NULL
);

-- Eine Zeile: welchen Zeitraum der Kalender abdeckt und an welchem Tag er gebaut wurde.
CREATE TABLE IF NOT EXISTS production_calendar_state (
    only_row     BOOLEAN     PRIMARY KEY DEFAULT true CHECK (only_row),
    covered_from TIMESTAMPTZ NOT NULL,
    covered_to   TIMESTAMPTZ NOT NULL,
    built_day    DATE        NOT NULL,
    built_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Änderungsmerker: jede Änderung an den Grundlagen legt eine Zeile an, der Neuaufbau nimmt sie weg.
-- Eigene Zeilen statt eines Zählers, damit sich schreibende Vorgänge nicht gegenseitig sperren.
CREATE TABLE IF NOT EXISTS production_calendar_dirty (
    id UUID PRIMARY KEY DEFAULT pdh_uuid_v7()
);

CREATE OR REPLACE FUNCTION production_calendar_mark() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO production_calendar_dirty DEFAULT VALUES;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS production_calendar_mark ON plant_work_times;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR UPDATE OR DELETE ON plant_work_times
    FOR EACH STATEMENT EXECUTE FUNCTION production_calendar_mark();
DROP TRIGGER IF EXISTS production_calendar_mark ON plant_shifts;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR UPDATE OR DELETE ON plant_shifts
    FOR EACH STATEMENT EXECUTE FUNCTION production_calendar_mark();
DROP TRIGGER IF EXISTS production_calendar_mark ON plant_shift_breaks;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR UPDATE OR DELETE ON plant_shift_breaks
    FOR EACH STATEMENT EXECUTE FUNCTION production_calendar_mark();
DROP TRIGGER IF EXISTS production_calendar_mark ON plant_work_exceptions;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR UPDATE OR DELETE ON plant_work_exceptions
    FOR EACH STATEMENT EXECUTE FUNCTION production_calendar_mark();
DROP TRIGGER IF EXISTS production_calendar_mark ON planner_closures;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR UPDATE OR DELETE ON planner_closures
    FOR EACH STATEMENT EXECUTE FUNCTION production_calendar_mark();
DROP TRIGGER IF EXISTS production_calendar_mark ON infrastructure;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR DELETE OR UPDATE OF parent_id ON infrastructure
    FOR EACH STATEMENT EXECUTE FUNCTION production_calendar_mark();

DROP TRIGGER IF EXISTS production_calendar_mark ON app_settings;
CREATE TRIGGER production_calendar_mark AFTER INSERT OR UPDATE ON app_settings
    FOR EACH ROW WHEN (NEW.key IN ('planner_holiday_state', 'production_default'))
    EXECUTE FUNCTION production_calendar_mark();
DROP TRIGGER IF EXISTS production_calendar_mark_delete ON app_settings;
CREATE TRIGGER production_calendar_mark_delete AFTER DELETE ON app_settings
    FOR EACH ROW WHEN (OLD.key IN ('planner_holiday_state', 'production_default'))
    EXECUTE FUNCTION production_calendar_mark();

-- Stillstände mit den Minuten in Produktionszeit (leer, solange der Kalender den Zeitraum nicht abdeckt).
-- Eigene Sicht: stat.downtimes darf keine Spalte dazubekommen, sonst scheitert das erneute Anwenden von 453/458
-- beim Wiederherstellen einer älteren Sicherung. Spalten und Sichtgrenze wie dort (458).
CREATE OR REPLACE VIEW stat.downtimes_production WITH (security_barrier = true) AS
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
       END AS production_min
  FROM downtimes d
  LEFT JOIN downtime_reasons r ON r.id = d.reason_id
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = d.infrastructure_id
  LEFT JOIN production_calendar_plant pc ON pc.infrastructure_id = d.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

-- Vorgänge mit Durchlaufzeit: wie im PDH (recordDurationFor) – Störung ab der Meldung (detected_at), Ticket ab dem
-- Anlegen, bis zur Erledigung (offene bis jetzt). Spalten wie stat.faults/stat.tickets, dazu die beiden Dauern.
-- Wieder eigene Sichten (siehe oben), Sichtgrenze wie in 458.
CREATE OR REPLACE VIEW stat.faults_production WITH (security_barrier = true) AS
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
       END AS production_min
  FROM faults f
  CROSS JOIN LATERAL (SELECT COALESCE(f.resolved_at, CASE WHEN f.archived_at IS NULL
          AND f.status::text NOT IN ('resolved', 'closed', 'done', 'skipped') THEN now() END) AS done_at) v
  CROSS JOIN LATERAL (SELECT CASE WHEN v.done_at > f.detected_at THEN v.done_at END AS ended_at) e
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = f.infrastructure_id
  LEFT JOIN production_calendar_plant pc ON pc.infrastructure_id = f.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));

CREATE OR REPLACE VIEW stat.tickets_production WITH (security_barrier = true) AS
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
       END AS production_min
  FROM tickets t
  CROSS JOIN LATERAL (SELECT COALESCE(t.resolved_at, CASE WHEN t.archived_at IS NULL
          AND t.status::text NOT IN ('resolved', 'closed', 'done', 'skipped') THEN now() END) AS done_at) v
  CROSS JOIN LATERAL (SELECT CASE WHEN v.done_at > t.created_at THEN v.done_at END AS ended_at) e
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
  LEFT JOIN production_calendar_plant pc ON pc.infrastructure_id = t.infrastructure_id
 WHERE (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)));
