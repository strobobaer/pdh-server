-- 242_sync_target_rules.up.sql
-- Abgleich: Regel-Liste je Zielart (0.82.101, Entwurf
-- docs/superpowers/specs/2026-12-02-abgleich-zielart-design.md Abschnitt 1).
--
-- Statt einer Störungsregel (trifft zu → Störmeldung, sonst Ticket) hat ein
-- Profil eine geordnete Liste von Regeln, je Regel eine Zielart; die erste
-- passende gewinnt, sonst gilt die Vorgabe-Art (row_target_default). Leer =
-- Regel-Modus aus. Die alten Spalten (row_target_column, row_target_fault_value,
-- row_target_rule) werden nur noch gelesen; ein Profil ohne neue Angaben
-- entscheidet wie bisher.
--
-- Neue Zielarten setup (Rüstzeit), clean (Ordnung & Sauberkeit) und downtime
-- (Stillstand) an den Verknüpfungen, Zuordnungsliste setup_reason (Rüstgrund),
-- Laufart umstellen (rückwirkend anwenden). Prüfregeln kommen NOT VALID: der
-- Bestand erfüllt die alte, engere Regel und wird nicht neu gelesen.

ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_rules jsonb;
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_default text NOT NULL DEFAULT ''
  CHECK (row_target_default IN ('','ticket','fault','setup','clean','downtime'));
ALTER TABLE sync_links DROP CONSTRAINT IF EXISTS sync_links_ref_type_check;
ALTER TABLE sync_links ADD CONSTRAINT sync_links_ref_type_check
  CHECK (ref_type IN ('ticket','fault','setup','clean','downtime')) NOT VALID;
ALTER TABLE sync_map_entries DROP CONSTRAINT IF EXISTS sync_map_entries_kind_check;
ALTER TABLE sync_map_entries ADD CONSTRAINT sync_map_entries_kind_check
  CHECK (kind IN ('asset','asset_part','category','downtime_reason','setup_reason')) NOT VALID;
ALTER TABLE sync_runs DROP CONSTRAINT IF EXISTS sync_runs_direction_check;
ALTER TABLE sync_runs ADD CONSTRAINT sync_runs_direction_check
  CHECK (direction IN ('herein','hinaus','test','umstellen')) NOT VALID;
