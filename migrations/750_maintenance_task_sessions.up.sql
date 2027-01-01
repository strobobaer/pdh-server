-- Abschnitte einer Wartung (Entwurf 2026-12-05 „Rundgang unterbrechen“, Teil 2): wer wann daran gearbeitet hat.
-- Der erste gespeicherte Punkt öffnet den Abschnitt der Person, „Unterbrechen“ und „Fertig“ schließen ihn. Der
-- Ort des Weitermachens steht am Auftrag selbst (Punkte), der Abschnitt ist Übergabe und Nachweis.
-- Je Person und Auftrag höchstens ein offener Abschnitt; wechselt dieselbe Person das Gerät, bleibt es einer.
CREATE TABLE IF NOT EXISTS maintenance_task_sessions (
    id               uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    task_id          uuid        NOT NULL REFERENCES maintenance_tasks(id) ON DELETE CASCADE,
    user_id          uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    started_at       timestamptz NOT NULL,
    last_step_at     timestamptz NOT NULL,
    ended_at         timestamptz,
    end_kind         text        CHECK (end_kind IN ('paused', 'finished', 'auto', 'closed_by_other')),
    station_infra_id uuid        REFERENCES infrastructure(id) ON DELETE SET NULL,
    station_name     text        NOT NULL DEFAULT '',
    note             text        NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    origin_via       text        NOT NULL DEFAULT 'pdh',
    time_entry_id    uuid        REFERENCES time_entries(id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT maintenance_task_sessions_end CHECK ((ended_at IS NULL) = (end_kind IS NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_mtses_open ON maintenance_task_sessions (task_id, user_id) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_mtses_task ON maintenance_task_sessions (task_id, ended_at DESC);
CREATE INDEX IF NOT EXISTS idx_mtses_idle ON maintenance_task_sessions (last_step_at) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_mtses_time ON maintenance_task_sessions (time_entry_id) WHERE time_entry_id IS NOT NULL;
