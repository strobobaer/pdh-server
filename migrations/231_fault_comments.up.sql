-- 231_fault_comments.up.sql
-- Kommentare an der Störmeldung (Entwurf 3.7).
--
-- Bis hier hatte nur das Ticket Kommentare. Damit Kommentare aus dem
-- Fremdsystem auch an der Störmeldung erscheinen – und Rückmeldungen von dort
-- wieder hinausgehen –, bekommt die Störmeldung dieselbe Einrichtung wie das
-- Ticket: eine eigene Tabelle und einen Auslöser, der neue Kommentare in die
-- Warteliste des Abgleichs stellt.
--
-- Nur hinzufügend. Kein neues Recht (wer eine Störmeldung sieht, darf sie
-- kommentieren – wie beim Ticket).

CREATE TABLE IF NOT EXISTS fault_comments (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    fault_id   UUID NOT NULL REFERENCES faults(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id),
    text       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_fault_comments_fault ON fault_comments (fault_id, created_at);

-- Auslöser: ein neuer Kommentar geht in die Warteliste (wie bei ticket_comments,
-- Migration 158). Eigene Funktion, weil pdh_sync_enqueue die Spalte ticket_id
-- liest und Migrationen nicht mehr geändert werden.
-- pdh.sync_origin = '1' verhindert, dass ein vom Abgleich selbst eingelesener
-- Kommentar wieder hinausgeschrieben wird.
CREATE OR REPLACE FUNCTION pdh_sync_fault_comment() RETURNS trigger AS $$
BEGIN
    IF current_setting('pdh.sync_origin', true) = '1' THEN
        RETURN NEW;
    END IF;
    -- Normalfall: keine Verknüpfung, nichts weiter zu tun.
    IF NOT EXISTS (SELECT 1 FROM sync_links WHERE ref_type = 'fault' AND ref_id = NEW.fault_id) THEN
        RETURN NEW;
    END IF;
    BEGIN
        INSERT INTO sync_outbox (link_id, kind, payload)
        SELECT l.id, 'comment', jsonb_build_object(
                   'text', NEW.text,
                   'user_id', NEW.user_id,
                   'created_at', NEW.created_at)
          FROM sync_links l
         WHERE l.ref_type = 'fault' AND l.ref_id = NEW.fault_id;
    EXCEPTION WHEN OTHERS THEN
        -- Das Speichern einer Störmeldung darf nie am Abgleich scheitern.
        RAISE WARNING 'pdh_sync_fault_comment: % (%)', SQLERRM, SQLSTATE;
    END;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_sync_fault_comments ON fault_comments;
CREATE TRIGGER trg_pdh_sync_fault_comments AFTER INSERT ON fault_comments
    FOR EACH ROW EXECUTE FUNCTION pdh_sync_fault_comment();
