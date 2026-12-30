-- 640_tooling_parts.up.sql
-- Werkzeugarchiv, Paket 5a (Entwurf 2026-12-28-werkzeugarchiv-design, Abschnitt 5): Kleinteile als Menge. Sie bleiben Ersatzteile
-- im Lager; „scharf / im Einsatz / stumpf / außer Haus“ sind Lagerorte. Jeder Schritt bucht das Lager in derselben Transaktion.
-- Nur hinzufügend: Vorhandene Werkzeuge, Einsätze und Lagerbuchungen bleiben unverändert.

-- Werkzeugart eines Ersatzteils (höchstens eine).
CREATE TABLE IF NOT EXISTS tooling_parts (
    part_id    UUID PRIMARY KEY REFERENCES spare_parts(id) ON DELETE CASCADE,
    kind_id    UUID NOT NULL REFERENCES tooling_kinds(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_tooling_parts_kind ON tooling_parts (kind_id);

-- Lagerorte mit Aufgabe, je Abteilung oder für alle (department_id leer). Alles ohne Aufgabe gilt als scharf.
CREATE TABLE IF NOT EXISTS tooling_stock_roles (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    department_id   UUID REFERENCES departments(id) ON DELETE CASCADE,
    role            VARCHAR(10) NOT NULL CHECK (role IN ('in_use', 'blunt', 'away')),
    storage_node_id UUID NOT NULL UNIQUE REFERENCES storage_nodes(id) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_stock_roles_uq ON tooling_stock_roles (COALESCE(department_id, '00000000-0000-0000-0000-000000000000'::uuid), role);

-- Aufgabe je Lagerort: die eigene, sonst die des nächsten übergeordneten Orts. Orte ohne Aufgabe fehlen.
CREATE OR REPLACE VIEW tooling_node_roles AS
WITH RECURSIVE t AS (
    SELECT r.storage_node_id AS id, r.role, r.department_id, 0 AS depth FROM tooling_stock_roles r
    UNION ALL
    SELECT c.id, t.role, t.department_id, t.depth + 1 FROM storage_nodes c JOIN t ON c.parent_id = t.id
     WHERE t.depth < 50 AND NOT EXISTS (SELECT 1 FROM tooling_stock_roles o WHERE o.storage_node_id = c.id)
)
SELECT id AS storage_node_id, role, department_id FROM t;

-- Verlauf der Mengen. Einbau und Ausbau gehören zu einem Einsatz (use_id), die übrigen Schritte zum Teil.
CREATE TABLE IF NOT EXISTS tooling_part_events (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    seq               BIGINT GENERATED ALWAYS AS IDENTITY,
    part_id           UUID NOT NULL REFERENCES spare_parts(id) ON DELETE RESTRICT,
    action            VARCHAR(20) NOT NULL CHECK (action IN ('mount', 'unmount', 'send', 'sharpened', 'back_blunt', 'retire')),
    use_id            UUID REFERENCES tooling_uses(id) ON DELETE CASCADE,
    qty               NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    qty_blunt         NUMERIC(12,3) NOT NULL DEFAULT 0 CHECK (qty_blunt >= 0), -- nur beim Ausbau: Aufteilung der Menge
    qty_back          NUMERIC(12,3) NOT NULL DEFAULT 0 CHECK (qty_back >= 0),
    qty_gone          NUMERIC(12,3) NOT NULL DEFAULT 0 CHECK (qty_gone >= 0),
    from_node_id      UUID REFERENCES storage_nodes(id) ON DELETE SET NULL,
    to_node_id        UUID REFERENCES storage_nodes(id) ON DELETE SET NULL,
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    reason_id         UUID REFERENCES tooling_reasons(id) ON DELETE RESTRICT,
    partner_id        UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    cost              NUMERIC(12,2) CHECK (cost >= 0),
    note              TEXT NOT NULL DEFAULT '',
    before            JSONB NOT NULL DEFAULT '{}'::jsonb, -- Ausbau: Laufleistung vorher und nachher
    happened_at       TIMESTAMPTZ NOT NULL,
    recorded_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    recorded_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    undone_at         TIMESTAMPTZ,
    undone_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    undo_note         TEXT NOT NULL DEFAULT '',
    CHECK ((action IN ('mount', 'unmount')) = (use_id IS NOT NULL)),
    CHECK (action <> 'unmount' OR qty = qty_blunt + qty_back + qty_gone)
);
CREATE INDEX IF NOT EXISTS idx_tooling_part_events_part ON tooling_part_events (part_id, seq DESC);
CREATE INDEX IF NOT EXISTS idx_tooling_part_events_use ON tooling_part_events (use_id) WHERE use_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_uses_part ON tooling_uses (part_id, started_at DESC) WHERE part_id IS NOT NULL;

-- „Aus dem Lager übernommen“: Herkunft eines Einzelwerkzeugs.
ALTER TABLE tooling_items ADD COLUMN IF NOT EXISTS part_id UUID REFERENCES spare_parts(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_items_part ON tooling_items (part_id) WHERE part_id IS NOT NULL;

-- Lagerbewegungen, die zu einem Schritt (event_id) oder zu einem übernommenen Werkzeug (item_id) gehören: Storniert wird
-- nur zusammen mit diesem Schritt.
CREATE TABLE IF NOT EXISTS tooling_stock_moves (
    movement_id UUID PRIMARY KEY REFERENCES stock_movements(id) ON DELETE CASCADE,
    event_id    UUID REFERENCES tooling_part_events(id) ON DELETE CASCADE,
    item_id     UUID REFERENCES tooling_items(id) ON DELETE CASCADE,
    CHECK ((event_id IS NOT NULL) <> (item_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_tooling_stock_moves_event ON tooling_stock_moves (event_id) WHERE event_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_stock_moves_item ON tooling_stock_moves (item_id) WHERE item_id IS NOT NULL;

-- Verweise der neuen Tabellen folgen beim Zusammenführen von Stammdaten
SELECT pdh_master_follow_install();
