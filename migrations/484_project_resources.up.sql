-- Generalüberholung Teil 3 „Ressourcen“ (0.82.431, Entwurf 2026-12-25-generalueberholung-design.md).
-- Plan am Projekt: genau eine Person, Abteilung oder Fremdfirma, Zeitraum und geplante Stunden. Die gebuchten
-- Stunden werden nicht gespeichert, sondern aus den Zeitbuchungen gerechnet. Keine Sperren, keine neuen Rechte
-- (Projekte ansehen bzw. bearbeiten). Rein hinzufügend und wiederholbar.

CREATE TABLE IF NOT EXISTS project_resources (
    id            uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    project_id    uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id       uuid REFERENCES users(id) ON DELETE CASCADE,
    -- eine gelöschte Abteilung nimmt ihre Planzeilen mit (ohne sie hätte die Zeile niemanden mehr)
    department_id uuid REFERENCES departments(id) ON DELETE CASCADE,
    partner_id    uuid REFERENCES business_partners(id),
    from_date     date NOT NULL,
    to_date       date NOT NULL,
    hours         numeric(9,2) NOT NULL CHECK (hours > 0),
    note          text NOT NULL DEFAULT '',
    created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    updated_at    timestamptz NOT NULL DEFAULT now(),
    removed_at    timestamptz,
    removed_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    CHECK (num_nonnulls(user_id, department_id, partner_id) = 1),
    CHECK (to_date >= from_date)
);
CREATE INDEX IF NOT EXISTS idx_project_resources_project ON project_resources (project_id) WHERE removed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_project_resources_period ON project_resources (to_date) WHERE removed_at IS NULL;

-- Verweise auf zusammengeführte Firmen auch hier umbiegen.
SELECT pdh_master_follow_install();
