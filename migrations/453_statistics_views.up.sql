-- 453_statistics_views.up.sql
-- Bereichs-Dashboards für Grafana, Paket G1 (0.82.373): geprüfte Sichten statt Rohtabellen.
--
-- Grafana liest für die mitgelieferten Dashboards nur noch aus dem Schema „stat“ (Sichten ohne Namen von Personen,
-- ohne Freitext, ohne Anlagen im Bau). Personenbezogene Auswertungen liegen getrennt im Schema „stat_person“ und
-- sind nur der Datenbankrolle „pdh_stat_person“ zugänglich; die Rollen legt das PDH beim Start an
-- (internal/core/grafanadb, wie bisher pdh_grafana). Die Sichten selbst laufen mit den Rechten des Eigentümers –
-- die Leserolle bekommt nie Zugriff auf Tabellen in „public“.
--
-- Neue Rechte: statistics.persons (personenbezogene Auswertungen, nur Administratoren) und statistics.wall
-- (freigegebene Dashboards an einem Wandbildschirm anzeigen, ohne die Statistik zu sehen, nur Administratoren).
-- Tabelle statistics_wall: die für Wandbildschirme freigegebenen Dashboards. grafana_dashboards bekommt Bereich,
-- Kennung und Herkunft (die mitgelieferten Dashboards sind nicht löschbar, nur ausblendbar).
-- Wiederholbar: nur CREATE OR REPLACE / IF NOT EXISTS.

CREATE SCHEMA IF NOT EXISTS stat_base;
CREATE SCHEMA IF NOT EXISTS stat;
CREATE SCHEMA IF NOT EXISTS stat_person;

-- ── Anlagen: Abteilung geerbt, Anlagen im Bau und ausgeblendete Anlagen ausgenommen ──────────────
CREATE OR REPLACE VIEW stat_base.asset_dim WITH (security_barrier = true) AS
WITH RECURSIVE up(id, parent_id, bau, depth) AS (
    SELECT i.id, i.parent_id, i.construction_project_id IS NOT NULL, 0 FROM infrastructure i
    UNION ALL
    SELECT u.id, p.parent_id, p.construction_project_id IS NOT NULL, u.depth + 1
      FROM up u JOIN infrastructure p ON p.id = u.parent_id WHERE u.depth < 50
), flags AS (
    SELECT id, bool_or(bau) AS bau FROM up GROUP BY id
)
SELECT i.id AS asset_id,
       i.name::text AS asset_name,
       i.type::text AS asset_type,
       COALESCE(d.name, 'ohne Abteilung')::text AS department_name,
       (f.bau OR i.hidden_at IS NOT NULL) AS excluded
  FROM infrastructure i
  JOIN flags f ON f.id = i.id
  LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = i.id
  LEFT JOIN departments d ON d.id = idp.department_id;

CREATE OR REPLACE VIEW stat.assets WITH (security_barrier = true) AS
SELECT asset_name, asset_type, department_name FROM stat_base.asset_dim WHERE NOT excluded;

-- ── Vorgänge ─────────────────────────────────────────────────────────────────────────────────────
CREATE OR REPLACE VIEW stat.faults WITH (security_barrier = true) AS
SELECT f.created_at, f.resolved_at, f.due_date,
       f.severity::text AS severity, f.status::text AS status,
       (f.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(f.plant_stopped, false) AS plant_stopped,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM faults f
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = f.infrastructure_id
 WHERE a.asset_id IS NULL OR NOT a.excluded;

CREATE OR REPLACE VIEW stat.tickets WITH (security_barrier = true) AS
SELECT t.created_at, t.resolved_at, t.due_date,
       t.priority::text AS priority, t.status::text AS status,
       (t.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM tickets t
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
 WHERE a.asset_id IS NULL OR NOT a.excluded;

CREATE OR REPLACE VIEW stat.tasks WITH (security_barrier = true) AS
SELECT t.created_at, t.resolved_at, t.due_date::timestamptz AS due_date,
       t.priority::text AS priority, t.status::text AS status,
       (t.status::text NOT IN ('resolved', 'closed')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM tasks t
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = t.infrastructure_id
 WHERE a.asset_id IS NULL OR NOT a.excluded;

CREATE OR REPLACE VIEW stat.maintenance WITH (security_barrier = true) AS
SELECT m.created_at, m.completed_at AS resolved_at, m.due_date,
       m.type::text AS kind, m.priority::text AS priority, m.status::text AS status,
       (m.status::text IN ('open', 'in_progress', 'pending')) AS is_open,
       COALESCE(a.asset_name, 'ohne Anlage') AS asset_name,
       COALESCE(a.department_name, 'ohne Abteilung') AS department_name
  FROM maintenance_tasks m
  LEFT JOIN stat_base.asset_dim a ON a.asset_id = m.infrastructure_id
 WHERE a.asset_id IS NULL OR NOT a.excluded;

-- ── Anlagen: Stillstände ─────────────────────────────────────────────────────────────────────────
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
 WHERE a.asset_id IS NULL OR NOT a.excluded;

-- ── Energie: Stundenwerte je Messstelle (aus den Minutenwerten) ─────────────────────────────────
CREATE OR REPLACE VIEW stat.energy_hourly WITH (security_barrier = true) AS
SELECT date_trunc('hour', v.ts) AS hour,
       m.name::text AS meter_name, m.kind AS meter_kind, m.unit::text AS unit,
       a.asset_name, a.department_name,
       sum(v.value)::float8 AS total,
       avg(v.value)::float8 AS average
  FROM energy_values v
  JOIN energy_meters m ON m.id = v.meter_id AND m.active
  JOIN stat_base.asset_dim a ON a.asset_id = m.infrastructure_id AND NOT a.excluded
 GROUP BY 1, m.name, m.kind, m.unit, a.asset_name, a.department_name;

-- ── Zeit: Wochensummen nach Art, ohne Person, ohne Anlage ───────────────────────────────────────
CREATE OR REPLACE VIEW stat.time_weekly WITH (security_barrier = true) AS
SELECT date_trunc('week', te.started_at) AS week,
       CASE te.ref_type::text WHEN 'fault' THEN 'Störung' WHEN 'ticket' THEN 'Ticket' WHEN 'maintenance' THEN 'Wartung'
            WHEN 'task' THEN 'Aufgabe' WHEN 'project' THEN 'Projekt' ELSE 'Sonstiges' END AS kind,
       (sum(COALESCE(te.duration_min, 0)) / 60.0)::float8 AS hours,
       count(*) AS entries
  FROM time_entries te
 WHERE NOT COALESCE(te.pending, false) AND te.ended_at IS NOT NULL
 GROUP BY 1, 2;

-- ── Personenbezogen (nur mit dem Recht statistics.persons und eigener Datenbankrolle) ───────────
-- Nur Abteilungen mit mindestens 5 Personen (kleine Gruppen werden ausgeblendet, damit Einzelne nicht erkennbar sind).
CREATE OR REPLACE VIEW stat_person.time_by_person WITH (security_barrier = true) AS
WITH us AS (
    SELECT u.id, trim(u.first_name || ' ' || u.last_name) AS person,
           COALESCE(d.name, 'ohne Abteilung')::text AS department_name,
           count(*) OVER (PARTITION BY u.department_id) AS group_size
      FROM users u LEFT JOIN departments d ON d.id = u.department_id
     WHERE u.active AND NOT COALESCE(u.is_system_user, false) AND NOT COALESCE(u.is_bot, false)
)
SELECT date_trunc('week', te.started_at) AS week, us.department_name, us.person,
       CASE te.ref_type::text WHEN 'fault' THEN 'Störung' WHEN 'ticket' THEN 'Ticket' WHEN 'maintenance' THEN 'Wartung'
            WHEN 'task' THEN 'Aufgabe' WHEN 'project' THEN 'Projekt' ELSE 'Sonstiges' END AS kind,
       (sum(COALESCE(te.duration_min, 0)) / 60.0)::float8 AS hours
  FROM time_entries te JOIN us ON us.id = te.user_id
 WHERE NOT COALESCE(te.pending, false) AND te.ended_at IS NOT NULL AND us.group_size >= 5
 GROUP BY 1, 2, 3, 4;

-- ── Verzeichnis der Dashboards: Bereich, Kennung, Herkunft ───────────────────────────────────────
ALTER TABLE grafana_dashboards ADD COLUMN IF NOT EXISTS area    TEXT    NOT NULL DEFAULT '';
ALTER TABLE grafana_dashboards ADD COLUMN IF NOT EXISTS uid     TEXT    NOT NULL DEFAULT '';
ALTER TABLE grafana_dashboards ADD COLUMN IF NOT EXISTS source  TEXT    NOT NULL DEFAULT 'eigen';
ALTER TABLE grafana_dashboards ADD COLUMN IF NOT EXISTS persons BOOLEAN NOT NULL DEFAULT false;
CREATE UNIQUE INDEX IF NOT EXISTS grafana_dashboards_uid_idx ON grafana_dashboards (uid) WHERE uid <> '';

UPDATE grafana_dashboards SET uid = 'pdh-overview', source = 'pdh', area = 'betrieb'
 WHERE uid = '' AND url LIKE '/d/pdh-overview/%'
   AND NOT EXISTS (SELECT 1 FROM grafana_dashboards g2 WHERE g2.uid = 'pdh-overview');

INSERT INTO grafana_dashboards (title, url, description, icon, color, sort, area, uid, source, persons)
SELECT v.title, v.url, v.descr, v.icon, v.color, v.sort, v.area, v.uid, 'pdh', v.persons
  FROM (VALUES
    ('Betrieb gesamt', '/d/pdh-betrieb/betrieb-gesamt', 'Die wichtigsten Kennzahlen auf einen Blick', 'ti-chart-histogram', 'blue', 2, 'betrieb', 'pdh-betrieb', false),
    ('Vorgänge', '/d/pdh-vorgaenge/vorgaenge', 'Störungen, Tickets, Aufgaben und Wartung: offen, überfällig, Durchlaufzeit', 'ti-list-details', 'amber', 3, 'vorgaenge', 'pdh-vorgaenge', false),
    ('Anlagen & Energie', '/d/pdh-anlagen-energie/anlagen-energie', 'Stillstände, Störungen je Anlage und Energieverbrauch', 'ti-building-factory-2', 'green', 4, 'anlagen', 'pdh-anlagen-energie', false),
    ('Zeit je Person', '/d/pdh-personen-zeit/zeit-je-person', 'Gebuchte Stunden je Person (nur mit dem Recht „Personenbezogene Statistik“)', 'ti-users', 'purple', 5, 'personal', 'pdh-personen-zeit', true)
  ) AS v(title, url, descr, icon, color, sort, area, uid, persons)
 WHERE NOT EXISTS (SELECT 1 FROM grafana_dashboards g WHERE g.uid = v.uid);

-- Freigabe für Wandbildschirme (Terminal-Sitzung mit festem Dashboard): nur Dashboards ohne Personenbezug.
CREATE TABLE IF NOT EXISTS statistics_wall (
    uid      TEXT        PRIMARY KEY CHECK (uid ~ '^[A-Za-z0-9_-]{1,40}$'),
    added_by UUID        REFERENCES users(id) ON DELETE SET NULL,
    added_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ── Rechte ───────────────────────────────────────────────────────────────────────────────────────
INSERT INTO permissions (key, label, category) VALUES
    ('statistics.persons', 'Statistik: personenbezogene Auswertungen ansehen', 'Daten'),
    ('statistics.wall',    'Statistik: freigegebene Dashboards am Wandbildschirm anzeigen', 'Daten')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key IN ('statistics.persons', 'statistics.wall')
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id);
