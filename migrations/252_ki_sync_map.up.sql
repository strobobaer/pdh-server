-- 252_ki_sync_map.up.sql
-- KI-Vorschlag für Unteranlagen und Zuordnungsliste (0.82.105, Entwurf
-- docs/superpowers/specs/2026-12-04-ki-zuordnung-design.md): neue Art „sync_map“ der
-- Vorschläge des KI-Zugangs (mcp_proposals). Feldsatz-Vorschläge bleiben, wie sie sind.
-- Kein neues Recht.

ALTER TABLE mcp_proposals DROP CONSTRAINT IF EXISTS mcp_proposals_kind_check;
ALTER TABLE mcp_proposals ADD CONSTRAINT mcp_proposals_kind_check CHECK (kind IN ('fieldset', 'sync_map'));
