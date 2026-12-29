-- 568_app_team_devices.up.sql
--
-- PDH-App: Team-Gerät. Mehrere Personen arbeiten gemeinsam an einem Telefon; wer dabei ist, wird in der App gewählt.
--   app_devices.team, group_id  das Telefon gehört einem Team (Gruppe); user_id ist dann die verantwortliche Person
--   app_crews                   eine Auswahl: gilt bis expires_at, danach fragt die App neu
--   app_crew_members            die gewählten Personen in der Reihenfolge der Auswahl (pos 0 handelt zuerst)
-- Auswahlen werden nach 90 Tagen gelöscht (wie app_steps). Eingeschaltet wird die Funktion unter „App-Geräte“
-- (app_settings app.team); ab Werk ist sie aus.
ALTER TABLE app_devices ADD COLUMN IF NOT EXISTS team boolean NOT NULL DEFAULT false;
ALTER TABLE app_devices ADD COLUMN IF NOT EXISTS group_id uuid REFERENCES user_groups(id) ON DELETE SET NULL;

CREATE TABLE IF NOT EXISTS app_crews (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    device_id  uuid NOT NULL REFERENCES app_devices(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS app_crews_device ON app_crews (device_id, created_at);

CREATE TABLE IF NOT EXISTS app_crew_members (
    crew_id uuid NOT NULL REFERENCES app_crews(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    pos     int  NOT NULL,
    PRIMARY KEY (crew_id, user_id)
);
CREATE INDEX IF NOT EXISTS app_crew_members_user ON app_crew_members (user_id);
