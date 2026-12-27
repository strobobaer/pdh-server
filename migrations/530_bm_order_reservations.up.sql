-- 530_bm_order_reservations.up.sql
-- Betriebsmittel-Bestellungen (0.82.455, Entwurf 2026-12-09-betriebsmittelausgabe, Teil 3): Die Reservierung
-- eines Umbuchungsauftrags (bm_orders aus 270) liegt im Bezugslager auf einem oder mehreren Orten. Je Ort
-- eine Zeile; die Menge ist dort mit „reserve“ abgebucht und zählt überall als reserviert. Nur hinzufügend.

CREATE TABLE IF NOT EXISTS bm_order_reservations (
    id       UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    item_id  UUID NOT NULL REFERENCES bm_order_items(id) ON DELETE RESTRICT,
    node_id  UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE RESTRICT,
    qty      NUMERIC(12,3) NOT NULL CHECK (qty > 0)
);
CREATE INDEX IF NOT EXISTS idx_bm_order_reservations_item ON bm_order_reservations (item_id);
CREATE INDEX IF NOT EXISTS idx_bm_order_reservations_node ON bm_order_reservations (node_id);

CREATE OR REPLACE VIEW spare_part_reservations AS
    SELECT id, 'fault'::text AS kind, fault_id AS ref_id, part_id, storage_node_id, qty, created_by, created_at
      FROM fault_pending_parts WHERE reserved
    UNION ALL
    SELECT id, 'ticket', ticket_id, part_id, storage_node_id, qty, created_by, created_at
      FROM ticket_pending_parts WHERE reserved
    UNION ALL
    SELECT id, 'task', task_id, part_id, storage_node_id, qty, created_by, created_at
      FROM task_pending_parts WHERE reserved
    UNION ALL
    SELECT id, 'maintenance_task', task_id, part_id, storage_node_id, qty, created_by, created_at
      FROM maintenance_task_pending_parts WHERE reserved
    UNION ALL
    SELECT id, 'infrastructure', infrastructure_id, part_id, storage_node_id, qty, created_by, created_at
      FROM infrastructure_pending_parts WHERE reserved
    UNION ALL
    SELECT id, 'bm', person_id, part_id, COALESCE(book_node_id, storage_node_id), qty, created_by, created_at
      FROM bm_reservations WHERE status = 'open'
    UNION ALL
    SELECT r.id, 'bm_order', i.order_id, i.part_id, r.node_id, r.qty,
           COALESCE(o.requested_by, '00000000-0000-4000-8000-00000000d0d1'::uuid), o.created_at
      FROM bm_order_reservations r JOIN bm_order_items i ON i.id = r.item_id JOIN bm_orders o ON o.id = i.order_id;
