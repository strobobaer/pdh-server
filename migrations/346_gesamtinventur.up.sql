-- 346_gesamtinventur.up.sql
-- Gesamtinventur: eine Klammer mit einem Teil je Abteilung, Stichprobe (blinde Prüfung),
-- Stichtag, Vollständigkeit, nächster Termin. Entwurf
-- docs/superpowers/specs/2026-12-14-gesamtinventur-design.md.
-- Ein Teil ist eine Inventur wie bisher (inventory_sessions); die Klammer kommt nur dazu.
-- Nur hinzufügend und wiederholbar (IF NOT EXISTS); ältere Server ignorieren die neuen Tabellen.

CREATE SEQUENCE IF NOT EXISTS inventory_campaign_seq;

CREATE TABLE IF NOT EXISTS inventory_campaigns (
    id              uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    number          text NOT NULL UNIQUE,
    title           text NOT NULL,
    stichtag        date NOT NULL,
    value_threshold numeric(12,2) NOT NULL DEFAULT 0 CHECK (value_threshold >= 0),
    sample_pct      numeric(5,2) NOT NULL DEFAULT 10 CHECK (sample_pct >= 0 AND sample_pct <= 100),
    status          text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'finished')),
    created_by      uuid NOT NULL REFERENCES users(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_by     uuid REFERENCES users(id),
    finished_at     timestamptz,
    next_due        date,
    remind_days     integer NOT NULL DEFAULT 30 CHECK (remind_days >= 0 AND remind_days <= 365),
    remind_sent_at  timestamptz,
    incomplete      boolean NOT NULL DEFAULT false,
    report          jsonb,
    report_sha256   text
);

-- Ein Teil je Abteilung (department_id NULL = „ohne Abteilung“). dept_name und die Orte
-- (inventory_campaign_part_nodes) sind der beim Anlegen festgehaltene Zuschnitt.
CREATE TABLE IF NOT EXISTS inventory_campaign_parts (
    id            uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    campaign_id   uuid NOT NULL REFERENCES inventory_campaigns(id) ON DELETE RESTRICT,
    department_id uuid REFERENCES departments(id) ON DELETE SET NULL,
    dept_name     text NOT NULL,
    status        text NOT NULL DEFAULT 'planned'
                  CHECK (status IN ('planned', 'counting', 'submitted', 'booked', 'skipped')),
    start_reason  text,
    skip_reason   text,
    skipped_by    uuid REFERENCES users(id),
    skipped_at    timestamptz,
    started_by    uuid REFERENCES users(id),
    started_at    timestamptz,
    submitted_by  uuid REFERENCES users(id),
    submitted_at  timestamptz,
    returned_count integer NOT NULL DEFAULT 0,
    drawn_at      timestamptz,
    draw_threshold numeric(12,2),
    draw_pct      numeric(5,2),
    draw_base     integer,
    off_window    boolean NOT NULL DEFAULT false,
    note          text
);
CREATE INDEX IF NOT EXISTS idx_inv_campaign_parts_campaign ON inventory_campaign_parts (campaign_id);

CREATE TABLE IF NOT EXISTS inventory_campaign_part_nodes (
    part_id uuid NOT NULL REFERENCES inventory_campaign_parts(id) ON DELETE RESTRICT,
    node_id uuid NOT NULL REFERENCES storage_nodes(id) ON DELETE RESTRICT,
    PRIMARY KEY (part_id, node_id)
);
CREATE INDEX IF NOT EXISTS idx_inv_campaign_part_nodes_node ON inventory_campaign_part_nodes (node_id);

-- Die Inventur (Sitzung) eines Teils; ein abgebrochener Teil bekommt später eine neue.
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS campaign_part_id uuid REFERENCES inventory_campaign_parts(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS idx_inv_sessions_campaign_part ON inventory_sessions (campaign_part_id) WHERE campaign_part_id IS NOT NULL;

-- Stichprobe: gezogene Positionen mit festgeschriebenem Wert; die Prüfmenge steht getrennt.
CREATE TABLE IF NOT EXISTS inventory_campaign_samples (
    id           uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    part_id      uuid NOT NULL REFERENCES inventory_campaign_parts(id) ON DELETE RESTRICT,
    item_id      uuid NOT NULL REFERENCES inventory_session_items(id) ON DELETE RESTRICT,
    manual       boolean NOT NULL DEFAULT false,
    drawn_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
    drawn_by     uuid REFERENCES users(id),
    qty_expected numeric(12,3) NOT NULL DEFAULT 0,
    qty_counted  numeric(12,3) NOT NULL DEFAULT 0,
    unit_price   numeric(12,4),
    value        numeric(14,2) NOT NULL DEFAULT 0,
    review_qty   numeric(12,3),
    reviewed_by  uuid REFERENCES users(id),
    reviewed_at  timestamptz,
    UNIQUE (part_id, item_id)
);
CREATE INDEX IF NOT EXISTS idx_inv_campaign_samples_part ON inventory_campaign_samples (part_id);

-- Verlauf (nur fortschreibbar): Anlegen, Einstellungen, Start, Abgeben, Ziehung, Prüfen,
-- Zurückgeben, Auslassen, Beenden, Termin.
CREATE TABLE IF NOT EXISTS inventory_campaign_events (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    campaign_id uuid NOT NULL REFERENCES inventory_campaigns(id) ON DELETE RESTRICT,
    part_id     uuid REFERENCES inventory_campaign_parts(id) ON DELETE RESTRICT,
    kind        text NOT NULL,
    user_id     uuid REFERENCES users(id),
    created_at  timestamptz NOT NULL DEFAULT clock_timestamp(),
    reason      text,
    details     jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX IF NOT EXISTS idx_inv_campaign_events_campaign ON inventory_campaign_events (campaign_id, created_at);

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_frozen_append_campaign_events') THEN
        CREATE TRIGGER trg_pdh_frozen_append_campaign_events BEFORE UPDATE OR DELETE ON inventory_campaign_events
            FOR EACH ROW EXECUTE FUNCTION pdh_append_only();
    END IF;
END $$;

-- Prüfmengen des Inventurprüfers stehen als Zähleintrag mit eigener Herkunft im Nachweis
-- (die Zählenden-Bestätigung ignoriert sie).
ALTER TABLE inventory_count_entries DROP CONSTRAINT IF EXISTS inventory_count_entries_source_check;
ALTER TABLE inventory_count_entries ADD CONSTRAINT inventory_count_entries_source_check
    CHECK (source IN ('page', 'window', 'api', 'legacy', 'review'));

-- Die Buchungssperre nimmt je Ort die nächstliegende Inventur. Teile einer Gesamtinventur
-- führen alle ihre Orte (auch Unterorte) einzeln auf und sperren deshalb nur diese – ein
-- Unterort einer anderen Abteilung bleibt frei, bis deren Teil gestartet ist.
CREATE OR REPLACE FUNCTION pdh_open_stocktake_for(node uuid) RETURNS uuid AS $$
    WITH RECURSIVE chain AS (
        SELECT sn.id, sn.parent_id, 0 AS d FROM storage_nodes sn WHERE sn.id = node
        UNION ALL
        SELECT p.id, p.parent_id, c.d + 1 FROM chain c JOIN storage_nodes p ON p.id = c.parent_id WHERE c.d < 50
    )
    SELECT s.id
      FROM chain c
      JOIN inventory_session_nodes n ON n.node_id = c.id
      JOIN inventory_sessions s ON s.id = n.session_id
     WHERE s.status::text = 'open' AND (c.d = 0 OR s.campaign_part_id IS NULL)
     ORDER BY c.d, s.created_at, s.id
     LIMIT 1
$$ LANGUAGE sql STABLE;

-- Recht „Inventur prüfen“ (Abteilungsebene): zunächst Administrator und Lager-Administratoren
-- mit derselben Abteilungsebene – nur beim ersten Anlegen.
DO $$
DECLARE pid uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('inventory.review', 'Lager: Gesamtinventur anlegen, Stichprobe prüfen und beenden', 'Lager')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT rp.role_id, pid, rp.department_id
      FROM role_permissions rp
      JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.admin'
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, pid FROM roles r WHERE r.key = 'admin'
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT up.user_id, pid, up.granted, up.department_id
      FROM user_permissions up
      JOIN permissions o ON o.id = up.permission_id AND o.key = 'inventory.admin'
     WHERE up.granted
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;

-- ── Unveränderlich nach dem Beenden ──────────────────────────────────────────────────────────────
-- Eine beendete Gesamtinventur (Bericht, Prüfsumme, Stichtag, Teile, Stichprobe, Orte) ändert niemand mehr
-- und löscht niemand. Nur die Erinnerung (remind_sent_at) darf noch gesetzt werden.
CREATE OR REPLACE FUNCTION pdh_frozen_campaigns() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.status = 'finished' THEN
            RAISE EXCEPTION 'Eine beendete Gesamtinventur ist festgeschrieben und kann nicht gelöscht werden.' USING ERRCODE = 'P0001';
        END IF;
        RETURN OLD;
    END IF;
    IF OLD.status = 'finished' AND (to_jsonb(OLD) - 'remind_sent_at') IS DISTINCT FROM (to_jsonb(NEW) - 'remind_sent_at') THEN
        RAISE EXCEPTION 'Eine beendete Gesamtinventur ist festgeschrieben und kann nicht geändert werden.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION pdh_frozen_campaign_children() RETURNS trigger AS $$
DECLARE
    cid uuid;
    st  text;
BEGIN
    IF TG_TABLE_NAME = 'inventory_campaign_parts' THEN
        cid := COALESCE(NEW.campaign_id, OLD.campaign_id);
    ELSE
        SELECT p.campaign_id INTO cid FROM inventory_campaign_parts p WHERE p.id = COALESCE(NEW.part_id, OLD.part_id);
    END IF;
    SELECT c.status INTO st FROM inventory_campaigns c WHERE c.id = cid;
    IF st = 'finished' THEN
        RAISE EXCEPTION 'Die Gesamtinventur ist beendet – ihre Teile, Orte und Stichproben sind festgeschrieben.' USING ERRCODE = 'P0001';
    END IF;
    RETURN COALESCE(NEW, OLD);
END;
$$ LANGUAGE plpgsql;

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_frozen_campaigns') THEN
        CREATE TRIGGER trg_pdh_frozen_campaigns BEFORE UPDATE OR DELETE ON inventory_campaigns
            FOR EACH ROW EXECUTE FUNCTION pdh_frozen_campaigns();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_frozen_campaign_parts') THEN
        CREATE TRIGGER trg_pdh_frozen_campaign_parts BEFORE INSERT OR UPDATE OR DELETE ON inventory_campaign_parts
            FOR EACH ROW EXECUTE FUNCTION pdh_frozen_campaign_children();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_frozen_campaign_part_nodes') THEN
        CREATE TRIGGER trg_pdh_frozen_campaign_part_nodes BEFORE INSERT OR UPDATE OR DELETE ON inventory_campaign_part_nodes
            FOR EACH ROW EXECUTE FUNCTION pdh_frozen_campaign_children();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_frozen_campaign_samples') THEN
        CREATE TRIGGER trg_pdh_frozen_campaign_samples BEFORE INSERT OR UPDATE OR DELETE ON inventory_campaign_samples
            FOR EACH ROW EXECUTE FUNCTION pdh_frozen_campaign_children();
    END IF;
END $$;

-- ── Keine neuen Lagerorte unter einem Ort einer laufenden Gesamtinventur ─────────────────────────
-- Die Teile sperren ihre Orte einzeln; ein neuer Unterort wäre nicht gesperrt und fehlte im Zuschnitt.
CREATE OR REPLACE FUNCTION pdh_campaign_node_guard() RETURNS trigger AS $$
BEGIN
    IF NEW.parent_id IS NULL OR (TG_OP = 'UPDATE' AND NEW.parent_id IS NOT DISTINCT FROM OLD.parent_id) THEN
        RETURN NEW;
    END IF;
    IF EXISTS (
        WITH RECURSIVE up(id, depth) AS (
            SELECT NEW.parent_id, 0
            UNION ALL SELECT n.parent_id, up.depth + 1 FROM storage_nodes n JOIN up ON n.id = up.id WHERE n.parent_id IS NOT NULL AND up.depth < 64)
        SELECT 1 FROM up JOIN inventory_session_nodes sn ON sn.node_id = up.id
        JOIN inventory_sessions s ON s.id = sn.session_id AND s.status::text = 'open' AND s.campaign_part_id IS NOT NULL) THEN
        RAISE EXCEPTION 'Hier läuft eine Gesamtinventur. Neue Lagerorte gibt es erst nach dem Buchen oder Abbrechen dieser Inventur.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_campaign_node_guard') THEN
        CREATE TRIGGER trg_pdh_campaign_node_guard BEFORE INSERT OR UPDATE OF parent_id ON storage_nodes
            FOR EACH ROW EXECUTE FUNCTION pdh_campaign_node_guard();
    END IF;
END $$;
