-- Importe eines Fremdsystems löschen (Entwurf 2026-12-05-importe-loeschen, Abschnitt 8).
-- Protokoll ohne Fremdschlüssel aufs Profil: es bleibt nach dem Löschen des Profils lesbar.
-- Wiederholbar.
ALTER TABLE sync_runs DROP CONSTRAINT IF EXISTS sync_runs_direction_check;
ALTER TABLE sync_runs ADD CONSTRAINT sync_runs_direction_check
  CHECK (direction IN ('herein','hinaus','test','umstellen','loeschen')) NOT VALID;

CREATE TABLE IF NOT EXISTS sync_purges (
    id            UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id    UUID NOT NULL,
    profile_name  TEXT NOT NULL DEFAULT '',
    user_id       UUID REFERENCES users(id) ON DELETE SET NULL,
    user_name     TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL CHECK (reason <> ''),
    selection     JSONB NOT NULL DEFAULT '{}',
    refetch       BOOLEAN NOT NULL DEFAULT true,
    backup_name   TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL CHECK (state IN ('laufend','fertig','fehlgeschlagen','abgebrochen')),
    message       TEXT NOT NULL DEFAULT '',
    deleted       JSONB NOT NULL DEFAULT '{}',
    kept          JSONB NOT NULL DEFAULT '{}',
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_sync_purges_profile ON sync_purges (profile_id, started_at DESC);
-- Höchstens ein laufender Auftrag im ganzen Server.
CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_purges_running ON sync_purges ((true)) WHERE state = 'laufend';

CREATE TABLE IF NOT EXISTS sync_purge_items (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    purge_id    UUID NOT NULL REFERENCES sync_purges(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('ticket','fault','setup','clean','downtime')),
    ref_id      UUID NOT NULL,
    foreign_key TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    asset       TEXT NOT NULL DEFAULT '',
    result      TEXT NOT NULL CHECK (result IN ('geloescht','bleibt')),
    reason      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sync_purge_items_purge ON sync_purge_items (purge_id);
