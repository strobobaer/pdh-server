-- Nicht zugestellte Meilenstein-Erinnerungen: je Person, bis die Direktnachricht ankommt oder überholt ist.
CREATE TABLE IF NOT EXISTS milestone_reminder_retry (
    milestone_id uuid NOT NULL REFERENCES project_milestones(id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    missed       boolean NOT NULL,
    due          date NOT NULL,
    created_at   timestamptz NOT NULL,
    not_before   timestamptz NOT NULL,
    PRIMARY KEY (milestone_id, user_id, missed)
);
