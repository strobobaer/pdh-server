-- 548_tooling.up.sql
-- Werkzeugarchiv (0.82.488, Entwurf 2026-12-28-werkzeugarchiv-design): Sägen, Fräser, Bohrer und
-- Zerspaner mit Akte. Ein Werkzeug (tooling_items) sitzt in einem Einsatz (tooling_uses) an einer
-- Einsatzstelle (tooling_places) einer Anlage. Jeder Schritt steht in tooling_events, samt dem
-- Zustand davor (before): So lässt sich der letzte Schritt zurücknehmen, er bleibt sichtbar.
-- Kein Schritt löscht etwas; zurückgenommene Einsätze tragen voided_at.
-- Vorbereitet für spätere Pakete: Zustände „beim Schärfen“, Mengen (part_id, qty) und
-- Messer im Kopf (parent_id, parent_use_id). Nur hinzufügend; ältere Server ignorieren die Tabellen.

CREATE SEQUENCE IF NOT EXISTS tooling_number_seq START 1;

-- Nummer WZ-00001 …: mindestens fünf Stellen, ab 100000 mehr (nie abschneiden).
CREATE OR REPLACE FUNCTION tooling_next_number() RETURNS TEXT AS $$
    SELECT 'WZ-' || lpad(n::text, greatest(5, length(n::text)), '0') FROM (SELECT nextval('tooling_number_seq') AS n) s
$$ LANGUAGE sql;

CREATE TABLE IF NOT EXISTS tooling_kinds (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name            VARCHAR(80) NOT NULL,
    tracking        VARCHAR(10) NOT NULL DEFAULT 'single' CHECK (tracking IN ('single', 'quantity', 'both')),
    build           VARCHAR(10) NOT NULL DEFAULT 'tool' CHECK (build IN ('tool', 'set', 'head')),
    sharpenable     BOOLEAN NOT NULL DEFAULT true,
    max_sharpenings INTEGER CHECK (max_sharpenings > 0),
    min_size        NUMERIC(12,3) CHECK (min_size > 0),
    min_size_label  VARCHAR(80) NOT NULL DEFAULT '',
    active          BOOLEAN NOT NULL DEFAULT true,
    sort            INTEGER NOT NULL DEFAULT 100,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_kinds_name_uq ON tooling_kinds (lower(name));

-- Gründe: außerplanmäßiger Wechsel (change) und Ausmusterung (retire).
CREATE TABLE IF NOT EXISTS tooling_reasons (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    use        VARCHAR(10) NOT NULL CHECK (use IN ('change', 'retire')),
    name       VARCHAR(80) NOT NULL,
    active     BOOLEAN NOT NULL DEFAULT true,
    sort       INTEGER NOT NULL DEFAULT 100,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_reasons_name_uq ON tooling_reasons (use, lower(name));

CREATE TABLE IF NOT EXISTS tooling_places (
    id                   UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    infrastructure_id    UUID NOT NULL REFERENCES infrastructure(id) ON DELETE RESTRICT,
    name                 VARCHAR(120) NOT NULL,
    kind_id              UUID NOT NULL REFERENCES tooling_kinds(id) ON DELETE RESTRICT,
    responsible_to       UUID REFERENCES users(id) ON DELETE SET NULL,
    responsible_group_id UUID REFERENCES user_groups(id) ON DELETE SET NULL,
    notes                TEXT NOT NULL DEFAULT '',
    active               BOOLEAN NOT NULL DEFAULT true,
    sort                 INTEGER NOT NULL DEFAULT 100,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by           UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by           UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_places_name_uq ON tooling_places (infrastructure_id, lower(name)) WHERE active;

CREATE TABLE IF NOT EXISTS tooling_items (
    id                     UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    number                 TEXT NOT NULL UNIQUE DEFAULT tooling_next_number(),
    engraved_no            VARCHAR(60) NOT NULL DEFAULT '',
    name                   VARCHAR(200) NOT NULL,
    kind_id                UUID NOT NULL REFERENCES tooling_kinds(id) ON DELETE RESTRICT,
    build                  VARCHAR(10) NOT NULL DEFAULT 'tool' CHECK (build IN ('tool', 'set', 'head')),
    parent_id              UUID REFERENCES tooling_items(id) ON DELETE SET NULL,
    manufacturer_id        UUID REFERENCES business_partners(id) ON DELETE SET NULL, -- leer = unbekannt
    model_text             VARCHAR(120) NOT NULL DEFAULT '',
    supplier_id            UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    purchased_on           DATE,
    price                  NUMERIC(12,2) CHECK (price >= 0),
    serial_no              VARCHAR(120) NOT NULL DEFAULT '',
    dims_text              VARCHAR(200) NOT NULL DEFAULT '',
    storage_node_id        UUID REFERENCES storage_nodes(id) ON DELETE SET NULL, -- im Einsatz: der Stammplatz
    department_id          UUID REFERENCES departments(id) ON DELETE SET NULL,
    last_infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    status                 VARCHAR(20) NOT NULL DEFAULT 'stock'
        CHECK (status IN ('stock', 'in_use', 'waiting', 'sharpening_int', 'sharpening_ext', 'proposed', 'retired')),
    start_sharpenings      INTEGER NOT NULL DEFAULT 0 CHECK (start_sharpenings >= 0),
    sharpen_count          INTEGER NOT NULL DEFAULT 0 CHECK (sharpen_count >= 0), -- im PDH gebuchte
    sharp_since            TIMESTAMPTZ,           -- letztes Schärfen; leer = noch nie im PDH geschärft
    last_size              NUMERIC(12,3),
    max_sharpenings        INTEGER CHECK (max_sharpenings > 0), -- leer = Vorgabe der Art
    min_size               NUMERIC(12,3) CHECK (min_size > 0),
    proposed_reason_id     UUID REFERENCES tooling_reasons(id) ON DELETE SET NULL,
    proposed_note          TEXT NOT NULL DEFAULT '',
    proposed_by            UUID REFERENCES users(id) ON DELETE SET NULL,
    proposed_at            TIMESTAMPTZ,
    notes                  TEXT NOT NULL DEFAULT '',
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by             UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_tooling_items_kind ON tooling_items (kind_id, status);
CREATE INDEX IF NOT EXISTS idx_tooling_items_storage ON tooling_items (storage_node_id);
CREATE INDEX IF NOT EXISTS idx_tooling_items_maker ON tooling_items (manufacturer_id);
CREATE INDEX IF NOT EXISTS idx_tooling_items_engraved ON tooling_items (lower(engraved_no)) WHERE engraved_no <> '';

CREATE TABLE IF NOT EXISTS tooling_uses (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    item_id           UUID REFERENCES tooling_items(id) ON DELETE RESTRICT,
    part_id           UUID REFERENCES spare_parts(id) ON DELETE RESTRICT, -- Kleinteile als Menge (Paket 5)
    qty               NUMERIC(12,3) CHECK (qty > 0),
    place_id          UUID NOT NULL REFERENCES tooling_places(id) ON DELETE RESTRICT,
    infrastructure_id UUID NOT NULL REFERENCES infrastructure(id) ON DELETE RESTRICT, -- Anlage beim Einbau
    parent_use_id     UUID REFERENCES tooling_uses(id) ON DELETE RESTRICT,            -- Messer im Kopf (Paket 5)
    started_at        TIMESTAMPTZ NOT NULL,
    started_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    start_note        TEXT NOT NULL DEFAULT '',
    ended_at          TIMESTAMPTZ,
    ended_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    end_note          TEXT NOT NULL DEFAULT '',
    unplanned         BOOLEAN NOT NULL DEFAULT false,
    reason_id         UUID REFERENCES tooling_reasons(id) ON DELETE RESTRICT,
    fault_id          UUID REFERENCES faults(id) ON DELETE SET NULL,
    voided_at         TIMESTAMPTZ, -- Einbau zurückgenommen
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK ((item_id IS NOT NULL) <> (part_id IS NOT NULL)),
    CHECK (part_id IS NULL OR qty IS NOT NULL),
    CHECK (ended_at IS NULL OR ended_at >= started_at)
);
-- Je Einsatzstelle und je Werkzeug höchstens ein offener Einsatz – auch bei gleichzeitigen Wechseln.
CREATE UNIQUE INDEX IF NOT EXISTS tooling_uses_place_open_uq ON tooling_uses (place_id)
    WHERE ended_at IS NULL AND voided_at IS NULL AND parent_use_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS tooling_uses_item_open_uq ON tooling_uses (item_id)
    WHERE ended_at IS NULL AND voided_at IS NULL AND item_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_uses_item ON tooling_uses (item_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_tooling_uses_place ON tooling_uses (place_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_tooling_uses_infra ON tooling_uses (infrastructure_id, ended_at DESC);
CREATE INDEX IF NOT EXISTS idx_tooling_uses_fault ON tooling_uses (fault_id) WHERE fault_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS tooling_events (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    seq             BIGINT GENERATED ALWAYS AS IDENTITY, -- Reihenfolge der Eintragung
    item_id         UUID NOT NULL REFERENCES tooling_items(id) ON DELETE CASCADE,
    action          VARCHAR(20) NOT NULL CHECK (action IN ('create', 'mount', 'unmount', 'to_stock', 'to_waiting',
        'sharpen_start', 'send', 'sharpened', 'back_blunt', 'propose', 'decline', 'retire')),
    happened_at     TIMESTAMPTZ NOT NULL,
    recorded_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    recorded_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    status_before   VARCHAR(20) NOT NULL DEFAULT '',
    status_after    VARCHAR(20) NOT NULL DEFAULT '',
    use_id          UUID REFERENCES tooling_uses(id) ON DELETE SET NULL,
    reason_id       UUID REFERENCES tooling_reasons(id) ON DELETE RESTRICT,
    partner_id      UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    storage_node_id UUID REFERENCES storage_nodes(id) ON DELETE SET NULL,
    external        BOOLEAN NOT NULL DEFAULT false,
    size            NUMERIC(12,3),
    cost            NUMERIC(12,2) CHECK (cost >= 0),
    note            TEXT NOT NULL DEFAULT '',
    before          JSONB NOT NULL DEFAULT '{}'::jsonb,
    undone_at       TIMESTAMPTZ,
    undone_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    undo_note       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tooling_events_item ON tooling_events (item_id, seq DESC);
CREATE INDEX IF NOT EXISTS idx_tooling_events_action ON tooling_events (action, happened_at DESC) WHERE undone_at IS NULL;

-- Wirksame Abteilung(en) eines Werkzeugs: die eigene, sonst im Einsatz die der Anlage, sonst die des
-- Lagerorts; hat der keine Abteilung (oder gibt es keinen Lagerort), die des letzten Einsatzorts. Ohne Abteilung sieht es jeder mit Leserecht.
CREATE OR REPLACE VIEW tooling_department AS
SELECT i.id AS item_id, i.department_id
  FROM tooling_items i WHERE i.department_id IS NOT NULL
UNION
SELECT i.id, d.department_id
  FROM tooling_items i
  JOIN tooling_uses u ON u.item_id = i.id AND u.ended_at IS NULL AND u.voided_at IS NULL
  JOIN infrastructure_department d ON d.infrastructure_id = u.infrastructure_id
 WHERE i.department_id IS NULL AND i.status = 'in_use'
UNION
SELECT i.id, d.department_id
  FROM tooling_items i JOIN storage_department d ON d.storage_node_id = i.storage_node_id
 WHERE i.department_id IS NULL AND i.status NOT IN ('in_use', 'sharpening_ext')
UNION
SELECT i.id, d.department_id
  FROM tooling_items i JOIN infrastructure_department d ON d.infrastructure_id = i.last_infrastructure_id
 WHERE i.department_id IS NULL AND i.status <> 'in_use'
   AND (i.status = 'sharpening_ext' OR NOT EXISTS (SELECT 1 FROM storage_department s WHERE s.storage_node_id = i.storage_node_id));

-- Vorgaben nur beim ersten Lauf: Umbenanntes oder Gelöschtes kommt nicht zurück.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tooling_kinds) THEN
        INSERT INTO tooling_kinds (name, tracking, build, sort) VALUES
            ('Sägeband', 'single', 'tool', 10), ('Sägeblatt', 'single', 'tool', 20),
            ('Forstnerbohrer', 'both', 'tool', 30), ('Fräser', 'single', 'tool', 40),
            ('Zerspanerkopf', 'single', 'head', 50), ('Zerspanermesser', 'both', 'set', 60);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM tooling_reasons) THEN
        INSERT INTO tooling_reasons (use, name, sort) VALUES
            ('change', 'Nagel/Metall im Holz', 10), ('change', 'Riss', 20), ('change', 'Zahnausbruch', 30),
            ('change', 'Bruch', 40), ('change', 'schlechtes Schnittbild', 50), ('change', 'überhitzt', 60),
            ('retire', 'Schärfgrenze erreicht', 10), ('retire', 'Riss', 20), ('retire', 'Bruch', 30),
            ('retire', 'Grundkörper verzogen', 40), ('retire', 'nicht wirtschaftlich', 50), ('retire', 'verloren', 60);
    END IF;
END $$;
