-- 642_tooling_heads.up.sql
-- Werkzeugarchiv, Paket 5b (Entwurf 2026-12-28-werkzeugarchiv-design, Abschnitt 6): Zerspaner mit Kopf und Messern. Ein Messersatz
-- steckt über tooling_items.parent_id im Kopf, lose Messer stehen in tooling_head_parts. Ist der Kopf eingebaut, hat sein Inhalt einen
-- eigenen Einsatz (tooling_uses.parent_use_id). Nur hinzufügend: Vorhandene Werkzeuge und Einsätze bleiben unverändert.

-- Art der Messer, die in einen Kopf dieser Art gehören; Vorgabe nur beim ersten Lauf.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'tooling_kinds' AND column_name = 'insert_kind_id') THEN
        ALTER TABLE tooling_kinds ADD COLUMN insert_kind_id UUID REFERENCES tooling_kinds(id) ON DELETE SET NULL;
        UPDATE tooling_kinds k SET insert_kind_id = m.id FROM tooling_kinds m
         WHERE k.build = 'head' AND k.name = 'Zerspanerkopf' AND m.build = 'set' AND m.name = 'Zerspanermesser';
    END IF;
END $$;

-- Messer im Satz bzw. Plätze im Kopf (leer = nicht angegeben). Ein Kopf nimmt höchstens einen Satz auf.
ALTER TABLE tooling_items ADD COLUMN IF NOT EXISTS pieces INTEGER CHECK (pieces > 0);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_items_parent_uq ON tooling_items (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_uses_parent ON tooling_uses (parent_use_id) WHERE parent_use_id IS NOT NULL;

-- Lose Messer in einem Kopf, eine Sorte je Kopf. Ihr Bestand liegt am Lagerort „im Einsatz“ (node_id), auch in der Werkstatt.
CREATE TABLE IF NOT EXISTS tooling_head_parts (
    head_id      UUID PRIMARY KEY REFERENCES tooling_items(id) ON DELETE RESTRICT,
    part_id      UUID NOT NULL REFERENCES spare_parts(id) ON DELETE RESTRICT,
    qty          NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    node_id      UUID REFERENCES storage_nodes(id) ON DELETE SET NULL,
    from_node_id UUID REFERENCES storage_nodes(id) ON DELETE SET NULL, -- dorthin gehen unbenutzte zurück
    worn         BOOLEAN NOT NULL DEFAULT false,                       -- stumpf: So lässt sich der Kopf nicht einbauen
    loaded_at    TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tooling_head_parts_part ON tooling_head_parts (part_id);

-- Verlauf: load/unload = Satz in den Kopf bzw. heraus, knives = Messertausch am Kopf, replace = einzelne Messer eines Satzes ersetzt.
-- main_event_id: Schritt am Kopf, zu dem dieser gehört; zurückgenommen werden sie nur zusammen.
ALTER TABLE tooling_events DROP CONSTRAINT IF EXISTS tooling_events_action_check;
ALTER TABLE tooling_events ADD CONSTRAINT tooling_events_action_check CHECK (action IN ('create', 'mount', 'unmount', 'to_stock', 'to_waiting',
    'sharpen_start', 'send', 'sharpened', 'back_blunt', 'propose', 'decline', 'retire', 'order_cancel', 'cost', 'load', 'unload', 'knives', 'replace'));
ALTER TABLE tooling_events ADD COLUMN IF NOT EXISTS main_event_id UUID REFERENCES tooling_events(id) ON DELETE SET NULL;
ALTER TABLE tooling_events ADD COLUMN IF NOT EXISTS other_id UUID REFERENCES tooling_items(id) ON DELETE SET NULL; -- der Kopf
ALTER TABLE tooling_events ADD COLUMN IF NOT EXISTS qty INTEGER CHECK (qty > 0);                                   -- ersetzte Messer
CREATE INDEX IF NOT EXISTS idx_tooling_events_main ON tooling_events (main_event_id) WHERE main_event_id IS NOT NULL;

ALTER TABLE tooling_part_events ADD COLUMN IF NOT EXISTS main_event_id UUID REFERENCES tooling_events(id) ON DELETE SET NULL;
ALTER TABLE tooling_part_events ADD COLUMN IF NOT EXISTS head_id UUID REFERENCES tooling_items(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_part_events_main ON tooling_part_events (main_event_id) WHERE main_event_id IS NOT NULL;
ALTER TABLE tooling_part_events DROP CONSTRAINT IF EXISTS tooling_part_events_action_check;
ALTER TABLE tooling_part_events DROP CONSTRAINT IF EXISTS tooling_part_events_check;
ALTER TABLE tooling_part_events DROP CONSTRAINT IF EXISTS tooling_part_events_check1;
ALTER TABLE tooling_part_events DROP CONSTRAINT IF EXISTS tooling_part_events_use_check;
ALTER TABLE tooling_part_events DROP CONSTRAINT IF EXISTS tooling_part_events_split_check;
ALTER TABLE tooling_part_events ADD CONSTRAINT tooling_part_events_action_check
    CHECK (action IN ('mount', 'unmount', 'send', 'sharpened', 'back_blunt', 'retire', 'load', 'unload'));
ALTER TABLE tooling_part_events ADD CONSTRAINT tooling_part_events_use_check
    CHECK (action IN ('load', 'unload') OR (action IN ('mount', 'unmount')) = (use_id IS NOT NULL));
ALTER TABLE tooling_part_events ADD CONSTRAINT tooling_part_events_split_check
    CHECK (action NOT IN ('unmount', 'unload') OR qty = qty_blunt + qty_back + qty_gone);

-- Lagerbuchung zum Ersetzen einzelner Messer eines Satzes.
ALTER TABLE tooling_stock_moves ADD COLUMN IF NOT EXISTS item_event_id UUID REFERENCES tooling_events(id) ON DELETE CASCADE;
ALTER TABLE tooling_stock_moves DROP CONSTRAINT IF EXISTS tooling_stock_moves_check;
ALTER TABLE tooling_stock_moves ADD CONSTRAINT tooling_stock_moves_check CHECK (num_nonnulls(event_id, item_id, item_event_id) = 1);
CREATE INDEX IF NOT EXISTS idx_tooling_stock_moves_item_event ON tooling_stock_moves (item_event_id) WHERE item_event_id IS NOT NULL;

-- Eingebaute Kleinteile je Lagerort „im Einsatz“: an einer Einsatzstelle oder in einem Kopf. Ein Kopf zählt nur einmal, auch eingebaut.
CREATE OR REPLACE VIEW tooling_parts_in_use AS
SELECT u.part_id, e.to_node_id AS node_id, u.qty
  FROM tooling_uses u JOIN tooling_part_events e ON e.use_id = u.id AND e.action = 'mount' AND e.undone_at IS NULL
 WHERE u.part_id IS NOT NULL AND u.parent_use_id IS NULL AND u.ended_at IS NULL AND u.voided_at IS NULL
UNION ALL
SELECT part_id, node_id, qty FROM tooling_head_parts;

-- Verweise der neuen Tabelle folgen beim Zusammenführen von Stammdaten
SELECT pdh_master_follow_install();
