-- 250_reservation_return_stocktake.up.sql
-- Rückbuchen einer Reservierung während einer Inventur (0.82.103).
--
-- Eine Inventur setzt den Bestand beim Buchen auf die gezählte Menge. Eine Rückbuchung zwischen
-- Zählen und Buchen ging dadurch still verloren: pdh_reservation_return (zuletzt Migration 132)
-- buchte am Lagerort, ohne die Inventursperre der übrigen Buchungen zu beachten.
--
-- Neu gegenüber Migration 132, sonst unverändert:
--   * geteilte Inventursperre (Name wie stocktakeLockName in internal/modules/inventory);
--   * liegt der Lagerort in einer offenen Inventur, wird die Rückbuchung abgelehnt – damit auch das
--     Löschen oder Schließen des Vorgangs, das sie auslöst. Der normale Abschluss macht
--     Reservierungen vorher zum Verbrauch und ist nicht betroffen;
--   * das Teil wird vor dem Lagerplatz gesperrt wie in bookTx (vorher umgekehrt: Verklemmung mit
--     einer gleichzeitigen Buchung desselben Teils möglich).

CREATE OR REPLACE FUNCTION pdh_reservation_return() RETURNS trigger AS $$
DECLARE
    back NUMERIC;
    cur  NUMERIC;
    uid  UUID;
    ref  UUID;
    refcol TEXT;
    f UUID; t UUID; a UUID; m UUID; i UUID;
    place TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF NOT OLD.reserved THEN RETURN OLD; END IF;
        back := OLD.qty;
    ELSE
        IF NOT OLD.reserved OR NOT NEW.reserved OR NEW.qty >= OLD.qty THEN RETURN NEW; END IF;
        back := OLD.qty - NEW.qty;
    END IF;
    IF OLD.storage_node_id IS NULL THEN
        IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
        RETURN NEW;
    END IF;

    -- Reihenfolge wie bei jeder Buchung: Inventursperre geteilt, Teil, Lagerplatz
    PERFORM pg_advisory_xact_lock_shared(hashtext('inventory_stocktake'));
    SELECT n.name INTO place FROM storage_nodes n
     WHERE n.id = OLD.storage_node_id
       AND EXISTS (SELECT 1 FROM inventory_session_items isi JOIN inventory_sessions s ON s.id = isi.session_id
                    WHERE isi.storage_node_id = n.id AND s.status = 'open');
    IF FOUND THEN
        RAISE EXCEPTION 'Am Lagerort „%“ läuft eine Inventur – die Rückbuchung geht erst danach.', place USING ERRCODE = 'P0001';
    END IF;
    PERFORM 1 FROM spare_parts WHERE id = OLD.part_id FOR UPDATE;

    refcol := CASE TG_TABLE_NAME WHEN 'fault_pending_parts' THEN 'fault_id'
                                 WHEN 'ticket_pending_parts' THEN 'ticket_id'
                                 WHEN 'infrastructure_pending_parts' THEN 'infrastructure_id'
                                 ELSE 'task_id' END;
    ref := (to_jsonb(OLD) ->> refcol)::uuid;
    CASE TG_TABLE_NAME
        WHEN 'fault_pending_parts' THEN IF EXISTS (SELECT 1 FROM faults WHERE id = ref) THEN f := ref; END IF;
        WHEN 'ticket_pending_parts' THEN IF EXISTS (SELECT 1 FROM tickets WHERE id = ref) THEN t := ref; END IF;
        WHEN 'task_pending_parts' THEN IF EXISTS (SELECT 1 FROM tasks WHERE id = ref) THEN a := ref; END IF;
        WHEN 'infrastructure_pending_parts' THEN IF EXISTS (SELECT 1 FROM infrastructure WHERE id = ref) THEN i := ref; END IF;
        ELSE IF EXISTS (SELECT 1 FROM maintenance_tasks WHERE id = ref) THEN m := ref; END IF;
    END CASE;

    uid := COALESCE(NULLIF(current_setting('pdh.user_id', true), '')::uuid, OLD.created_by);

    SELECT qty INTO cur FROM spare_part_stock
     WHERE part_id = OLD.part_id AND storage_node_id = OLD.storage_node_id FOR UPDATE;
    cur := COALESCE(cur, 0);
    INSERT INTO spare_part_stock (part_id, storage_node_id, qty, updated_at)
    VALUES (OLD.part_id, OLD.storage_node_id, cur + back, NOW())
    ON CONFLICT (part_id, storage_node_id) DO UPDATE SET qty = EXCLUDED.qty, updated_at = NOW();

    INSERT INTO stock_movements (id, part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes,
                                 created_by, fault_id, ticket_id, task_id, maintenance_task_id, infrastructure_id, reservation_id)
    VALUES (gen_random_uuid(), OLD.part_id, 'unreserve', back, cur, cur + back, OLD.storage_node_id,
            'Rückbuchung Reservierung',
            CASE WHEN COALESCE(f, t, a, m, i) IS NULL THEN 'Vorgang gelöscht' ELSE '' END,
            uid, f, t, a, m, i, OLD.id);

    UPDATE spare_parts SET stock_qty = COALESCE((SELECT SUM(qty) FROM spare_part_stock WHERE part_id = OLD.part_id), 0),
                           updated_at = NOW()
     WHERE id = OLD.part_id;

    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
