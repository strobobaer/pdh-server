-- 480_mcp_delete.up.sql
-- KI-Zugang: Löschanträge (Entwurf docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md,
-- Abschnitt „Löschen nur mit Bestätigung“). Die KI beantragt nur; gelöscht wird erst, wenn dieselbe
-- Person den Antrag angemeldet im PDH bestätigt. Ein Antrag gilt 24 Stunden.
-- Nur hinzufügend.

CREATE TABLE IF NOT EXISTS mcp_delete_requests (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_id    uuid NOT NULL REFERENCES mcp_tokens(id) ON DELETE CASCADE,
    token_name  text NOT NULL DEFAULT '',
    record_type text NOT NULL CHECK (record_type IN ('task')),
    record_id   uuid NOT NULL,
    title       text NOT NULL DEFAULT '',
    reason      text NOT NULL DEFAULT '',
    stand       text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL DEFAULT now() + interval '24 hours',
    decided_at  timestamptz,
    decision    text NOT NULL DEFAULT '' CHECK (decision IN ('', 'deleted', 'archived', 'rejected'))
);

-- je Person und Vorgang nur ein offener Antrag
CREATE UNIQUE INDEX IF NOT EXISTS mcp_delete_requests_open
    ON mcp_delete_requests (user_id, record_type, record_id) WHERE decided_at IS NULL;
CREATE INDEX IF NOT EXISTS mcp_delete_requests_user ON mcp_delete_requests (user_id, created_at DESC);
