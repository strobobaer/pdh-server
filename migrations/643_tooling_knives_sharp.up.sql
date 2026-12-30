-- 643_tooling_knives_sharp.up.sql
-- Werkzeugarchiv, Paket 5b (Entscheidung des Anwenders vom 30.12.2026): Nicht der Ausbau sperrt einen Kopf, sondern der Messertausch.
-- Nach dem Einsetzen neuer Messer lässt sich der Kopf erst wieder einbauen, wenn die Person, die schärft, sie als scharf meldet.

ALTER TABLE tooling_items ADD COLUMN IF NOT EXISTS knives_open BOOLEAN NOT NULL DEFAULT false; -- Kopf: Messer noch nicht als scharf gemeldet

-- Das Merkmal „beim Ausbau stumpf“ an losen Messern entfällt. Ein Satz im Kopf wartet nicht mehr auf Schärfen, nur weil der Kopf ausgebaut wurde.
ALTER TABLE tooling_head_parts DROP COLUMN IF EXISTS worn;
UPDATE tooling_items SET status = 'stock' WHERE parent_id IS NOT NULL AND status = 'waiting';

-- knives_sharp = Messer im Kopf als scharf gemeldet
ALTER TABLE tooling_events DROP CONSTRAINT IF EXISTS tooling_events_action_check;
ALTER TABLE tooling_events ADD CONSTRAINT tooling_events_action_check CHECK (action IN ('create', 'mount', 'unmount', 'to_stock', 'to_waiting',
    'sharpen_start', 'send', 'sharpened', 'back_blunt', 'propose', 'decline', 'retire', 'order_cancel', 'cost', 'load', 'unload', 'knives', 'knives_sharp', 'replace'));
