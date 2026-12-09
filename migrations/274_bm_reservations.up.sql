-- 274_bm_reservations.up.sql
-- Betriebsmittelausgabe im Kiosk-Stil (0.82.140, Entwurf 2026-12-09-bm-kiosk): Reservierung. Nur hinzufügend.
--
-- Eine Reservierung bucht die Menge sofort vom Lagerort ab (Bewegung „reserve“, wie bei Vorgängen);
-- Abholen gibt sie zurück und bucht sie als Ausgabe, Stornieren oder Verfall buchen sie zurück
-- (Bewegung „unreserve“). Der Bestand am Lagerort ist damit überall die freie Menge – keine andere
-- Ausgabe oder Buchung kann die reservierte Menge nehmen. Rechte: Reservieren `bm.order`, fremde
-- Reservierungen stornieren `bm.approve` (beide gibt es seit Migration 270).

CREATE TABLE IF NOT EXISTS bm_reservations (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    part_id         UUID NOT NULL REFERENCES spare_parts(id) ON DELETE CASCADE,
    storage_node_id UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE CASCADE,
    person_id       UUID NOT NULL REFERENCES users(id),
    qty             NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    pickup_on       DATE NOT NULL,
    status          TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'picked', 'cancelled', 'expired')),
    created_by      UUID NOT NULL REFERENCES users(id),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    closed_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    closed_at       TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_bm_reservations_open_person ON bm_reservations (person_id, storage_node_id) WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_bm_reservations_open_node   ON bm_reservations (storage_node_id, pickup_on) WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_bm_reservations_part        ON bm_reservations (part_id) WHERE status = 'open';

-- Die Ansicht der Reservierungen (Migration 090/132) kennt auch die Ausgabestellen-Reservierungen:
-- Lagerseite, Inventur („reserviert“) und Bestandsanzeige zählen sie mit.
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
    SELECT id, 'bm', person_id, part_id, storage_node_id, qty, created_by, created_at
      FROM bm_reservations WHERE status = 'open';
