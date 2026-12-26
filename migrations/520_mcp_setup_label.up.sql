-- 520_mcp_setup_label.up.sql
-- Bezeichnung von mcp.setup: „Einrichten“ umfasst jetzt auch Vorlagen, Exporte, Folien, Leitstände,
-- Firmenvorgaben und Vorschläge. Rechte und Rollen ändern sich nicht.

UPDATE permissions SET label = 'KI-Zugang (MCP): Einrichten – Vorlagen, Kataloge und Firmenvorgaben anlegen und ändern (immer zusammen mit dem Recht der Seite)'
WHERE key = 'mcp.setup';
