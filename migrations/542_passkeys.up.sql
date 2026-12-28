-- Passkeys (0.82.474, Entwurf 2026-12-28-passkeys-design.md): Face ID, Fingerabdruck, Windows Hello als zweiter
-- Faktor. Rein hinzufügend und wiederholbar.

-- Hängt an user_totp: Ohne eingerichteten Code gibt es keinen Passkey, und jedes Zurücksetzen nimmt ihn mit.
CREATE TABLE IF NOT EXISTS user_passkeys (
    id              uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id         uuid NOT NULL REFERENCES user_totp(user_id) ON DELETE CASCADE,
    rp_id           text NOT NULL,                  -- Name, unter dem der Passkey gilt (z. B. pdh.beispiel.de)
    credential_id   bytea NOT NULL UNIQUE,
    public_key      bytea NOT NULL,                 -- nur der öffentliche Schlüssel
    sign_count      bigint NOT NULL DEFAULT 0,      -- 0 bei Apple und synchronisierten Passkeys
    backup_eligible boolean NOT NULL DEFAULT false, -- darf sich nie ändern (prüft die Anmeldung)
    transports      text[] NOT NULL DEFAULT '{}',
    name            text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_used_at    timestamptz
);
CREATE INDEX IF NOT EXISTS idx_user_passkeys_user ON user_passkeys (user_id);
CREATE INDEX IF NOT EXISTS idx_user_passkeys_rp ON user_passkeys (rp_id);

-- Eingelöste Herausforderungen: jede gilt nur einmal, auf beiden Servern eines Verbunds.
CREATE TABLE IF NOT EXISTS passkey_used (
    challenge_hash bytea PRIMARY KEY,
    expires_at     timestamptz NOT NULL
);
