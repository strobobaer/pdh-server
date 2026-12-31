-- Terminals mit eigenem Zugang über Cloudflare (warp_term.go): je Terminal ein Dienst-Token. Das Geheimnis steht hier nur
-- verschlüsselt und nur, bis das Terminal es abgeholt und bestätigt hat. Gesperrte Zeilen bleiben, bis der Token bei Cloudflare
-- gelöscht ist. Wiederholbar.
CREATE TABLE IF NOT EXISTS warp_terminals (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    device_id    UUID REFERENCES terminal_devices(id) ON DELETE SET NULL,
    device_name  TEXT NOT NULL,
    account      TEXT NOT NULL,
    token_name   TEXT NOT NULL UNIQUE,
    token_id     TEXT NOT NULL DEFAULT '',
    client_id    TEXT NOT NULL DEFAULT '',
    secret_enc   TEXT NOT NULL DEFAULT '',
    version      INTEGER NOT NULL DEFAULT 1,
    cf_off       BOOLEAN NOT NULL DEFAULT false,
    given_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    given_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at   TIMESTAMPTZ NOT NULL,
    old_until    TIMESTAMPTZ,
    fetched_at   TIMESTAMPTZ,
    confirmed_at TIMESTAMPTZ,
    renewed_at   TIMESTAMPTZ,
    rotating_at  TIMESTAMPTZ,
    seen_at      TIMESTAMPTZ,
    blocked_at   TIMESTAMPTZ,
    why          TEXT NOT NULL DEFAULT '',
    err          TEXT NOT NULL DEFAULT '',
    tried_at     TIMESTAMPTZ,
    warned_at    TIMESTAMPTZ,
    CHECK (blocked_at IS NULL OR secret_enc = '')
);
CREATE UNIQUE INDEX IF NOT EXISTS warp_terminals_one ON warp_terminals (device_id) WHERE blocked_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS warp_terminals_token ON warp_terminals (token_id) WHERE token_id <> '';
CREATE UNIQUE INDEX IF NOT EXISTS warp_terminals_client ON warp_terminals (client_id) WHERE client_id <> '';
CREATE INDEX IF NOT EXISTS warp_terminals_given_by ON warp_terminals (given_by);
