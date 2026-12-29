-- IT-Assets samt Vorgängen löschen (Entwurf 2026-12-29-it-assets-loeschen, Abschnitte 6 bis 8).
-- Auftrag mit Übersicht und Protokoll, ohne Fremdschlüssel auf Geräte und Vorgänge: Es bleibt lesbar, wenn alles weg ist.
-- Keine Namen von Personen, die gebucht haben. Wiederholbar.
CREATE TABLE IF NOT EXISTS it_deletions (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    state          TEXT NOT NULL DEFAULT 'vorschau' CHECK (state IN ('vorschau','laeuft','fertig','abgebrochen','fehlgeschlagen','vorgemerkt')),
    origin         TEXT NOT NULL DEFAULT 'sofort' CHECK (origin IN ('sofort','vormerkung')),
    mode           TEXT NOT NULL CHECK (mode IN ('einzeln','auswahl','alle')),
    filter         TEXT NOT NULL DEFAULT '',
    skipped        INT  NOT NULL DEFAULT 0,    -- ausgewählt, aber ohne Recht: nicht aufgeführt
    user_id        UUID REFERENCES users(id) ON DELETE SET NULL,
    user_name      TEXT NOT NULL DEFAULT '',
    reason         TEXT NOT NULL DEFAULT '',
    backup_name    TEXT NOT NULL DEFAULT '',
    message        TEXT NOT NULL DEFAULT '',
    stop_requested BOOLEAN NOT NULL DEFAULT false,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at     TIMESTAMPTZ NOT NULL DEFAULT now() + interval '30 minutes',
    started_at     TIMESTAMPTZ,
    finished_at    TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_it_deletions_list ON it_deletions (created_at DESC);
-- Höchstens ein laufender Auftrag im ganzen Server.
CREATE UNIQUE INDEX IF NOT EXISTS uq_it_deletions_running ON it_deletions ((true)) WHERE state = 'laeuft';

CREATE TABLE IF NOT EXISTS it_deletion_assets (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    deletion_id    UUID NOT NULL REFERENCES it_deletions(id) ON DELETE CASCADE,
    position       INT  NOT NULL,
    asset_id       UUID NOT NULL,
    name           TEXT NOT NULL,
    serial_no      TEXT NOT NULL DEFAULT '',
    mac            TEXT NOT NULL DEFAULT '',
    from_net       BOOLEAN NOT NULL DEFAULT false,
    department_ids UUID[] NOT NULL DEFAULT '{}',
    fingerprint    TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL DEFAULT 'offen' CHECK (state IN ('offen','geloescht','teilweise','bleibt','vorgemerkt')),
    why            TEXT NOT NULL DEFAULT '',
    foreign_count  INT NOT NULL DEFAULT 0,
    times          INT NOT NULL DEFAULT 0,
    minutes        INT NOT NULL DEFAULT 0,
    files          INT NOT NULL DEFAULT 0,
    UNIQUE (deletion_id, asset_id)
);

CREATE TABLE IF NOT EXISTS it_deletion_items (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    deletion_asset_id UUID NOT NULL REFERENCES it_deletion_assets(id) ON DELETE CASCADE,
    kind              TEXT NOT NULL CHECK (kind IN ('ticket','fault','task','maintenance_task')),
    ref_id            UUID NOT NULL,
    number            TEXT NOT NULL DEFAULT '',
    title             TEXT NOT NULL DEFAULT '',
    department_ids    UUID[] NOT NULL DEFAULT '{}',
    outcome           TEXT NOT NULL CHECK (outcome IN ('geloescht','archiviert','behalten','gesperrt')),
    why               TEXT NOT NULL DEFAULT '',
    times             INT NOT NULL DEFAULT 0,
    minutes           INT NOT NULL DEFAULT 0,
    files             INT NOT NULL DEFAULT 0,
    done              BOOLEAN NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS idx_it_deletion_items_asset ON it_deletion_items (deletion_asset_id);

-- Netzwerksuche: gelöschte Geräte nicht wieder anlegen oder vorschlagen, bis jemand sie wieder zulässt.
CREATE TABLE IF NOT EXISTS it_net_blocked (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    source       TEXT NOT NULL,
    external_id  TEXT NOT NULL,
    mac          TEXT NOT NULL DEFAULT '',
    name         TEXT NOT NULL DEFAULT '',
    blocked_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    blocked_name TEXT NOT NULL DEFAULT '',
    blocked_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, external_id)
);
CREATE INDEX IF NOT EXISTS idx_it_net_blocked_mac ON it_net_blocked (mac) WHERE mac <> '';
