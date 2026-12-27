-- 514_mcp_setup.up.sql
-- KI-Zugang „Einrichten“ (Entwurf docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md, Paket 3).
--
--   mcp_tokens.setup    eigener Haken „Einrichten“; vorhandene Zugänge bekommen ihn nicht
--   mcp_setup_changes   Stand vor und nach jeder direkten Änderung (90 Tage, „Zurücknehmen“)
-- Nur hinzufügend.

ALTER TABLE mcp_tokens ADD COLUMN IF NOT EXISTS setup boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS mcp_setup_changes (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    token_id   uuid REFERENCES mcp_tokens(id) ON DELETE SET NULL,
    user_id    uuid REFERENCES users(id) ON DELETE SET NULL,
    area       text NOT NULL,
    record_id  text NOT NULL DEFAULT '',
    title      text NOT NULL DEFAULT '',
    created    boolean NOT NULL DEFAULT false,
    before     jsonb NOT NULL DEFAULT '{}'::jsonb,
    after      jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    undone_at  timestamptz,
    undone_by  uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS mcp_setup_changes_created_idx ON mcp_setup_changes (created_at DESC);
