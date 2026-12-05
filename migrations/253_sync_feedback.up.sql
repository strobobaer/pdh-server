-- 253_sync_feedback.up.sql
-- Abgleich: Beenden und Maßnahmen ins Fremdsystem zurückmelden (0.82.109, Entwurf
-- docs/superpowers/specs/2026-12-04-abgleich-rueckmeldung-design.md, Teil A).
--
--   1. Angaben am Profil (feedback), seit wann sie eingeschaltet sind (feedback_from),
--      und an der Verknüpfung, was dort zurückgemeldet wurde (close_state).
--   2. Warteliste: neue Arten close (im PDH beendet) und reopen (wieder geöffnet).
--   3. Auslöser für Beenden und Wiederöffnen an Tickets, Störungen, Rüstzeiten, Ordnung &
--      Sauberkeit und Stillständen sowie für neue Maßnahmen an Tickets und Störungen.
--
-- Optionales Merkmal: Ohne gespeicherten und eingeschalteten Schritt „Rückmeldung“ ist
-- feedback_from leer, die Auslöser tun nichts und am Abgleich ändert sich nichts. Kein
-- neues Recht (Einrichten mit sync.edit am Profil).

-- feedback NULL = der Schritt wurde nie gespeichert. feedback_from ist gesetzt, solange
-- Beenden oder Maßnahmen eingeschaltet sind; vorher Erledigtes geht nie hinaus.
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS feedback      jsonb;
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS feedback_from timestamptz;
-- NULL = nie zurückgemeldet.
ALTER TABLE sync_links    ADD COLUMN IF NOT EXISTS close_state   jsonb;

-- NOT VALID: der Bestand erfüllt die alte, engere Regel und wird nicht neu gelesen.
ALTER TABLE sync_outbox DROP CONSTRAINT IF EXISTS sync_outbox_kind_check;
ALTER TABLE sync_outbox ADD CONSTRAINT sync_outbox_kind_check
  CHECK (kind IN ('update', 'comment', 'close', 'reopen')) NOT VALID;

-- ── Beendet und wieder geöffnet ──────────────────────────────────────────
-- AFTER UPDATE, Argument ist die Art: ticket, fault, setup (Rüstzeit und Ordnung &
-- Sauberkeit, die Art steht in kind) oder downtime. Den Übergang zeigt closed_seen_at:
-- Die BEFORE-Auslöser aus Migration 251 setzen die Spalte beim Erledigen und leeren sie
-- beim Wiederöffnen; ein anderes Enddatum, resolved → closed und das Archivieren lassen
-- sie stehen. Die Bedingung steht am Auslöser (WHEN) – andere Änderungen kosten nichts.
--
-- Je Verknüpfung, an deren Profil „Beenden zurückmelden“ eingeschaltet ist, entsteht ein
-- Eintrag. Nie hinaus geht, was der Abgleich selbst setzt (pdh.sync_origin = '1'), und eine
-- Rüstzeit, die die Überwachung nach der Höchstdauer auf „Störung“ stellt.
--
-- payload.closed_seen_at: wann der Vorgang im PDH erledigt wurde; beim Wiederöffnen der
-- Abschluss, der damit aufgehoben ist.
-- Fünf Sekunden Wartezeit: der Verlaufseintrag mit der Person entsteht teils erst danach.
--
-- Das Speichern eines Vorgangs darf nie am Abgleich scheitern: Die ganze Arbeit des
-- Auslösers – auch die erste Abfrage „verknüpft und eingeschaltet“ (eine Indexabfrage über
-- idx_sync_links_ref) – steht im Block mit EXCEPTION WHEN OTHERS. Ein Fehler wird als
-- Warnung gemeldet, der Vorgang wird trotzdem gespeichert.
CREATE OR REPLACE FUNCTION pdh_sync_feedback_state() RETURNS trigger AS $$
DECLARE
    rtype TEXT := TG_ARGV[0];
BEGIN
    IF current_setting('pdh.sync_origin', true) = '1' THEN
        RETURN NEW;
    END IF;
    IF rtype = 'setup' THEN
        IF NEW.status = 'fault' THEN
            RETURN NEW;
        END IF;
        rtype := NEW.kind;
    END IF;

    BEGIN
        -- Normalfall: nicht verknüpft oder nicht eingeschaltet, nichts weiter zu tun.
        IF NOT EXISTS (SELECT 1 FROM sync_links l JOIN sync_profiles p ON p.id = l.profile_id
                        WHERE l.ref_type = rtype AND l.ref_id = NEW.id
                          AND p.feedback_from IS NOT NULL AND p.feedback->>'close' = 'true') THEN
            RETURN NEW;
        END IF;
        INSERT INTO sync_outbox (link_id, kind, payload, next_try_at)
        SELECT l.id, CASE WHEN NEW.closed_seen_at IS NULL THEN 'reopen' ELSE 'close' END,
               jsonb_build_object('closed_seen_at', COALESCE(NEW.closed_seen_at, OLD.closed_seen_at)),
               now() + interval '5 seconds'
          FROM sync_links l JOIN sync_profiles p ON p.id = l.profile_id
         WHERE l.ref_type = rtype AND l.ref_id = NEW.id
           AND p.feedback_from IS NOT NULL AND p.feedback->>'close' = 'true';
    EXCEPTION WHEN OTHERS THEN
        RAISE WARNING 'pdh_sync_feedback_state: % (%)', SQLERRM, SQLSTATE;
    END;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Der Name sortiert hinter trg_pdh_sync_…: Auslöser laufen nach Namen. So steht die
-- Feldänderung (update) vor dem Beenden in der Warteliste, die je Verknüpfung der Reihe nach
-- arbeitet, und wartet nicht dessen fünf Sekunden mit.
DROP TRIGGER IF EXISTS trg_pdh_syncback ON tickets;
CREATE TRIGGER trg_pdh_syncback AFTER UPDATE ON tickets
    FOR EACH ROW WHEN ((OLD.closed_seen_at IS NULL) <> (NEW.closed_seen_at IS NULL))
    EXECUTE FUNCTION pdh_sync_feedback_state('ticket');
DROP TRIGGER IF EXISTS trg_pdh_syncback ON faults;
CREATE TRIGGER trg_pdh_syncback AFTER UPDATE ON faults
    FOR EACH ROW WHEN ((OLD.closed_seen_at IS NULL) <> (NEW.closed_seen_at IS NULL))
    EXECUTE FUNCTION pdh_sync_feedback_state('fault');
DROP TRIGGER IF EXISTS trg_pdh_syncback ON setup_times;
CREATE TRIGGER trg_pdh_syncback AFTER UPDATE ON setup_times
    FOR EACH ROW WHEN ((OLD.closed_seen_at IS NULL) <> (NEW.closed_seen_at IS NULL))
    EXECUTE FUNCTION pdh_sync_feedback_state('setup');
DROP TRIGGER IF EXISTS trg_pdh_syncback ON downtimes;
CREATE TRIGGER trg_pdh_syncback AFTER UPDATE ON downtimes
    FOR EACH ROW WHEN ((OLD.closed_seen_at IS NULL) <> (NEW.closed_seen_at IS NULL))
    EXECUTE FUNCTION pdh_sync_feedback_state('downtime');

-- ── Maßnahmen ────────────────────────────────────────────────────────────
-- AFTER INSERT auf ticket_actions und fault_actions, Argument ist die Art. Eine neue Maßnahme
-- geht wie ein Kommentar in die Warteliste, gekennzeichnet mit action = true. Dieselben fünf
-- Sekunden Wartezeit: So steht ein Abschluss aus demselben Assistenten schon in der
-- Warteliste, bevor die Maßnahme hinausgeht.
CREATE OR REPLACE FUNCTION pdh_sync_feedback_action() RETURNS trigger AS $$
DECLARE
    rid UUID;
BEGIN
    IF current_setting('pdh.sync_origin', true) = '1' THEN
        RETURN NEW;
    END IF;
    IF TG_ARGV[0] = 'ticket' THEN
        rid := NEW.ticket_id;
    ELSE
        rid := NEW.fault_id;
    END IF;

    BEGIN
        -- Normalfall: nicht verknüpft oder nicht eingeschaltet, nichts weiter zu tun.
        IF NOT EXISTS (SELECT 1 FROM sync_links l JOIN sync_profiles p ON p.id = l.profile_id
                        WHERE l.ref_type = TG_ARGV[0] AND l.ref_id = rid
                          AND p.feedback_from IS NOT NULL AND p.feedback->>'actions' = 'true') THEN
            RETURN NEW;
        END IF;
        INSERT INTO sync_outbox (link_id, kind, payload, next_try_at)
        SELECT l.id, 'comment', jsonb_build_object(
                   'text', NEW.description,
                   'user_id', NEW.created_by,
                   'created_at', NEW.created_at,
                   'action', true),
               now() + interval '5 seconds'
          FROM sync_links l JOIN sync_profiles p ON p.id = l.profile_id
         WHERE l.ref_type = TG_ARGV[0] AND l.ref_id = rid
           AND p.feedback_from IS NOT NULL AND p.feedback->>'actions' = 'true';
    EXCEPTION WHEN OTHERS THEN
        RAISE WARNING 'pdh_sync_feedback_action: % (%)', SQLERRM, SQLSTATE;
    END;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_syncback ON ticket_actions;
CREATE TRIGGER trg_pdh_syncback AFTER INSERT ON ticket_actions
    FOR EACH ROW EXECUTE FUNCTION pdh_sync_feedback_action('ticket');
DROP TRIGGER IF EXISTS trg_pdh_syncback ON fault_actions;
CREATE TRIGGER trg_pdh_syncback AFTER INSERT ON fault_actions
    FOR EACH ROW EXECUTE FUNCTION pdh_sync_feedback_action('fault');
