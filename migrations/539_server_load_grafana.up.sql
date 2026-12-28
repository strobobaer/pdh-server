-- 539_server_load_grafana.up.sql
-- Serverauslastung Stufe 3 (0.82.471): Grafana liest die Messwerte nur über die Sichten im Schema stat_load,
-- und nur mit der Leserolle pdh_stat_load (internal/core/grafanadb). Ohne Messung je Dienst mit Namen, ohne
-- Abfragetexte und ohne Personen. Wiederholbar.

CREATE SCHEMA IF NOT EXISTS stat_load;

CREATE OR REPLACE VIEW stat_load.servers AS
SELECT node, COALESCE(NULLIF(host, ''), node) AS name, at AS last_seen FROM public.server_load_node;

CREATE OR REPLACE VIEW stat_load.minute AS
SELECT node, metric, at, value FROM public.server_load_minute;

CREATE OR REPLACE VIEW stat_load.hour AS
SELECT node, metric, at, avg, max, n FROM public.server_load_hour;

-- Werte eines Zeitraums: bis 48 Stunden innerhalb der letzten 14 Tage aus den Minutenwerten, sonst aus den
-- Stundenwerten; der Schritt wächst mit dem Zeitraum (höchstens rund 500 Punkte je Reihe).
CREATE OR REPLACE FUNCTION stat_load.series(p_from timestamptz, p_to timestamptz)
RETURNS TABLE (node text, metric text, "time" timestamptz, avg double precision, max double precision)
LANGUAGE sql STABLE AS $$
    WITH p AS (
        SELECT (p_to - p_from <= interval '48 hours' AND p_from >= now() - interval '14 days') AS fine,
               make_interval(mins => GREATEST(1, ceil(extract(epoch FROM p_to - p_from) / 30000))::int) AS step_min,
               make_interval(hours => GREATEST(1, ceil(extract(epoch FROM p_to - p_from) / 1800000))::int) AS step_hour
    )
    SELECT m.node, m.metric, date_bin(p.step_min, m.at, timestamptz '2000-01-01 00:00+00'), avg(m.value), max(m.value)
      FROM stat_load.minute m, p WHERE p.fine AND m.at >= p_from AND m.at <= p_to GROUP BY 1, 2, 3
    UNION ALL
    SELECT h.node, h.metric, date_bin(p.step_hour, h.at, timestamptz '2000-01-01 00:00+00'), sum(h.avg * h.n) / sum(h.n), max(h.max)
      FROM stat_load.hour h, p WHERE NOT p.fine AND h.at >= p_from AND h.at <= p_to GROUP BY 1, 2, 3
$$;

-- Die allgemeine Datenquelle „PDH“ liest die Messwerte nicht (das PDH wiederholt das bei jedem Start).
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pdh_grafana') THEN
        REVOKE SELECT ON public.server_load_minute, public.server_load_hour, public.server_load_node,
            public.server_load_alert FROM pdh_grafana;
    END IF;
END $$;

INSERT INTO grafana_dashboards (title, url, description, icon, color, sort, area, uid, source, persons)
SELECT 'Serverauslastung', '/d/pdh-serverauslastung/serverauslastung',
       'Prozessor, Speicher, Laufwerke, Dienste und Datenbank im Verlauf (nur mit dem Recht „Serverauslastung ansehen“)',
       'ti-activity', 'teal', 6, 'betrieb', 'pdh-serverauslastung', 'pdh', false
 WHERE NOT EXISTS (SELECT 1 FROM grafana_dashboards g WHERE g.uid = 'pdh-serverauslastung');
