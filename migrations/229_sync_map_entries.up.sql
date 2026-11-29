-- 229_sync_map_entries.up.sql
-- Abgleich mit Zuordnungslisten, Teil 2 (0.82.73): Nummern des Fremdsystems
-- einmal je Profil einer PDH-Kennung zuordnen (Anlage, Anlagenteil, Kategorie,
-- Stillstandsgrund). Kein neues Recht (Abgleich: sync.view/sync.edit/sync.run).
--
-- target_id NULL = Nummer im Lauf gesehen, aber (noch) nicht zugeordnet; sie
-- erscheint in der Liste „nicht zugeordnet“. Eine Nummer ohne Zuordnung ist kein
-- Fehler: die Meldung kommt ohne Anlage, Kategorie bzw. Grund herein.
CREATE TABLE IF NOT EXISTS sync_map_entries (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    profile_id  uuid NOT NULL REFERENCES sync_profiles(id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('asset', 'asset_part', 'category', 'downtime_reason')),
    foreign_key text NOT NULL,
    target_id   uuid,
    seen_at     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (profile_id, kind, foreign_key)
);
CREATE INDEX IF NOT EXISTS sync_map_entries_profile_idx ON sync_map_entries (profile_id, kind);
