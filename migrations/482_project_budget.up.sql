-- 482_project_budget.up.sql
-- Generalüberholung Teil 2 „Budget“ (0.82.430, Entwurf 2026-12-25-generalueberholung-design.md).
-- Stundensätze je Kostenstelle mit „gültig ab“, Plan je Projekt (Kostenarten und je Fremdfirma) und die von
-- Hand erfassten Kosten. Das Ist von Material und Arbeitszeit wird nicht gespeichert, sondern aus den
-- Buchungen gerechnet. Rein hinzufügend und wiederholbar.

-- Eine Buchung zählt mit dem Satz, der an ihrem Ortstag galt. Ersetzte und entfernte Einträge bleiben als
-- Verlauf stehen (removed_at), je Tag gilt höchstens ein Satz. Ohne Betrag (rate NULL, entsteht beim
-- Zusammenführen): ab diesem Tag gilt wieder der Satz der Hauptkostenstelle.
CREATE TABLE IF NOT EXISTS cost_center_rates (
    id             uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    cost_center_id uuid NOT NULL REFERENCES cost_centers(id) ON DELETE CASCADE,
    valid_from     date NOT NULL,
    rate           numeric(10,2) CHECK (rate >= 0),
    created_by     uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    removed_at     timestamptz,
    removed_by     uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_cost_center_rates_day ON cost_center_rates (cost_center_id, valid_from) WHERE removed_at IS NULL;

CREATE TABLE IF NOT EXISTS project_budgets (
    project_id    uuid PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    material_plan numeric(14,2) CHECK (material_plan >= 0),
    labor_plan    numeric(14,2) CHECK (labor_plan >= 0),
    labor_hours   numeric(9,2)  CHECK (labor_hours >= 0),
    other_plan    numeric(14,2) CHECK (other_plan >= 0),
    updated_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS project_budget_firms (
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    partner_id uuid NOT NULL REFERENCES business_partners(id),
    plan       numeric(14,2) NOT NULL CHECK (plan >= 0),
    PRIMARY KEY (project_id, partner_id)
);

-- Fremdfirmen und Sonstiges: von Hand. Entfernen streicht nur (removed_at), gelöscht wird nichts.
CREATE TABLE IF NOT EXISTS project_budget_costs (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('external', 'other')),
    partner_id uuid REFERENCES business_partners(id),
    cost_date  date NOT NULL,
    amount     numeric(14,2) NOT NULL CHECK (amount > 0),
    note       text NOT NULL DEFAULT '',
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    removed_at timestamptz,
    removed_by uuid REFERENCES users(id) ON DELETE SET NULL,
    CHECK (kind <> 'external' OR partner_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS idx_project_budget_costs_project ON project_budget_costs (project_id) WHERE removed_at IS NULL;

-- Verweise auf zusammengeführte Kostenstellen und Firmen auch in den neuen Tabellen umbiegen.
SELECT pdh_master_follow_install();
