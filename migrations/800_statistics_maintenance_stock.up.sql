-- 800_statistics_maintenance_stock.up.sql
-- Grafana-Dashboards „Störungen & Stillstand“, „Wartung & Termine“ und „Material & Lager“ (0.82.547): neue geprüfte
-- Sichten im Schema stat. Wie bisher ohne Personen, Freitexte und Preise, ohne Anlagen im Bau und ausgeblendete
-- Anlagen; ein Abteilungsbenutzer (pdh_stat_d…, 458) sieht nur seine Abteilung samt Unterabteilungen und nichts ohne
-- Abteilung. Vorhandene Sichten bleiben unverändert (sonst scheitert das erneute Anwenden von 453/458/461/469 nach
-- einer Wiederherstellung). Tage sind Ortstage (Europe/Berlin) wie im PDH. Wiederholbar: nur CREATE OR REPLACE.

-- Anlagen mit der Angabe, ob der angemeldete Datenbankbenutzer sie sehen darf (seen)
CREATE OR REPLACE VIEW stat_base.asset_sight WITH (security_barrier = true) AS
SELECT a.asset_id, a.asset_name, a.department_name, a.excluded, idp.department_id,
       (current_user::text NOT LIKE 'pdh\_stat\_d%'
        OR COALESCE(idp.department_id IN (SELECT id FROM stat_base.my_departments), false)) AS seen
  FROM stat_base.asset_dim a
  LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = a.asset_id;

-- Auswahl „Abteilung“ für Dashboards, die nicht an Anlagen hängen (Lager)
CREATE OR REPLACE VIEW stat.departments WITH (security_barrier = true) AS
SELECT d.name::text AS department_name
  FROM departments d
 WHERE current_user::text NOT LIKE 'pdh\_stat\_d%' OR d.id IN (SELECT id FROM stat_base.my_departments);

-- ── Wartungsaufträge mit Termintreue ─────────────────────────────────────────────────────────────
-- is_overdue zählt wie das PDH (sqlDueCounts in internal/web/wait.go): vor heute fällig, nicht wartend; unterbrochene
-- Wartungen zählen mit, mit Wiedervorlage erst, wenn deren Tag vorbei ist. on_time: spätestens am Tag der Fälligkeit
-- erledigt (leer, solange nicht erledigt). plan_day: Tag, an dem der Auftrag ansteht (wartend: Wiedervorlage).
CREATE OR REPLACE VIEW stat.maintenance_terms WITH (security_barrier = true) AS
SELECT m.created_at,
       CASE WHEN m.status::text = 'done' THEN m.completed_at END AS completed_at,
       t.due_day,
       m.type::text AS kind, m.priority::text AS priority, m.status::text AS status,
       o.is_open,
       (o.is_open AND t.due_day < t.today AND (m.status::text <> 'pending' OR l.late)) AS is_overdue,
       CASE WHEN m.status::text = 'done' AND m.completed_at IS NOT NULL
            THEN (m.completed_at AT TIME ZONE 'Europe/Berlin')::date <= t.due_day END AS on_time,
       CASE WHEN m.status::text = 'done' AND m.completed_at IS NOT NULL
            THEN GREATEST((m.completed_at AT TIME ZONE 'Europe/Berlin')::date - t.due_day, 0) END AS days_late,
       CASE WHEN m.status::text = 'pending' AND NOT l.late AND m.wait_until IS NOT NULL
            THEN GREATEST(m.wait_until, t.today) ELSE t.due_day END AS plan_day,
       CASE ob.kind WHEN 'inspection' THEN 'Prüfpflicht' WHEN 'replacement' THEN 'Wechselfrist' ELSE 'Wartung' END AS term_kind,
       a.asset_name, a.department_name
  FROM maintenance_tasks m
  JOIN stat_base.asset_sight a ON a.asset_id = m.infrastructure_id AND NOT a.excluded AND a.seen
  LEFT JOIN infra_obligations ob ON ob.id = m.obligation_id
  CROSS JOIN LATERAL (SELECT (m.due_date AT TIME ZONE 'Europe/Berlin')::date AS due_day,
                             (now() AT TIME ZONE 'Europe/Berlin')::date AS today) t
  CROSS JOIN LATERAL (SELECT (m.status::text IN ('open', 'in_progress', 'pending') AND m.archived_at IS NULL) AS is_open) o
  CROSS JOIN LATERAL (SELECT CASE WHEN m.status::text <> 'pending' OR NOT o.is_open THEN false ELSE
       (m.wait_until IS NULL OR (m.wait_until < t.today AND t.due_day < t.today))
       AND COALESCE((SELECT s.end_kind IN ('paused', 'auto') FROM maintenance_task_sessions s
                      WHERE s.task_id = m.id AND s.ended_at IS NOT NULL ORDER BY s.ended_at DESC, s.id DESC LIMIT 1), false)
       AND NOT EXISTS (SELECT 1 FROM maintenance_task_sessions s WHERE s.task_id = m.id AND s.ended_at IS NULL)
       AND NOT EXISTS (SELECT 1 FROM time_entries te WHERE te.ref_type::text = 'maintenance' AND te.ref_id = m.id
                          AND te.ended_at IS NULL AND te.started_at > now() - interval '18 hours')
       AND NOT EXISTS (SELECT 1 FROM work_sessions w WHERE w.ref_type = 'maintenance' AND w.ref_id = m.id
                          AND w.ended_at IS NULL AND w.started_at > now() - interval '18 hours')
       END AS late) l;

-- ── Termine: überfällig und kommend, je Frist eine Zeile ─────────────────────────────────────────
-- Offene Wartungsaufträge, geplante Termine ohne Auftrag (Jahresplan, sonst der nächste Termin des Plans), Prüfungen und
-- Pflichten der Anlagen, Kalibrierungen. Eine Pflicht mit offenem Auftrag zählt nur als Auftrag. Ohne
-- Cybersecurity-Einträge (eigenes Recht infrastructure.cyber).
CREATE OR REPLACE VIEW stat.appointments WITH (security_barrier = true) AS
WITH day AS (SELECT (now() AT TIME ZONE 'Europe/Berlin')::date AS today)
SELECT term_kind, plan_day AS due_day, is_overdue, asset_name, department_name
  FROM stat.maintenance_terms WHERE is_open
UNION ALL
SELECT 'Wartung geplant', v.day, false, a.asset_name, a.department_name
  FROM maintenance_visits v
  JOIN maintenance_plans p ON p.id = v.plan_id AND p.active
  JOIN stat_base.asset_sight a ON a.asset_id = p.infrastructure_id AND NOT a.excluded AND a.seen, day
 WHERE v.state = 'planned' AND v.day >= day.today
UNION ALL
SELECT 'Wartung geplant', n.due_day, false, a.asset_name, a.department_name
  FROM maintenance_plans p
  CROSS JOIN LATERAL (SELECT (p.next_due_at AT TIME ZONE 'Europe/Berlin')::date AS due_day) n
  JOIN stat_base.asset_sight a ON a.asset_id = p.infrastructure_id AND NOT a.excluded AND a.seen, day
 WHERE p.active AND p.year_plan_at IS NULL AND p.counter_field_id IS NULL AND n.due_day >= day.today
   AND NOT EXISTS (SELECT 1 FROM maintenance_visits v WHERE v.plan_id = p.id AND v.state = 'planned')
   AND NOT EXISTS (SELECT 1 FROM maintenance_tasks m WHERE m.plan_id = p.id AND m.archived_at IS NULL
                      AND m.status::text IN ('open', 'in_progress', 'pending'))
UNION ALL
SELECT CASE ob.kind WHEN 'inspection' THEN 'Prüfpflicht' WHEN 'replacement' THEN 'Wechselfrist'
                    WHEN 'risk_assessment' THEN 'Gefährdungsbeurteilung' WHEN 'specification' THEN 'Pflichtenheft'
                    WHEN 'acceptance' THEN 'Abnahme' ELSE 'Sonstige Pflicht' END,
       ob.next_due, ob.next_due < day.today, a.asset_name, a.department_name
  FROM infra_obligations ob
  JOIN infrastructure i ON i.id = ob.infrastructure_id AND i.active
  JOIN stat_base.asset_sight a ON a.asset_id = ob.infrastructure_id AND NOT a.excluded AND a.seen, day
 WHERE ob.next_due IS NOT NULL AND ob.kind <> 'cybersecurity' AND ob.status <> 'superseded'
   AND NOT EXISTS (SELECT 1 FROM maintenance_tasks m WHERE m.obligation_id = ob.id AND m.archived_at IS NULL
                      AND m.status::text IN ('open', 'in_progress', 'pending'))
UNION ALL
SELECT 'Kalibrierung', g.next_due, g.next_due < day.today,
       CASE WHEN a.asset_id IS NULL THEN 'ohne Anlage' WHEN a.seen THEN a.asset_name ELSE 'andere Abteilung' END,
       COALESCE(d.name, 'ohne Abteilung')::text
  FROM gauges g
  LEFT JOIN stat_base.asset_sight a ON a.asset_id = g.infrastructure_id
  LEFT JOIN storage_department sd ON sd.storage_node_id = g.storage_node_id
  LEFT JOIN departments d ON d.id = COALESCE(g.department_id, a.department_id, sd.department_id), day
 WHERE g.next_due IS NOT NULL AND g.active AND g.hidden_at IS NULL AND g.status <> 'retired'
   AND (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR d.id IN (SELECT id FROM stat_base.my_departments));

-- ── Ersatzteile: Bestand gegen Mindestbestand ───────────────────────────────────────────────────
-- Ein Teil gehört zu den Abteilungen aus spare_part_department (Anlage, Orte mit Bestand oder Reservierung), deshalb
-- eine Liste. is_low/is_critical zählen wie das Widget „Nachbestellen“. Ohne Preise.
CREATE OR REPLACE VIEW stat.parts WITH (security_barrier = true) AS
WITH dep AS (
    SELECT pd.part_id, array_agg(DISTINCT d.name::text) AS names
      FROM spare_part_department pd JOIN departments d ON d.id = pd.department_id
     WHERE current_user::text NOT LIKE 'pdh\_stat\_d%' OR pd.department_id IN (SELECT id FROM stat_base.my_departments)
     GROUP BY pd.part_id
), used AS (
    SELECT sm.part_id, max(sm.created_at) AS last_used_at
      FROM stock_movements sm
     WHERE sm.type::text IN ('out', 'consume') AND sm.transfer_id IS NULL
       AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id)
     GROUP BY sm.part_id
), ordered AS (
    SELECT i.part_id
      FROM purchase_order_items i JOIN purchase_orders o ON o.id = i.order_id AND o.status IN ('ordered', 'confirmed', 'partial')
     WHERE i.part_id IS NOT NULL
       AND COALESCE(i.qty_confirmed, i.qty_ordered, 0) >
           COALESCE((SELECT sum(di.qty) FROM purchase_delivery_items di WHERE di.item_id = i.id), 0)
    UNION
    SELECT k.part_id FROM kanban_cards k WHERE k.status = 'ordered'
)
SELECT p.part_number::text AS part_number, p.name::text AS part_name, p.unit::text AS unit,
       p.stock_qty::float8 AS stock_qty, p.min_qty::float8 AS min_qty, p.critical_qty::float8 AS critical_qty,
       (p.min_qty > 0 AND p.stock_qty <= p.min_qty) AS is_low,
       (p.min_qty > 0 AND p.critical_qty > 0 AND p.stock_qty <= p.critical_qty) AS is_critical,
       (p.id IN (SELECT part_id FROM ordered)) AS is_ordered,
       p.created_at, used.last_used_at,
       COALESCE(dep.names, ARRAY['ohne Abteilung']) AS department_names
  FROM spare_parts p
  LEFT JOIN dep ON dep.part_id = p.id
  LEFT JOIN used ON used.part_id = p.id
 WHERE p.active AND p.hidden_at IS NULL
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR dep.part_id IS NOT NULL);

-- ── Lagerbewegungen ──────────────────────────────────────────────────────────────────────────────
-- Stornierte Buchungen samt Storno, Reservierungen und Zählungen ohne Abweichung fehlen; eine Umlagerung mit zwei Seiten
-- zählt einmal. consumed: Entnahme positiv, Rückgabe negativ (wie consumedSQL). Abteilung: die der Anlage (eigene der
-- Buchung, sonst die des Vorgangs), sonst die des Lagerorts. Ein Abteilungsbenutzer sieht Buchungen an seinen Anlagen und
-- an seinen Lagerorten, von einer fremden Anlage aber nie den Namen.
CREATE OR REPLACE VIEW stat.stock_moves WITH (security_barrier = true) AS
SELECT sm.created_at AS booked_at,
       k.direction,
       p.part_number::text AS part_number, p.name::text AS part_name, p.unit::text AS unit,
       q.qty,
       CASE k.direction WHEN 'Entnahme' THEN q.qty WHEN 'Rückgabe' THEN -q.qty ELSE 0 END AS consumed,
       CASE WHEN a.asset_id IS NULL THEN 'ohne Anlage' WHEN a.seen THEN a.asset_name ELSE 'andere Abteilung' END AS asset_name,
       COALESCE(CASE WHEN a.seen AND a.department_id IS NOT NULL THEN a.department_name END, d.name, 'ohne Abteilung')::text AS department_name
  FROM stock_movements sm
  JOIN spare_parts p ON p.id = sm.part_id
  LEFT JOIN bm_issues b ON b.movement_id = sm.id AND b.superseded_at IS NULL
  CROSS JOIN LATERAL (SELECT CASE WHEN b.replaces_id IS NOT NULL THEN b.infrastructure_id ELSE COALESCE(sm.infrastructure_id,
           (SELECT x.infrastructure_id FROM faults x WHERE x.id = sm.fault_id),
           (SELECT x.infrastructure_id FROM tickets x WHERE x.id = sm.ticket_id),
           (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = sm.maintenance_task_id),
           (SELECT x.infrastructure_id FROM tasks x WHERE x.id = sm.task_id)) END AS eff) e
  LEFT JOIN stat_base.asset_sight a ON a.asset_id = e.eff
  LEFT JOIN storage_department sd ON sd.storage_node_id = sm.storage_node_id
  LEFT JOIN departments d ON d.id = sd.department_id
  CROSS JOIN LATERAL (SELECT (CASE WHEN sm.type::text = 'consume' THEN sm.qty ELSE abs(sm.qty_before - sm.qty_after) END)::float8 AS qty) q
  CROSS JOIN LATERAL (SELECT CASE
           WHEN sm.type::text = 'transfer' OR sm.transfer_id IS NOT NULL THEN 'Umlagerung'
           WHEN sm.type::text IN ('out', 'consume') THEN 'Entnahme'
           WHEN sm.type::text = 'in' AND (b.kind = 'return' OR COALESCE(sm.fault_id, sm.ticket_id, sm.maintenance_task_id,
                sm.task_id, sm.infrastructure_id) IS NOT NULL) THEN 'Rückgabe'
           WHEN sm.type::text = 'in' THEN 'Zugang'
           ELSE 'Korrektur' END AS direction) k
 WHERE sm.type::text IN ('in', 'out', 'consume', 'transfer', 'correction', 'inventory')
   AND sm.cancels_id IS NULL
   AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id)
   AND NOT (sm.transfer_id IS NOT NULL AND sm.qty_after > sm.qty_before)
   AND (a.asset_id IS NULL OR NOT a.excluded)
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR COALESCE(a.seen, false)
        OR sd.department_id IN (SELECT id FROM stat_base.my_departments));

-- ── Bestellvorgänge ──────────────────────────────────────────────────────────────────────────────
-- Ohne Lieferant, Titel und Preise. is_late wie in der Beschaffung: bestätigter, sonst gewünschter Termin vorbei und
-- noch nicht vollständig geliefert.
CREATE OR REPLACE VIEW stat.purchases WITH (security_barrier = true) AS
SELECT o.number::text AS order_number, o.created_at, o.ordered_at,
       COALESCE(o.confirmed_delivery, o.wanted_date) AS due_day,
       o.status::text AS status,
       CASE o.status WHEN 'quote' THEN 'Angebot' WHEN 'ordered' THEN 'bestellt' WHEN 'confirmed' THEN 'bestätigt'
                     WHEN 'partial' THEN 'teilgeliefert' WHEN 'delivered' THEN 'geliefert' WHEN 'closed' THEN 'abgeschlossen'
                     WHEN 'cancelled' THEN 'storniert' ELSE o.status END::text AS status_name,
       (o.status NOT IN ('closed', 'cancelled')) AS is_open,
       (o.status IN ('ordered', 'confirmed', 'partial')) AS is_awaited,
       (o.status IN ('ordered', 'confirmed', 'partial')
        AND COALESCE(COALESCE(o.confirmed_delivery, o.wanted_date) < (now() AT TIME ZONE 'Europe/Berlin')::date, false)) AS is_late,
       COALESCE(d.name, 'ohne Abteilung')::text AS department_name
  FROM purchase_orders o
  LEFT JOIN departments d ON d.id = o.department_id
 WHERE current_user::text NOT LIKE 'pdh\_stat\_d%' OR o.department_id IN (SELECT id FROM stat_base.my_departments);

-- ── Verzeichnis der Dashboards ───────────────────────────────────────────────────────────────────
INSERT INTO grafana_dashboards (title, url, description, icon, color, sort, area, uid, source, persons)
SELECT v.title, v.url, v.descr, v.icon, v.color, v.sort, v.area, v.uid, 'pdh', false
  FROM (VALUES
    ('Störungen & Stillstand', '/d/pdh-stoerungen-stillstand/stoerungen-stillstand', 'Offene Störungen, Bearbeitungszeit und Stillstand je Anlage und Grund', 'ti-alert-triangle', 'red', 7, 'vorgaenge', 'pdh-stoerungen-stillstand'),
    ('Wartung & Termine', '/d/pdh-wartung-termine/wartung-termine', 'Termintreue der Wartung, überfällige und kommende Termine', 'ti-calendar-check', 'green', 8, 'vorgaenge', 'pdh-wartung-termine'),
    ('Material & Lager', '/d/pdh-material-lager/material-lager', 'Teile unter Mindestbestand, Lagerbewegungen und offene Bestellungen', 'ti-packages', 'teal', 9, 'material', 'pdh-material-lager')
  ) AS v(title, url, descr, icon, color, sort, area, uid)
 WHERE NOT EXISTS (SELECT 1 FROM grafana_dashboards g WHERE g.uid = v.uid);
