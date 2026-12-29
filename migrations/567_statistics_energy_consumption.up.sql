-- Statistik: Verbrauch je Stunde und Messstelle. stat.energy_hourly bleibt, wie sie ist; ihr „total“ summiert bei
-- Zählern die Stände und taugt nicht als Verbrauch. Hier zählt bei Zählern der Zuwachs von Wert zu Wert (springt
-- der Zähler zurück: 0), bei Verbräuchen die Summe; Momentanwerte fehlen. Ein Rohstand, den an derselben Anlage
-- eine berechnete Messstelle nur weiterzählt (Formel „[ID]“), fehlt ebenfalls – sonst stünde die Menge doppelt da.
-- Zählen mehrere berechnete Messstellen denselben Rohstand weiter, gilt die älteste. Gleichnamige Zähler bleiben
-- getrennt (meter_key unterscheidet sie).
CREATE OR REPLACE VIEW stat.energy_consumption_hourly WITH (security_barrier = true) AS
SELECT v.hour,
       m.name::text AS meter_name, m.kind AS meter_kind, m.unit::text AS unit,
       a.asset_name, a.department_name,
       sum(CASE m.kind WHEN 'consumption' THEN v.value
           ELSE greatest(v.value - COALESCE(v.prev,
                (SELECT p.value FROM energy_values p WHERE p.meter_id = v.meter_id AND p.ts < v.ts ORDER BY p.ts DESC LIMIT 1), v.value), 0)
           END)::float8 AS consumption,
       m.meter_key::text AS meter_key
  FROM (SELECT x.meter_id, x.ts, x.value, date_trunc('hour', x.ts) AS hour,
               lag(x.value) OVER (PARTITION BY x.meter_id, date_trunc('hour', x.ts) ORDER BY x.ts) AS prev
          FROM energy_values x) v
  JOIN energy_meters m ON m.id = v.meter_id AND m.active AND m.kind IN ('counter', 'consumption')
  JOIN stat_base.asset_dim a ON a.asset_id = m.infrastructure_id AND NOT a.excluded
   AND (current_user::text NOT LIKE 'pdh\_stat\_d%' OR a.asset_id IN (SELECT infrastructure_id FROM infrastructure_department WHERE department_id IN (SELECT id FROM stat_base.my_departments)))
 WHERE NOT (m.kind = 'counter' AND EXISTS (SELECT 1 FROM energy_meters c
        WHERE c.active AND c.kind = 'counter' AND c.infrastructure_id = m.infrastructure_id AND c.unit = m.unit
          AND c.formula = '[' || m.meter_key || ']'))
   AND NOT (m.kind = 'counter' AND m.formula ~ '^\[[^][]+\]$' AND EXISTS (SELECT 1 FROM energy_meters o
        WHERE o.active AND o.kind = 'counter' AND o.infrastructure_id = m.infrastructure_id AND o.unit = m.unit
          AND o.formula = m.formula AND (o.created_at, o.id) < (m.created_at, m.id)))
 GROUP BY v.hour, m.id, m.meter_key, m.name, m.kind, m.unit, a.asset_id, a.asset_name, a.department_name;
