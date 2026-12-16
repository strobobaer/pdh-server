-- 347_project_milestones.up.sql
-- Meilensteine in Projekten (Paket 1). Entwurf docs/superpowers/specs/2026-12-16-projekt-meilensteine-design.md.
-- „Verpasst“ wird berechnet (geplanter/prognostizierter Termin überschritten, nichts erreicht), nicht gespeichert.
-- Nur hinzufügend und wiederholbar (IF NOT EXISTS); ältere Server ignorieren die neuen Tabellen.

ALTER TABLE projects ADD COLUMN IF NOT EXISTS milestone_lead_days integer NOT NULL DEFAULT 7
    CHECK (milestone_lead_days >= 0 AND milestone_lead_days <= 90);

CREATE TABLE IF NOT EXISTS project_milestones (
    id               uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    project_id       uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name             text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    description      text NOT NULL DEFAULT '' CHECK (char_length(description) <= 4000),
    phase            text NOT NULL DEFAULT '' CHECK (char_length(phase) <= 80),
    sort_order       integer NOT NULL DEFAULT 0,
    planned_date     date NOT NULL,
    forecast_date    date,
    reached_date     date,
    status           text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'at_risk', 'reached', 'missed', 'dropped')),
    auto_from_tasks  boolean NOT NULL DEFAULT false,
    responsible_id   uuid REFERENCES users(id) ON DELETE SET NULL,
    archived_at      timestamptz,
    created_by       uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    notified_due_at    timestamptz,
    notified_missed_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_project_milestones_project ON project_milestones (project_id, sort_order);
CREATE INDEX IF NOT EXISTS idx_project_milestones_forecast ON project_milestones (forecast_date)
    WHERE reached_date IS NULL AND archived_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_project_milestones_responsible ON project_milestones (responsible_id)
    WHERE reached_date IS NULL;

-- Verknüpfte Aufgaben (Paket 2: Oberfläche und Automatik); die Tabelle gibt es schon jetzt.
CREATE TABLE IF NOT EXISTS project_milestone_tasks (
    milestone_id uuid NOT NULL REFERENCES project_milestones(id) ON DELETE CASCADE,
    task_id      uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    PRIMARY KEY (milestone_id, task_id)
);
CREATE INDEX IF NOT EXISTS idx_project_milestone_tasks_task ON project_milestone_tasks (task_id);
