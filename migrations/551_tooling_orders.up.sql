-- 551_tooling_orders.up.sql
-- Werkzeugarchiv, Paket 3 (Entwurf 2026-12-28-werkzeugarchiv-design, Abschnitt 8): Schärfauftrag (intern, dahinter eine
-- normale Aufgabe) und Sendung an einen Schärfdienst (extern). Je Werkzeug ein Posten mit Ergebnis. Der Verlauf in
-- tooling_events bleibt die Buchung; der Posten zeigt nur auf Beginn und Ende. Nur hinzufügend.

CREATE SEQUENCE IF NOT EXISTS tooling_order_number_seq START 1;

-- Nummer SA-00001 …: mindestens fünf Stellen, ab 100000 mehr (nie abschneiden).
CREATE OR REPLACE FUNCTION tooling_next_order_number() RETURNS TEXT AS $$
    SELECT 'SA-' || lpad(n::text, greatest(5, length(n::text)), '0') FROM (SELECT nextval('tooling_order_number_seq') AS n) s
$$ LANGUAGE sql;

CREATE TABLE IF NOT EXISTS tooling_orders (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    number       TEXT NOT NULL UNIQUE DEFAULT tooling_next_order_number(),
    external     BOOLEAN NOT NULL DEFAULT false,
    task_id      UUID REFERENCES tasks(id) ON DELETE SET NULL,             -- nur intern; leer = Aufgabe gelöscht
    partner_id   UUID REFERENCES business_partners(id) ON DELETE SET NULL, -- nur extern: Schärfdienst
    sent_at      TIMESTAMPTZ NOT NULL,                                     -- Beginn bzw. Versand
    expected_on  DATE,                                                     -- erwartete Rückkehr
    tracking_no  VARCHAR(120) NOT NULL DEFAULT '',
    note         TEXT NOT NULL DEFAULT '',
    auto         BOOLEAN NOT NULL DEFAULT false,                           -- von selbst angelegt („ab n wartenden“)
    overdue_for  DATE,                                                     -- überfällige Rückkehr gemeldet für diesen Tag
    cancelled_at TIMESTAMPTZ,                                              -- alle Werkzeuge zurückgenommen oder Aufgabe gelöscht
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (external OR (partner_id IS NULL AND expected_on IS NULL)),
    CHECK (NOT external OR task_id IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_orders_task_uq ON tooling_orders (task_id) WHERE task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_orders_partner ON tooling_orders (partner_id) WHERE partner_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS tooling_order_items (
    order_id       UUID NOT NULL REFERENCES tooling_orders(id) ON DELETE CASCADE,
    item_id        UUID NOT NULL REFERENCES tooling_items(id) ON DELETE RESTRICT,
    start_event_id UUID NOT NULL REFERENCES tooling_events(id) ON DELETE CASCADE,
    end_event_id   UUID REFERENCES tooling_events(id) ON DELETE SET NULL,
    -- undone = Beginn zurückgenommen, cancelled = Aufgabe gelöscht
    result         VARCHAR(12) NOT NULL DEFAULT 'open' CHECK (result IN ('open', 'sharpened', 'blunt', 'retired', 'undone', 'cancelled')),
    PRIMARY KEY (order_id, item_id)
);
-- Je Werkzeug höchstens ein offener Auftrag – auch bei gleichzeitigem Anlegen.
CREATE UNIQUE INDEX IF NOT EXISTS tooling_order_items_open_uq ON tooling_order_items (item_id) WHERE result = 'open';
CREATE INDEX IF NOT EXISTS idx_tooling_order_items_item ON tooling_order_items (item_id);
CREATE INDEX IF NOT EXISTS idx_tooling_order_items_start ON tooling_order_items (start_event_id);
CREATE INDEX IF NOT EXISTS idx_tooling_order_items_end ON tooling_order_items (end_event_id) WHERE end_event_id IS NOT NULL;

-- Neuer Schritt: „Schärfauftrag gelöscht“ (Werkzeug wartet wieder).
ALTER TABLE tooling_events DROP CONSTRAINT IF EXISTS tooling_events_action_check;
ALTER TABLE tooling_events ADD CONSTRAINT tooling_events_action_check CHECK (action IN ('create', 'mount', 'unmount', 'to_stock', 'to_waiting',
    'sharpen_start', 'send', 'sharpened', 'back_blunt', 'propose', 'decline', 'retire', 'order_cancel'));

-- Je Art: ab so vielen wartenden Werkzeugen entsteht der Schärfauftrag von selbst (leer = nur von Hand).
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS auto_order_from INTEGER CHECK (auto_order_from BETWEEN 1 AND 500);

-- Kennzeichen „Schärfdienst“; wer im Verlauf schon als Schärfdienst steht, bekommt es.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'business_partners' AND column_name = 'is_sharpening_service') THEN
        ALTER TABLE business_partners ADD COLUMN is_sharpening_service BOOLEAN NOT NULL DEFAULT false;
        UPDATE business_partners p SET is_sharpening_service = true
         WHERE EXISTS (SELECT 1 FROM tooling_events e WHERE e.partner_id = p.id AND e.action = 'sharpened' AND e.undone_at IS NULL);
    END IF;
END $$;

-- Erwartete Rückkehr: der Nachlauf der Arbeitstage prüft geänderte Sendungen (duedate, Art tooling_return).
DROP TRIGGER IF EXISTS trg_pdh_due_tooling_orders ON tooling_orders;
CREATE TRIGGER trg_pdh_due_tooling_orders AFTER INSERT OR UPDATE OF expected_on, cancelled_at ON tooling_orders
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'tooling_return');

-- Verweise der neuen Tabellen folgen beim Zusammenführen von Stammdaten
SELECT pdh_master_follow_install();
