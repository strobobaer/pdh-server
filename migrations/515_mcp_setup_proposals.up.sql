-- 515_mcp_setup_proposals.up.sql
-- KI-Vorschläge kennen die Art „setup“ (KI-Zugang „Einrichten“).

ALTER TABLE mcp_proposals DROP CONSTRAINT IF EXISTS mcp_proposals_kind_check;
ALTER TABLE mcp_proposals ADD CONSTRAINT mcp_proposals_kind_check CHECK (kind IN ('fieldset', 'sync_map', 'setup'));
