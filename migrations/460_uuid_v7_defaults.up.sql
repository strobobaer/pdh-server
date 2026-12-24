-- 460_uuid_v7_defaults.up.sql
-- Neue Zeilen dieser Tabellen bekommen eine zeitlich sortierte Kennung (pdh_uuid_v7, Migration 122) statt einer
-- zufälligen. Vorhandene Daten bleiben unverändert. Wiederholbar.
ALTER TABLE sync_profiles ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
ALTER TABLE sync_field_maps ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
ALTER TABLE sync_links ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
ALTER TABLE sync_runs ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
ALTER TABLE sync_comment_imports ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
ALTER TABLE fault_comments ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
