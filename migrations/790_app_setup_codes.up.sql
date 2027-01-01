-- 790_app_setup_codes.up.sql
--
-- PDH-App: Telefon per QR-Code für die angemeldete Person einrichten (internal/web/app_setup_code.go).
--   app_setup_codes  Einrichtungscodes: zehn Minuten gültig, für genau ein Telefon; gespeichert wird nur der Hash.
--                    key_fingerprint und request_id nennen das Telefon, das den Code eingelöst hat (Wiederholung nach
--                    verlorener Antwort).
-- Einschalten: App-Geräte → Einstellungen für die App (app_settings app.self_setup); ab Werk ist es aus.
CREATE TABLE IF NOT EXISTS app_setup_codes (
    id              uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    code_sha256     text NOT NULL UNIQUE,
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mfa             boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    used_at         timestamptz,
    key_fingerprint text,
    request_id      uuid REFERENCES app_requests(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS app_setup_codes_user ON app_setup_codes (user_id);
