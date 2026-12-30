-- 630_tooling_costs.up.sql
-- Werkzeugarchiv, Paket 4 (Entwurf 2026-12-28-werkzeugarchiv-design, Abschnitt 20): Schärfkosten nachtragen, wenn die Rechnung
-- später kommt. Der Betrag steht am Ergebnis (cost); der Schritt „cost“ hält fest, wer ihn wann geändert hat und was vorher
-- dort stand (before). Er zählt in keiner Summe mit. Nur hinzufügend.
ALTER TABLE tooling_events ADD COLUMN IF NOT EXISTS cost_for UUID REFERENCES tooling_events(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS idx_tooling_events_cost_for ON tooling_events (cost_for, seq DESC) WHERE cost_for IS NOT NULL;

ALTER TABLE tooling_events DROP CONSTRAINT IF EXISTS tooling_events_action_check;
ALTER TABLE tooling_events ADD CONSTRAINT tooling_events_action_check CHECK (action IN ('create', 'mount', 'unmount', 'to_stock', 'to_waiting',
    'sharpen_start', 'send', 'sharpened', 'back_blunt', 'propose', 'decline', 'retire', 'order_cancel', 'cost'));

ALTER TABLE tooling_events DROP CONSTRAINT IF EXISTS tooling_events_cost_for_check;
ALTER TABLE tooling_events ADD CONSTRAINT tooling_events_cost_for_check CHECK ((action = 'cost') = (cost_for IS NOT NULL));
