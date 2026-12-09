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
    part_id         UUID NOT NULL REFERENCES spare_parts(id) ON DELETE RESTRICT,
    storage_node_id UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE RESTRICT,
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
ALTER TABLE bm_reservations ADD COLUMN IF NOT EXISTS book_node_id UUID REFERENCES storage_nodes(id) ON DELETE RESTRICT;
ALTER TABLE bm_reservations ADD COLUMN IF NOT EXISTS expire_failed_at TIMESTAMPTZ; -- letzter fehlgeschlagener Verfall: kommt im Lauf nach den anderen
-- Fremdschlüssel auf Teil und Lagerorte beschränken immer (RESTRICT), auch wenn eine frühere Fassung dieser Migration
-- (CASCADE) schon gelaufen ist: die Schlüssel werden ausdrücklich gelöscht und neu angelegt (wiederholbar).
DO $$
DECLARE c RECORD;
BEGIN
    FOR c IN SELECT * FROM (VALUES
                ((SELECT attnum FROM pg_attribute WHERE attrelid = 'bm_reservations'::regclass AND attname = 'part_id'), 'part_id', 'spare_parts'),
                ((SELECT attnum FROM pg_attribute WHERE attrelid = 'bm_reservations'::regclass AND attname = 'storage_node_id'), 'storage_node_id', 'storage_nodes'),
                ((SELECT attnum FROM pg_attribute WHERE attrelid = 'bm_reservations'::regclass AND attname = 'book_node_id'), 'book_node_id', 'storage_nodes')
            ) AS v(att, col, ref) LOOP
        EXECUTE (SELECT COALESCE(string_agg(format('ALTER TABLE bm_reservations DROP CONSTRAINT %I', conname), '; '), 'SELECT 1')
                   FROM pg_constraint WHERE conrelid = 'bm_reservations'::regclass AND contype = 'f' AND conkey = ARRAY[c.att]);
        EXECUTE format('ALTER TABLE bm_reservations ADD CONSTRAINT %I FOREIGN KEY (%I) REFERENCES %I(id) ON DELETE RESTRICT',
                       'bm_reservations_' || c.col || '_fkey', c.col, c.ref);
    END LOOP;
END $$;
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

-- ── Ausgabestellen und Terminal-Lager nur an Lagerorten (Festlegung 09.12.2026) ──────────────
-- Eine Ausgabestelle (und ein Terminal-Lager) an einem Regal, Fach oder Platz (0.82.136) wandert zum nächsten
-- übergeordneten Lagerort; Ausgaben, Reservierungen, Mindest-/Höchstbestände, Bestellungen und die Zuordnung am
-- Terminal folgen, die Lagerbewegungen bleiben am Unterort. Verschoben wird nur, wenn der Lagerort aktiv ist, zur
-- selben Abteilung gehört (vererbt) und noch kein Terminal-Lager ist; sonst bleibt alles wie es war und die
-- Verwaltung zeigt „kein Lagerort – bitte umstellen“. Nichts wird gelöscht, ein inaktiver Lagerort wird nicht aktiviert.
UPDATE bm_reservations SET book_node_id = storage_node_id WHERE book_node_id IS NULL;
-- nächster Lagerort (Typ „lagerort“) eines Ortes, der Ort selbst eingeschlossen
CREATE OR REPLACE FUNCTION pg_temp.bm_lo(UUID) RETURNS UUID LANGUAGE sql AS $f$
    WITH RECURSIVE up AS (
        SELECT id, parent_id, type, 0 AS d FROM storage_nodes WHERE id = $1
        UNION ALL
        SELECT p.id, p.parent_id, p.type, up.d + 1 FROM storage_nodes p JOIN up ON p.id = up.parent_id WHERE up.d < 50)
    SELECT id FROM up WHERE type = 'lagerort' ORDER BY d LIMIT 1 $f$;
DO $$
DECLARE r RECORD; c RECORD; t UUID; cur UUID; was_ip BOOLEAN; has_store BOOLEAN;
BEGIN
    FOR r IN SELECT n.id, n.parent_id FROM storage_nodes n
              WHERE n.type <> 'lagerort'
                AND (n.issue_point OR EXISTS (SELECT 1 FROM bm_stores s WHERE s.storage_node_id = n.id)) LOOP
        t := NULL; cur := r.parent_id;
        FOR i IN 1..50 LOOP
            EXIT WHEN cur IS NULL;
            SELECT id, type, parent_id, active INTO c FROM storage_nodes WHERE id = cur;
            IF NOT FOUND THEN EXIT; END IF;
            IF c.type = 'lagerort' THEN
                IF c.active THEN t := c.id; END IF;
                EXIT;
            END IF;
            cur := c.parent_id;
        END LOOP;
        CONTINUE WHEN t IS NULL;
        -- dieselbe (vererbte) Abteilung
        CONTINUE WHEN (SELECT department_id FROM storage_department WHERE storage_node_id = r.id)
                      IS DISTINCT FROM (SELECT department_id FROM storage_department WHERE storage_node_id = t);
        has_store := EXISTS (SELECT 1 FROM bm_stores WHERE storage_node_id = r.id);
        -- zwei Terminal-Lager an einem Lagerort gibt es nicht
        CONTINUE WHEN has_store AND EXISTS (SELECT 1 FROM bm_stores WHERE storage_node_id = t);
        -- Quelle und Ziel eines Terminal-Lagers dürfen nicht zusammenfallen (beide unter demselben Elternort): ein
        -- Terminal-Lager bleibt, wenn sein Bezugslager am Ende derselbe Lagerort würde – und umgekehrt ein Bezugslager,
        -- dessen Terminal-Lager am Ende dort läge.
        CONTINUE WHEN has_store AND EXISTS (SELECT 1 FROM bm_stores WHERE storage_node_id = r.id AND source_node_id IS NOT NULL
                                              AND pg_temp.bm_lo(source_node_id) = t);
        CONTINUE WHEN EXISTS (SELECT 1 FROM bm_stores WHERE source_node_id = r.id AND pg_temp.bm_lo(storage_node_id) = t);
        SELECT issue_point INTO was_ip FROM storage_nodes WHERE id = t;
        UPDATE storage_nodes SET issue_point = true WHERE id = t;
        UPDATE bm_issues SET storage_node_id = t WHERE storage_node_id = r.id;
        UPDATE bm_reservations SET storage_node_id = t WHERE storage_node_id = r.id;
        UPDATE bm_stores SET source_node_id = t WHERE source_node_id = r.id;
        IF has_store THEN
            UPDATE bm_stores SET storage_node_id = t, made_issue_point = made_issue_point OR NOT was_ip WHERE storage_node_id = r.id;
            UPDATE terminal_settings SET bm_node_id = t WHERE bm_node_id = r.id;
            INSERT INTO storage_part_levels (part_id, storage_node_id, min_qty, max_qty, updated_at)
                SELECT part_id, t, min_qty, max_qty, updated_at FROM storage_part_levels WHERE storage_node_id = r.id
                ON CONFLICT (part_id, storage_node_id) DO NOTHING;
            DELETE FROM storage_part_levels WHERE storage_node_id = r.id;
            UPDATE bm_orders SET source_node_id = t WHERE source_node_id = r.id;
            UPDATE bm_orders SET target_node_id = t WHERE target_node_id = r.id;
        END IF;
        UPDATE storage_nodes SET issue_point = false WHERE id = r.id;
    END LOOP;
END $$;