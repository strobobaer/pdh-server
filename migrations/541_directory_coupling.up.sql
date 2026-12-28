-- Kopplung mit domainctl und Ausfallwarnung (0.82.472, Plan 2026-12-28-domainctl-kopplung.md). Vorgabe: nicht
-- gekoppelt, die Schnittstelle bleibt aus. Rein hinzufügend und wiederholbar.

-- Genau eine Zeile. coupled_at NULL = nicht gekoppelt. Der Code beim Koppeln steht nie in der Datenbank.
CREATE TABLE IF NOT EXISTS directory_coupling (
    id             text PRIMARY KEY DEFAULT 'domainctl' CHECK (id = 'domainctl'),
    coupled_at     timestamptz,
    device         text NOT NULL DEFAULT '',        -- Gerät, das gekoppelt hat
    peer_key_enc   text NOT NULL DEFAULT '',        -- Schlüssel für /pdh/lebt, verschlüsselt
    old_key_sha256 text NOT NULL DEFAULT '',        -- nach dem gemeinsamen Lösen: nur für die Antwort „gelöst“ …
    old_key_until  timestamptz,                     -- … und nur bis zu dieser Zeit
    last_alive     timestamptz,                     -- letztes Lebenszeichen
    silent_seconds bigint NOT NULL DEFAULT 0,       -- Stille; zählt nur, solange das PDH lief und fragte
    warned_at      timestamptz,                     -- Warnung zu diesem Ausfall verschickt
    ticket_at      timestamptz,                     -- Ticket zu diesem Ausfall angelegt (nie ein zweites)
    ticket_id      uuid REFERENCES tickets(id) ON DELETE SET NULL
);
INSERT INTO directory_coupling (id) VALUES ('domainctl') ON CONFLICT (id) DO NOTHING;

-- Geräte aus PUT /geraete samt letzter Antwort.
CREATE TABLE IF NOT EXISTS directory_devices (
    name        text PRIMARY KEY,
    pos         integer NOT NULL DEFAULT 0,
    address     text NOT NULL,
    fingerprint text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    state       text NOT NULL DEFAULT '',           -- '' = noch nicht gefragt
    is_main     boolean NOT NULL DEFAULT false,     -- laut letzter richtiger Antwort
    domain_ok   boolean NOT NULL DEFAULT false,
    last_ok     timestamptz,
    checked_at  timestamptz
);
