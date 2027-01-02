-- 800_statistics_maintenance_stock.up.sql
-- Grafana-Dashboards „Störungen & Stillstand“, „Wartung & Termine“ und „Material & Lager“ (0.82.551): neue geprüfte
-- Sichten im Schema stat. Wie bisher ohne Personen, Freitexte und Preise, ohne Anlagen im Bau und ausgeblendete
-- Anlagen; ein Abteilungsbenutzer (pdh_stat_d…, 458) sieht nur seine Abteilung samt Unterabteilungen und nichts ohne
-- Abteilung. Lager, Bestellungen und Kalibrierungen stehen nicht in stat, sondern je in einem eigenen Schema mit eigenen
-- Leserollen: Sie brauchen neben der Statistik das Recht des Fachbereichs (Durchreicher: internal/web/grafana_area.go).
-- Vorhandene Sichten bleiben unverändert (sonst scheitert das erneute Anwenden von 453/458/461/469 nach
-- einer Wiederherstellung). Tage sind Ortstage (Europe/Berlin) wie im PDH. Wiederholbar: nur CREATE OR REPLACE.

-- Anlagen mit der Angabe, ob der angemeldete Datenbankbenutzer sie sehen darf (seen)
CREATE OR REPLACE VIEW stat_base.asset_sight WITH (security_barrier = true) AS
SELECT a.asset_id, a.asset_name, a.department_name, a.excluded, idp.department_id,
       (current_user::text NOT LIKE 'pdh\_stat\_d%'
        OR COALESCE(idp.department_id IN (SELECT id FROM stat_base.my_departments), false)) AS seen
  FROM stat_base.asset_dim a
  LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = a.asset_id;

-- Auswahl „Abteilung“ für Dashboards, die nicht (nur) an Anlagen hängen
CREATE OR REPLACE VIEW stat.departments WITH (security_barrier = true) AS
SELECT d.name::text AS department_name
  FROM departments d
 WHERE current_user::text NOT LIKE 'pdh\_stat\_d%' OR d.id IN (SELECT id FROM stat_base.my_departments);

-- ── Wartungsaufträge mit Termintreue ─────────────────────────────────────────────────────────────
-- is_overdue zählt wie das PDH (sqlDueCounts in internal/web/wait.go): vor heute fällig, nicht wartend; unterbrochene
-- Wartungen zählen mit, mit Wiedervorlage erst, wenn deren Tag vorbei ist. on_time: spätestens am Tag der Fälligkeit
-- erledigt (leer, solange nicht erledigt). plan_day: Tag, an dem der Auftrag ansteht (wartend: Wiedervorlage;
-- leer, wenn er ohne Wiedervorlage wartet und der Termin vorbei ist).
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
       CASE WHEN m.status::text <> 'pending' OR l.late THEN t.due_day
            WHEN m.wait_until IS NOT NULL THEN GREATEST(m.wait_until, t.today)
            WHEN t.due_day >= t.today THEN t.due_day END AS plan_day,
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
-- Pflichten der Anlagen. Eine Pflicht mit offenem Auftrag zählt nur als Auftrag. Ohne
-- Cybersecurity-Einträge (eigenes Recht infrastructure.cyber).
CREATE OR REPLACE VIEW stat.appointments WITH (security_barrier = true) AS
WITH day AS (SELECT (now() AT TIME ZONE 'Europe/Berlin')::date AS today)
SELECT term_kind, plan_day AS due_day, is_overdue, asset_name, department_name
  FROM stat.maintenance_terms WHERE is_open AND plan_day IS NOT NULL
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
                      AND m.status::text IN ('open', 'in_progress', 'pending'));

-- ── Fachbereiche mit eigenem Recht: Lager (s), Bestellungen (p), Messmittel (g) ─────────────────
-- Leserollen: pdh_fach_<Bereich>_all sieht alles; pdh_fach_<Bereich>_<Kennzeichen der Abteilung> (wie in 458) nur die
-- Abteilung samt Unterabteilungen. Jeder andere Datenbankbenutzer sieht nichts.
CREATE SCHEMA IF NOT EXISTS stat_stock;
CREATE SCHEMA IF NOT EXISTS stat_purchase;
CREATE SCHEMA IF NOT EXISTS stat_gauge;

CREATE OR REPLACE VIEW stat_base.area_reader WITH (security_barrier = true) AS
SELECT (current_user::text ~ '^pdh_fach_[spg]_all$') AS sees_all;

CREATE OR REPLACE VIEW stat_base.area_departments WITH (security_barrier = true) AS
WITH RECURSIVE t(id, depth) AS (
    SELECT d.id, 0 FROM departments d
     WHERE current_user::text ~ '^pdh_fach_[spg]_[0-9a-f]{20}$' AND left(md5(d.id::text), 20) = right(current_user::text, 20)
        OR current_user::text ~ '^pdh_fach_[spg]_all$'
    UNION
    SELECT c.id, t.depth + 1 FROM departments c JOIN t ON c.parent_id = t.id
     WHERE t.depth < 30 AND current_user::text !~ '_all$'
)
SELECT DISTINCT t.id, d.name::text AS name FROM t JOIN departments d ON d.id = t.id;

-- Anlagen für die Fachbereiche (seen: gehört zu den Abteilungen des Datenbankbenutzers)
CREATE OR REPLACE VIEW stat_base.area_assets WITH (security_barrier = true) AS
SELECT a.asset_id, a.asset_name, a.excluded, idp.department_id,
       ((SELECT sees_all FROM stat_base.area_reader)
        OR COALESCE(idp.department_id IN (SELECT id FROM stat_base.area_departments), false)) AS seen
  FROM stat_base.asset_dim a
  LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = a.asset_id;

-- ── Ersatzteile: Bestand gegen Mindestbestand (Recht inventory.view) ────────────────────────────
-- Ein Teil gehört zu den Abteilungen aus spare_part_department (Anlage, Orte mit Bestand oder Reservierung), deshalb
-- eine Liste; genannt werden nur die eigenen. Bestand und letzte Entnahme gelten für das ganze Teil, wie auf der Seite des
-- Teils im PDH: Wer das Teil sieht, sieht dort den Gesamtbestand und alle Bewegungen. is_low/is_critical zählen wie das
-- Widget „Nachbestellen“. Ohne Preise.
CREATE OR REPLACE VIEW stat_base.area_parts WITH (security_barrier = true) AS
WITH dep AS (
    SELECT pd.part_id, array_agg(DISTINCT d.name) AS names
      FROM spare_part_department pd JOIN stat_base.area_departments d ON d.id = pd.department_id
     GROUP BY pd.part_id
)
SELECT p.id AS part_id, p.part_number::text AS part_number, p.name::text AS part_name, p.unit::text AS unit,
       p.stock_qty::float8 AS stock_qty, p.min_qty::float8 AS min_qty, p.critical_qty::float8 AS critical_qty,
       (p.min_qty > 0 AND p.stock_qty <= p.min_qty) AS is_low,
       (p.min_qty > 0 AND p.critical_qty > 0 AND p.stock_qty <= p.critical_qty) AS is_critical,
       p.created_at, COALESCE(dep.names, ARRAY['ohne Abteilung']) AS department_names
  FROM spare_parts p
  LEFT JOIN dep ON dep.part_id = p.id
 WHERE p.active AND p.hidden_at IS NULL
   AND ((SELECT sees_all FROM stat_base.area_reader) OR dep.part_id IS NOT NULL);

CREATE OR REPLACE VIEW stat_stock.parts WITH (security_barrier = true) AS
WITH used AS (
    SELECT sm.part_id, max(sm.created_at) AS last_used_at
      FROM stock_movements sm
     WHERE sm.type::text IN ('out', 'consume') AND sm.transfer_id IS NULL
       AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id)
     GROUP BY sm.part_id
)
SELECT p.part_number, p.part_name, p.unit, p.stock_qty, p.min_qty, p.critical_qty, p.is_low, p.is_critical, p.created_at,
       used.last_used_at, (used.last_used_at AT TIME ZONE 'Europe/Berlin')::date AS last_used_day, p.department_names
  FROM stat_base.area_parts p
  LEFT JOIN used ON used.part_id = p.part_id;

-- ── Lagerbewegungen (Recht inventory.view) ───────────────────────────────────────────────────────
-- Stornierte Buchungen samt Storno, Reservierungen und Zählungen ohne Abweichung fehlen; eine Umlagerung mit zwei Seiten
-- zählt einmal. consumed: Entnahme positiv, Rückgabe negativ (wie consumedSQL). department_names: die Abteilung der Anlage
-- (eigene der Buchung, sonst die des Vorgangs) und die der beteiligten Lagerorte, bei einer Umlagerung Quelle und Ziel. Ein
-- Abteilungsbenutzer sieht eine Buchung, wenn eine davon seine ist, und nur die Namen seiner Abteilungen und Anlagen.
CREATE OR REPLACE VIEW stat_stock.stock_moves WITH (security_barrier = true) AS
WITH my AS MATERIALIZED (SELECT id, name FROM stat_base.area_departments
), pair AS (
    SELECT sm.transfer_id, sm.part_id, sm.transfer_pos, array_agg(DISTINCT sd.department_id) AS depts
      FROM stock_movements sm JOIN storage_department sd ON sd.storage_node_id = sm.storage_node_id
     WHERE sm.transfer_id IS NOT NULL AND sm.cancels_id IS NULL
     GROUP BY 1, 2, 3
)
SELECT sm.created_at AS booked_at,
       k.direction,
       p.part_number::text AS part_number, p.name::text AS part_name, p.unit::text AS unit,
       q.qty,
       CASE k.direction WHEN 'Entnahme' THEN q.qty WHEN 'Rückgabe' THEN -q.qty ELSE 0 END AS consumed,
       CASE WHEN a.asset_id IS NULL THEN 'ohne Anlage' WHEN a.seen THEN a.asset_name ELSE 'andere Abteilung' END AS asset_name,
       COALESCE(n.names, ARRAY['ohne Abteilung']) AS department_names
  FROM stock_movements sm
  JOIN spare_parts p ON p.id = sm.part_id
  LEFT JOIN bm_issues b ON b.movement_id = sm.id AND b.superseded_at IS NULL
  CROSS JOIN LATERAL (SELECT CASE WHEN b.replaces_id IS NOT NULL THEN b.infrastructure_id ELSE COALESCE(sm.infrastructure_id,
           (SELECT x.infrastructure_id FROM faults x WHERE x.id = sm.fault_id),
           (SELECT x.infrastructure_id FROM tickets x WHERE x.id = sm.ticket_id),
           (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = sm.maintenance_task_id),
           (SELECT x.infrastructure_id FROM tasks x WHERE x.id = sm.task_id)) END AS eff) e
  LEFT JOIN stat_base.area_assets a ON a.asset_id = e.eff
  LEFT JOIN storage_department sd ON sd.storage_node_id = sm.storage_node_id
  LEFT JOIN pair ON pair.transfer_id = sm.transfer_id AND pair.part_id = sm.part_id AND pair.transfer_pos IS NOT DISTINCT FROM sm.transfer_pos
  CROSS JOIN LATERAL (SELECT array_agg(DISTINCT d.name) AS names FROM my d
                       WHERE d.id = a.department_id OR d.id = sd.department_id OR d.id = ANY (pair.depts)) n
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
   AND NOT (sm.type::text IN ('correction', 'inventory') AND sm.qty_before = sm.qty_after)
   AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id)
   AND NOT (sm.transfer_id IS NOT NULL AND sm.qty_after > sm.qty_before
            AND EXISTS (SELECT 1 FROM stock_movements o WHERE o.transfer_id = sm.transfer_id AND o.part_id = sm.part_id
                           AND o.transfer_pos IS NOT DISTINCT FROM sm.transfer_pos AND o.cancels_id IS NULL AND o.qty_after < o.qty_before))
   AND (a.asset_id IS NULL OR NOT a.excluded)
   AND ((SELECT sees_all FROM stat_base.area_reader) OR n.names IS NOT NULL);

-- ── Bestellvorgänge (Rechte inventory.view und procurement.view) ─────────────────────────────────
-- Ohne Lieferant, Titel und Preise. is_late wie in der Beschaffung (scanPurchase): Es zählt der Status, und der bestätigte,
-- sonst der gewünschte Termin ist vorbei. Ist alles geliefert, setzt das PDH den Status selbst auf „geliefert“.
CREATE OR REPLACE VIEW stat_purchase.purchases WITH (security_barrier = true) AS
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
  LEFT JOIN stat_base.area_departments d ON d.id = o.department_id
 WHERE (SELECT sees_all FROM stat_base.area_reader) OR d.id IS NOT NULL;

-- Teile unter Mindestbestand mit der Angabe, ob bestellt ist: Ein Abteilungsbenutzer kennt nur Bestellungen seiner Abteilung
CREATE OR REPLACE VIEW stat_purchase.low_parts WITH (security_barrier = true) AS
WITH ordered AS (
    SELECT i.part_id
      FROM purchase_order_items i JOIN purchase_orders o ON o.id = i.order_id AND o.status IN ('ordered', 'confirmed', 'partial')
     WHERE i.part_id IS NOT NULL
       AND ((SELECT sees_all FROM stat_base.area_reader) OR o.department_id IN (SELECT id FROM stat_base.area_departments))
       AND COALESCE(i.qty_confirmed, i.qty_ordered, 0) >
           COALESCE((SELECT sum(di.qty) FROM purchase_delivery_items di WHERE di.item_id = i.id), 0)
    UNION
    -- Eine Karte kennt ihre Bestellung nur als freien Text: Es zählt der Lagerort ihres Regelkreises. Ohne Ort oder Abteilung
    -- sieht sie nur, wer alles sieht.
    SELECT k.part_id FROM kanban_cards k
     WHERE k.status = 'ordered'
       AND ((SELECT sees_all FROM stat_base.area_reader)
            OR EXISTS (SELECT 1 FROM kanban_loops l JOIN storage_department sd ON sd.storage_node_id = l.storage_node_id
                        WHERE l.part_id = k.part_id AND sd.department_id IN (SELECT id FROM stat_base.area_departments)))
)
SELECT p.part_number, p.part_name, p.unit, p.stock_qty, p.min_qty, p.is_critical,
       (p.part_id IN (SELECT part_id FROM ordered WHERE part_id IS NOT NULL)) AS is_ordered, p.department_names
  FROM stat_base.area_parts p
 WHERE p.is_low;

-- ── Kalibrierungen (Recht gauges.view) ───────────────────────────────────────────────────────────
-- Abteilungen wie im Bereich Messmittel (gauge_department): die eigene, sonst die der Anlage und des Lagerorts.
CREATE OR REPLACE VIEW stat_gauge.calibrations WITH (security_barrier = true) AS
WITH my AS MATERIALIZED (SELECT id, name FROM stat_base.area_departments)
SELECT g.next_due AS due_day, g.next_due < (now() AT TIME ZONE 'Europe/Berlin')::date AS is_overdue,
       CASE WHEN a.asset_id IS NULL THEN 'ohne Anlage' WHEN a.seen THEN a.asset_name ELSE 'andere Abteilung' END AS asset_name,
       COALESCE(n.names, ARRAY['ohne Abteilung']) AS department_names
  FROM gauges g
  LEFT JOIN stat_base.area_assets a ON a.asset_id = g.infrastructure_id
  CROSS JOIN LATERAL (SELECT array_agg(DISTINCT d.name) AS names FROM gauge_department gd
                        JOIN my d ON d.id = gd.department_id WHERE gd.gauge_id = g.id) n
 WHERE g.next_due IS NOT NULL AND g.active AND g.hidden_at IS NULL AND g.status <> 'retired'
   AND (a.asset_id IS NULL OR NOT a.excluded)
   AND ((SELECT sees_all FROM stat_base.area_reader) OR n.names IS NOT NULL);

-- ── Verzeichnis der Dashboards ───────────────────────────────────────────────────────────────────
INSERT INTO grafana_dashboards (title, url, description, icon, color, sort, area, uid, source, persons)
SELECT v.title, v.url, v.descr, v.icon, v.color, v.sort, v.area, v.uid, 'pdh', false
  FROM (VALUES
    ('Störungen & Stillstand', '/d/pdh-stoerungen-stillstand/stoerungen-stillstand', 'Offene Störungen, Bearbeitungszeit und Stillstand je Anlage und Grund', 'ti-alert-triangle', 'red', 7, 'vorgaenge', 'pdh-stoerungen-stillstand'),
    ('Wartung & Termine', '/d/pdh-wartung-termine/wartung-termine', 'Termintreue der Wartung, überfällige und kommende Termine', 'ti-calendar-check', 'green', 8, 'vorgaenge', 'pdh-wartung-termine'),
    ('Material & Lager', '/d/pdh-material-lager/material-lager', 'Teile unter Mindestbestand, Lagerbewegungen und offene Bestellungen', 'ti-packages', 'teal', 9, 'material', 'pdh-material-lager')
  ) AS v(title, url, descr, icon, color, sort, area, uid)
 WHERE NOT EXISTS (SELECT 1 FROM grafana_dashboards g WHERE g.uid = v.uid);
