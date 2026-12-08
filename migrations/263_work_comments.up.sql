-- 263_work_comments.up.sql
-- Kommentare an Aufgaben und Wartungsaufträgen (Lesebereich "Meldungen des Vorgangs").
-- Gleich gebaut wie fault_comments (Migration 231), aber ohne Abgleich-Auslöser.
-- Nur hinzufügend, kein neues Recht.

CREATE TABLE IF NOT EXISTS task_comments (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id),
    text       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_task_comments_task ON task_comments (task_id, created_at);

CREATE TABLE IF NOT EXISTS maintenance_task_comments (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    task_id    UUID NOT NULL REFERENCES maintenance_tasks(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id),
    text       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_maintenance_task_comments_task ON maintenance_task_comments (task_id, created_at);