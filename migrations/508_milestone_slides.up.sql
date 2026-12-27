-- Folienart „Meilensteine eines Projekts“: nur freigegebene Projekte erscheinen. Wiederholbar.

ALTER TABLE projects ADD COLUMN IF NOT EXISTS milestone_board boolean NOT NULL DEFAULT false;
ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS project_id uuid REFERENCES projects(id) ON DELETE SET NULL;

ALTER TABLE terminal_slides DROP CONSTRAINT IF EXISTS terminal_slides_kind_check;
ALTER TABLE terminal_slides ADD CONSTRAINT terminal_slides_kind_check
    CHECK (kind IN ('image', 'text', 'vorgaenge', 'stats_faults', 'stats_tickets', 'stats_setup', 'stats_downtime', 'grafana', 'website',
                    'plan_shifts', 'plan_absences', 'plan_duties', 'plan_maint', 'tasks', 'projects_year', 'milestones', 'dokument'));
