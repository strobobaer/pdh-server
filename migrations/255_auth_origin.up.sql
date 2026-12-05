-- 255_auth_origin.up.sql – Anmeldung absichern (0.82.112, Entwurf 2026-12-05 Paket 0a):
-- Haken je Netz, weitere Adressbereiche, Herkunft der Terminals, gemeinsame Bremse.
ALTER TABLE net_segments
    ADD COLUMN IF NOT EXISTS extra_subnets  text[]  NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS counts_inside  boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS cards_allowed  boolean NOT NULL DEFAULT false;
ALTER TABLE terminal_devices
    ADD COLUMN IF NOT EXISTS last_origin    text CHECK (last_origin IN ('tailnet', 'innen', 'aussen')),
    ADD COLUMN IF NOT EXISTS last_origin_at timestamptz;
CREATE TABLE IF NOT EXISTS auth_throttle (
    key           text PRIMARY KEY,        -- 'konto:<zone>:<user-id | n:name>' oder 'absender:<adresse>'
    fails         integer     NOT NULL DEFAULT 0,
    window_start  timestamptz NOT NULL DEFAULT now(),
    blocked_until timestamptz,
    notified_at   timestamptz,
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_auth_throttle_updated ON auth_throttle (updated_at);
