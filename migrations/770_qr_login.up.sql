-- Anmeldung per QR-Code statt 2FA-Code (0.82.542, Entwurf 2027-01-01-qr-anmeldung-design.md). Rein hinzufügend und
-- wiederholbar.

-- Handy mit installierter Webseite: ein Passkey der Person, mit dem sie Anmeldungen am PC bestätigt. Hängt am Passkey:
-- Ersatzcode, Zurücksetzen und „Passkey entfernen“ nehmen es mit.
CREATE TABLE IF NOT EXISTS login_qr_phones (
    id           uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id      uuid NOT NULL REFERENCES user_totp(user_id) ON DELETE CASCADE,
    passkey_id   uuid NOT NULL UNIQUE REFERENCES user_passkeys(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_login_qr_phones_user ON login_qr_phones (user_id);

-- PDH-App: am Gerät eingeschaltet (NULL = nicht). Gilt nur bei persönlichen Geräten mit zweitem Faktor.
ALTER TABLE app_devices ADD COLUMN IF NOT EXISTS qr_login_at timestamptz;

-- Eine angezeigte Anfrage. Räumt sich selbst auf (jeder neue QR-Code löscht Abgelaufenes).
CREATE TABLE IF NOT EXISTS login_qr_requests (
    id           uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id      uuid NOT NULL REFERENCES user_totp(user_id) ON DELETE CASCADE,
    code_hash    text NOT NULL UNIQUE,       -- nur die Prüfsumme des Codes
    pending_hash text NOT NULL,              -- halbe Anmeldung (Browser), die den Code bekommen hat
    number       smallint NOT NULL,          -- Zahl am PC, am Handy einzutippen
    status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'approved', 'used', 'rejected', 'wrong', 'replaced')),
    browser      text NOT NULL DEFAULT '',
    os           text NOT NULL DEFAULT '',
    ip           text NOT NULL DEFAULT '',
    via          text NOT NULL DEFAULT '',
    inside       boolean NOT NULL DEFAULT false,
    phone_id     uuid REFERENCES login_qr_phones(id) ON DELETE CASCADE,
    device_id    uuid REFERENCES app_devices(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    scanned_at   timestamptz
);
CREATE INDEX IF NOT EXISTS idx_login_qr_requests_user ON login_qr_requests (user_id);
CREATE INDEX IF NOT EXISTS idx_login_qr_requests_expires ON login_qr_requests (expires_at);
-- Höchstens eine gültige Anfrage je halber Anmeldung.
CREATE UNIQUE INDEX IF NOT EXISTS idx_login_qr_requests_live ON login_qr_requests (pending_hash) WHERE status IN ('open', 'approved');

INSERT INTO app_settings (key, value) VALUES ('security.qr_login', 'off') ON CONFLICT (key) DO NOTHING;
