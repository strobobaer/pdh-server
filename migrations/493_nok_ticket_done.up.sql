-- nOK am Bauteil wird mit dem Ticket erledigt (0.82.437).
--
-- infra_components: „OK bestätigt am … durch …“ samt Ticket (NULL = von Hand ohne Ticket).
-- infra_nok_tickets: je Meldung Erledigung, repariert/getauscht und Ursache (Statistik).
--
-- Der Auslöser auf tickets.status ist die EINE Stelle für alle Wege, die ein Ticket fertig melden
-- oder wieder öffnen (Assistent, Seite, Board, Sammelaktion, Leitstand, Terminal, App,
-- Schnittstelle, KI-Zugang, verknüpfte Vorgänge, Abgleich, Skripte). Angaben, die nur das Programm
-- kennt, kommen transaktionslokal mit: pdh.nok_actor (Person), pdh.nok_outcome (replaced),
-- pdh.nok_discard (1 = verworfen).

ALTER TABLE infra_components
    ADD COLUMN IF NOT EXISTS ok_at        TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS ok_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS ok_ticket_id UUID REFERENCES tickets(id) ON DELETE SET NULL,
    -- Zeitpunkt der letzten Meldung: wird deren Ticket gelöscht, gilt kein älteres an seiner Stelle.
    ADD COLUMN IF NOT EXISTS nok_reported_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_infra_components_ok_ticket ON infra_components (ok_ticket_id) WHERE ok_ticket_id IS NOT NULL;

ALTER TABLE infra_nok_tickets
    ADD COLUMN IF NOT EXISTS done_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS done_by UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS outcome VARCHAR(12) NOT NULL DEFAULT '' CHECK (outcome IN ('', 'repaired', 'replaced', 'discarded')),
    ADD COLUMN IF NOT EXISTS cause   TEXT NOT NULL DEFAULT '';

CREATE OR REPLACE FUNCTION pdh_nok_reported() RETURNS trigger AS $$
BEGIN
    UPDATE infra_components SET nok_reported_at = NEW.created_at
        WHERE infrastructure_id = NEW.infrastructure_id AND kind = NEW.kind AND position = NEW.position;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_nok_reported ON infra_nok_tickets;
CREATE TRIGGER trg_pdh_nok_reported AFTER INSERT ON infra_nok_tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_nok_reported();

UPDATE infra_components c SET nok_reported_at = (SELECT max(n.created_at) FROM infra_nok_tickets n
        WHERE n.infrastructure_id = c.infrastructure_id AND n.kind = c.kind AND n.position = c.position)
 WHERE c.nok_reported_at IS NULL;

-- Bestand: nur sicher Ableitbares (Zeitpunkt der Erledigung, verworfen). Die Bauteile selbst
-- bleiben, wie sie sind – rote zeigen „Ticket erledigt, bitte bestätigen“.
UPDATE infra_nok_tickets n SET done_at = t.resolved_at,
       outcome = CASE WHEN t.resolution LIKE '%Verworfen: %' THEN 'discarded' ELSE '' END
  FROM tickets t
 WHERE t.id = n.ticket_id AND t.status::text IN ('resolved', 'closed') AND n.done_at IS NULL;

CREATE OR REPLACE FUNCTION pdh_nok_component_sync() RETURNS trigger AS $$
DECLARE
    was_done BOOLEAN := OLD.status::text IN ('resolved', 'closed');
    is_done  BOOLEAN := NEW.status::text IN ('resolved', 'closed');
    n        infra_nok_tickets%ROWTYPE;
    c        infra_components%ROWTYPE;
    actor    UUID;
    result   TEXT := '';
    place    TEXT;
    grp      TEXT;
    note     TEXT;
BEGIN
    IF was_done = is_done THEN
        RETURN NULL; -- gelöst → geschlossen wirkt nicht noch einmal
    END IF;
    SELECT * INTO n FROM infra_nok_tickets WHERE ticket_id = NEW.id;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    -- Kein Abfangen von Fehlern: Ticket und Bauteil ändern sich gemeinsam oder gar nicht.
    SELECT id INTO actor FROM users WHERE id::text = current_setting('pdh.nok_actor', true);
    IF is_done THEN
        IF current_setting('pdh.nok_discard', true) = '1' THEN
            result := 'discarded';
        ELSIF n.kind <> '' THEN
            result := CASE WHEN current_setting('pdh.nok_outcome', true) = 'replaced' THEN 'replaced' ELSE 'repaired' END;
        END IF;
        UPDATE infra_nok_tickets SET done_at = now(), done_by = actor, outcome = result WHERE ticket_id = NEW.id;
    ELSE
        UPDATE infra_nok_tickets SET done_at = NULL, done_by = NULL, outcome = '' WHERE ticket_id = NEW.id;
    END IF;
    -- Meldung an der Anlage selbst: die Karte richtet sich allein nach dem Ticket.
    IF n.kind = '' OR result = 'discarded' THEN
        RETURN NULL;
    END IF;

    -- Reihenfolge wie im Programm: Ticket → Stelle → Bauteil.
    PERFORM pg_advisory_xact_lock(hashtext('nok:' || n.infrastructure_id::text || ':' || n.kind || ':' || n.position::text));
    IF NOT EXISTS (SELECT 1 FROM infrastructure WHERE id = n.infrastructure_id AND type::text = 'drying_chamber') THEN
        RETURN NULL;
    END IF;
    place := CASE n.kind WHEN 'motor' THEN 'Motor' WHEN 'flap_motor' THEN 'Klappenmotor' WHEN 'heating_valve' THEN 'Stellventil'
        WHEN 'heating_pump' THEN 'Heizungspumpe' WHEN 'door_roller' THEN 'Torrolle' WHEN 'door_seal' THEN 'Tordichtung' ELSE n.kind END
        || ' ' || n.position::text;
    grp := CASE n.kind WHEN 'motor' THEN 'Motoren' WHEN 'flap_motor' THEN 'Klappenmotoren' WHEN 'heating_valve' THEN 'Heizungsstellventile'
        WHEN 'heating_pump' THEN 'Heizungspumpen' WHEN 'door_roller' THEN 'Torrollen' WHEN 'door_seal' THEN 'Tordichtungen' ELSE n.kind END;
    SELECT * INTO c FROM infra_components
        WHERE infrastructure_id = n.infrastructure_id AND kind = n.kind AND position = n.position FOR UPDATE;
    IF NOT FOUND THEN
        RETURN NULL; -- Anzahl inzwischen verringert
    END IF;

    IF is_done THEN
        -- Ticket an eine fremde Anlage verschoben: nichts raten, der Hinweis fragt nach.
        IF NEW.infrastructure_id IS NOT NULL AND NOT EXISTS (
            WITH RECURSIVE up(id, parent_id, depth) AS (
                SELECT id, parent_id, 1 FROM infrastructure WHERE id = NEW.infrastructure_id
                UNION ALL
                SELECT i.id, i.parent_id, up.depth + 1 FROM infrastructure i JOIN up ON i.id = up.parent_id WHERE up.depth < 30)
            SELECT 1 FROM up WHERE id = n.infrastructure_id) THEN
            RETURN NULL;
        END IF;
        -- Für die Stelle ist eine neuere Meldung offen: die gilt.
        IF EXISTS (SELECT 1 FROM infra_nok_tickets x JOIN tickets t ON t.id = x.ticket_id
                WHERE x.infrastructure_id = n.infrastructure_id AND x.kind = n.kind AND x.position = n.position
                  AND x.ticket_id <> n.ticket_id AND x.created_at > n.created_at
                  AND t.status::text IN ('open', 'in_progress', 'pending') AND t.archived_at IS NULL) THEN
            RETURN NULL;
        END IF;
        IF c.cause <> '' THEN
            UPDATE infra_nok_tickets SET cause = c.cause WHERE ticket_id = NEW.id AND cause = '';
        END IF;
        IF NOT c.nok AND result <> 'replaced' THEN
            RETURN NULL; -- schon von Hand bestätigt
        END IF;
        UPDATE infra_components SET
            nok = false,
            cause = CASE WHEN c.nok THEN '' ELSE cause END,
            last_change = CASE WHEN result = 'replaced' THEN (now() AT TIME ZONE 'Europe/Berlin')::date ELSE last_change END,
            ok_at = CASE WHEN c.nok THEN now() ELSE ok_at END,
            ok_by = CASE WHEN c.nok THEN actor ELSE ok_by END,
            ok_ticket_id = CASE WHEN c.nok THEN NEW.id ELSE ok_ticket_id END,
            updated_by = actor, updated_at = now()
        WHERE id = c.id;
        note := place || CASE WHEN c.nok THEN ': OK bestätigt' ELSE ':' END
            || CASE WHEN result = 'replaced' THEN ' (Ticket erledigt, getauscht)' ELSE ' (Ticket erledigt, repariert)' END
            || CASE WHEN c.nok AND c.cause <> '' THEN ' – Ursache war: ' || c.cause ELSE '' END;
    ELSE
        -- Nur zurück, was genau dieses Ticket bestätigt hat: ein neueres Ticket oder ein
        -- Zustand von Hand hat ok_ticket_id überschrieben.
        IF c.nok OR c.ok_ticket_id IS DISTINCT FROM NEW.id THEN
            RETURN NULL;
        END IF;
        UPDATE infra_components SET nok = true, cause = CASE WHEN cause = '' THEN n.cause ELSE cause END,
            ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL, updated_by = actor, updated_at = now()
        WHERE id = c.id;
        -- Die Ursache steht wieder am Bauteil; beim nächsten Erledigen wird sie neu festgehalten.
        UPDATE infra_nok_tickets SET cause = '' WHERE ticket_id = NEW.id;
        note := place || ': wieder nOK (Ticket wieder geöffnet)';
    END IF;
    INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
        VALUES ('infrastructure', n.infrastructure_id, 'update', grp, note, actor, note);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_nok_component ON tickets;
CREATE TRIGGER trg_pdh_nok_component AFTER UPDATE OF status ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_nok_component_sync();
