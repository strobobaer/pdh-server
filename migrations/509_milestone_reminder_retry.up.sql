-- Postausgang der Meilenstein-Erinnerungen: je Empfänger eine Zeile, bis die Nachricht zugestellt,
-- überholt oder zu oft gescheitert ist. claim: Kennung des Laufs, der die Zeile gerade zustellt.
CREATE TABLE IF NOT EXISTS milestone_reminder_retry (
    milestone_id uuid NOT NULL REFERENCES project_milestones(id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    missed       boolean NOT NULL,
    due          date NOT NULL,
    created_at   timestamptz NOT NULL,
    not_before   timestamptz NOT NULL,
    mail_done    boolean NOT NULL DEFAULT false,
    attempts     integer NOT NULL DEFAULT 0,
    claim        uuid,
    PRIMARY KEY (milestone_id, user_id, missed)
);
