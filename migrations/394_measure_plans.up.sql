-- Messwerte am Gerät gehören bei mehreren Wartungsplänen zu genau einem Plan (0.82.235).
-- Ohne Zeile gilt der älteste aktive Plan der Anlage. Wird ein Plan endgültig gelöscht, entfällt seine
-- Zuordnung (ON DELETE CASCADE) und die Messwerte gehen an den ältesten verbleibenden Plan zurück.
CREATE TABLE IF NOT EXISTS infra_measure_plans (
    infrastructure_id uuid NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    field_id          uuid NOT NULL REFERENCES field_defs(id) ON DELETE CASCADE,
    plan_id           uuid NOT NULL REFERENCES maintenance_plans(id) ON DELETE CASCADE,
    PRIMARY KEY (infrastructure_id, field_id)
);
CREATE INDEX IF NOT EXISTS idx_infra_measure_plans_plan ON infra_measure_plans (plan_id);
