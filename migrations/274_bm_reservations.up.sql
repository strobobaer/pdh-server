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
-- Ausgabestelle (storage_node_id) ist immer ein Lagerort; gebucht wird am Unterort (Regal, Fach, Platz),
-- an dem das Teil liegt: book_node_id.
ALTER TABLE bm_reservations ADD COLUMN IF NOT EXISTS book_node_id UUID REFERENCES storage_nodes(id) ON DELETE CASCADE;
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
    SELECT id, 'bm', person_id, part_id, COALESCE(book_node_id, storage_node_id), qty, created_by, created_at
      FROM bm_reservations WHERE status = 'open';

-- ── Ausgabestellen nur an Lagerorten (Festlegung 09.12.2026) ─────────────────────────────────
-- Eine Ausgabestelle an einem Regal, Fach oder Platz (0.82.136) wandert zum nächsten übergeordneten
-- Lagerort; Ausgaben und Reservierungen folgen, die Lagerbewegungen bleiben am Unterort. Ohne Lagerort
-- darüber und bei Terminal-Lagern bleibt der Schalter – die Verwaltung zeigt „kein Lagerort“. Nichts wird gelöscht.
UPDATE bm_reservations SET book_node_id = storage_node_id WHERE book_node_id IS NULL;
DO $$
DECLARE r RECORD; c RECORD; t UUID; cur UUID;
BEGIN
    FOR r IN SELECT id, parent_id FROM storage_nodes WHERE issue_point AND type <> 'lagerort'
              AND NOT EXISTS (SELECT 1 FROM bm_stores s WHERE s.storage_node_id = storage_nodes.id) LOOP
        t := NULL; cur := r.parent_id;
        FOR i IN 1..50 LOOP
            EXIT WHEN cur IS NULL;
            SELECT id, type, parent_id INTO c FROM storage_nodes WHERE id = cur;
            IF NOT FOUND THEN EXIT; END IF;
            IF c.type = 'lagerort' THEN t := c.id; EXIT; END IF;
            cur := c.parent_id;
        END LOOP;
        IF t IS NOT NULL THEN
            UPDATE storage_nodes SET issue_point = true WHERE id = t;
            UPDATE bm_issues SET storage_node_id = t WHERE storage_node_id = r.id;
            UPDATE bm_reservations SET storage_node_id = t WHERE storage_node_id = r.id;
            UPDATE bm_stores SET source_node_id = t WHERE source_node_id = r.id;
            UPDATE storage_nodes SET issue_point = false WHERE id = r.id;
        END IF;
    END LOOP;
END $$;
