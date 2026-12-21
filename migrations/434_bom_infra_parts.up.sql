-- 434_bom_infra_parts.up.sql
-- Stücklisten an der Anlage (0.82.315, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md, Paket 3).
--
-- 1. part_boms.infrastructure_id: die Anlage, an die eine Stückliste gehängt ist („Anlagen-Stückliste“). Wird die Anlage
--    gelöscht, bleibt die Stückliste bestehen und hängt an keiner Anlage mehr (ON DELETE SET NULL). Eine Anlagenart gibt es
--    bewusst nicht (Empfehlung des Entwurfs).
-- 2. infra_part_confirmations: Bestätigung eines „bisher verwendeten Teils“ an einer Anlage als Originalteil oder
--    Alternativartikel. Der Vorschlag selbst (bisherige Buchungen) wird nie gespeichert, er kommt aus den Lagerbewegungen;
--    gespeichert wird nur die Entscheidung der verantwortlichen Person. Sie bucht nichts.
-- Nur hinzufügend; ältere Server ignorieren Spalte und Tabelle.

ALTER TABLE part_boms ADD COLUMN IF NOT EXISTS infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS part_boms_infrastructure ON part_boms (infrastructure_id) WHERE infrastructure_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS infra_part_confirmations (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    infrastructure_id UUID NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    part_id           UUID NOT NULL REFERENCES spare_parts(id) ON DELETE CASCADE,
    kind              TEXT NOT NULL CHECK (kind IN ('original', 'alternative')),
    confirmed_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    confirmed_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (infrastructure_id, part_id)
);
CREATE INDEX IF NOT EXISTS infra_part_confirmations_part ON infra_part_confirmations (part_id);
