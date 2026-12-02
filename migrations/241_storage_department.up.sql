-- 241_storage_department.up.sql
--
-- Baum und Detail – Paket 2 Material (0.82.100, Plan 2026-12-02-baum-detail-paket2-material,
-- Architektur 3): Lagerorte bekommen eine Abteilung. Ein Ort ohne eigene Abteilung erbt sie
-- vom nächsten Elternknoten (wie Anlagen, Migration 087). Die Abteilungen eines Ersatzteils
-- sind die Abteilung seiner Anlage und die der Orte, an denen es Bestand (qty <> 0) oder eine
-- Reservierung hat.
--
-- Keine Datenänderung: Nach dem Update hat kein Lagerort eine Abteilung. Dann ist
-- storage_department leer und spare_part_department genau die bisherige Regel (Abteilung
-- der Anlage) – niemand mit einem Lager-Recht wird ausgesperrt. Nur hinzufügend; ältere
-- Server ignorieren Spalte und Sichten.

ALTER TABLE storage_nodes ADD COLUMN IF NOT EXISTS department_id UUID REFERENCES departments(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_storage_nodes_department ON storage_nodes(department_id);

-- Wirksame Abteilung je Lagerort (eigene oder vom nächsten Elternknoten)
CREATE OR REPLACE VIEW storage_department AS
WITH RECURSIVE chain AS (
    SELECT n.id, n.department_id, n.parent_id, 0 AS depth FROM storage_nodes n
    UNION ALL
    SELECT c.id, p.department_id, p.parent_id, c.depth + 1
      FROM chain c JOIN storage_nodes p ON p.id = c.parent_id
     WHERE c.department_id IS NULL AND c.depth < 50
)
SELECT DISTINCT ON (id) id AS storage_node_id, department_id
  FROM chain
 WHERE department_id IS NOT NULL
 ORDER BY id, depth;

-- Abteilungen je Ersatzteil: Anlage ∪ Orte mit Bestand ∪ Orte mit Reservierung
CREATE OR REPLACE VIEW spare_part_department AS
SELECT p.id AS part_id, idp.department_id
  FROM spare_parts p
  JOIN infrastructure_department idp ON idp.infrastructure_id = p.infrastructure_id
UNION
SELECT st.part_id, sd.department_id
  FROM spare_part_stock st
  JOIN storage_department sd ON sd.storage_node_id = st.storage_node_id
 WHERE st.qty <> 0
UNION
SELECT r.part_id, sd.department_id
  FROM spare_part_reservations r
  JOIN storage_department sd ON sd.storage_node_id = r.storage_node_id;
