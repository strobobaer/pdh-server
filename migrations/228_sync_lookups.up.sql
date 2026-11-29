-- 228_sync_lookups.up.sql
-- Abgleich mit Nachschlagetabellen, Teil 1 (0.82.73): Zahlenspalten der Quelle über
-- Nachschlagetabellen in Texte auflösen, Ziel je Zeile (Störung oder Ticket) und
-- externer Meldender. Kein neues Recht (Abgleich: sync.view/sync.edit/sync.run).
CREATE TABLE IF NOT EXISTS sync_lookups (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id     uuid NOT NULL REFERENCES sync_profiles(id) ON DELETE CASCADE,
    position       int  NOT NULL DEFAULT 0,
    label          text NOT NULL DEFAULT '',
    foreign_column text NOT NULL,
    lookup_schema  text NOT NULL,
    lookup_table   text NOT NULL,
    key_column     text NOT NULL,
    text_column    text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (profile_id, foreign_column)
);
CREATE INDEX IF NOT EXISTS sync_lookups_profile_idx ON sync_lookups (profile_id);

ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_column text NOT NULL DEFAULT '';
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_fault_value text NOT NULL DEFAULT '';

ALTER TABLE tickets ADD COLUMN IF NOT EXISTS reporter_name varchar(255);
ALTER TABLE faults  ADD COLUMN IF NOT EXISTS reporter_name varchar(255);
