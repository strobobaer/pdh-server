-- 554_mcp_booking_proposals.up.sql
-- KI-Vorschläge für Zeit und Material (Entwurf
-- docs/superpowers/specs/2026-12-28-ki-zugang-wartung-material-zeiten-design.md, Abschnitte 6 und 14):
-- gebucht wird erst, wenn die angemeldete Person den Vorschlag im PDH bestätigt.
--
-- token_id: der KI-Zugang, der den Vorschlag gestellt hat. Wird er zurückgezogen, gilt der Vorschlag nicht mehr.
-- Bei den bisherigen Arten bleibt die Spalte leer.

ALTER TABLE mcp_proposals DROP CONSTRAINT IF EXISTS mcp_proposals_kind_check;
ALTER TABLE mcp_proposals ADD CONSTRAINT mcp_proposals_kind_check
    CHECK (kind IN ('fieldset', 'sync_map', 'setup', 'time', 'stock'));

ALTER TABLE mcp_proposals ADD COLUMN IF NOT EXISTS token_id uuid REFERENCES mcp_tokens(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_mcp_proposals_token ON mcp_proposals (token_id) WHERE token_id IS NOT NULL;
