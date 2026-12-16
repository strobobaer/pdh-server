-- 354_measure_sources.up.sql
-- Messwert-Import Teil 1: Quelle an der Messgröße. Entwurf
-- docs/superpowers/specs/2026-12-16-messwert-import-design.md.
-- Nur hinzufügend und wiederholbar; ältere Server ignorieren die neuen Spalten und die Tabelle.

-- Haken „Zähler darf rückwärts laufen“ (Vorgabe am Feld, je Anlage änderbar; NULL = Vorgabe).
ALTER TABLE field_measures ADD COLUMN IF NOT EXISTS allow_backward boolean NOT NULL DEFAULT false;
ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS allow_backward boolean;

-- Je Anlage und Messgröße höchstens eine Quelle: eine vorhandene Import-Zuordnung.
CREATE TABLE IF NOT EXISTS measure_sources (
    infrastructure_id uuid NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    field_id          uuid NOT NULL REFERENCES field_defs(id) ON DELETE CASCADE,
    mapping_id        uuid NOT NULL REFERENCES import_mappings(id) ON DELETE CASCADE,
    factor            double precision NOT NULL DEFAULT 1 CHECK (factor > 0),
    value_offset      double precision NOT NULL DEFAULT 0,
    every             text NOT NULL DEFAULT 'day' CHECK (every IN ('hour', 'day', 'week', 'month')),
    taken_at          timestamptz,  -- letzte Übernahme (oder verworfener Prüffall)
    seen_at           timestamptz,  -- jüngster verarbeiteter Empfang der Zuordnung
    checked_at        timestamptz,  -- jüngster auf eine neue Grenzverletzung geprüfter Empfang
    alarm_at          timestamptz,  -- letzte Übernahme außer der Reihe wegen neuer Grenzverletzung
    hold_kind         text CHECK (hold_kind IN ('lower', 'rise', 'invalid')),  -- offener Prüffall
    hold_value        text NOT NULL DEFAULT '',
    hold_msg          text NOT NULL DEFAULT '',
    hold_at           timestamptz,  -- Zeitpunkt des Werts
    hold_since        timestamptz,  -- Beginn des Prüffalls
    created_by        uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (infrastructure_id, field_id)
);
CREATE INDEX IF NOT EXISTS idx_measure_sources_mapping ON measure_sources (mapping_id);
