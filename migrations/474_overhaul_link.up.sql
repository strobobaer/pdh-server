-- 474_overhaul_link.up.sql
-- Generalüberholung Teil 1 (0.82.424, Entwurf 2026-12-25-generalueberholung-design.md): Ein Projekt trägt die
-- Wartung, deren Generalüberholung es plant. Der Haken „Generalüberholung“ ist genau dieses Feld.
-- Ein Projekt hat höchstens eine Wartung (eine Spalte), eine Wartung höchstens ein Projekt (eindeutiger Index).
-- Wird die Wartung gelöscht, bleibt das Projekt; nur die Verbindung fällt weg. Rein hinzufügend und wiederholbar.

ALTER TABLE projects ADD COLUMN IF NOT EXISTS overhaul_task_id uuid REFERENCES maintenance_tasks(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_overhaul_task ON projects (overhaul_task_id) WHERE overhaul_task_id IS NOT NULL;
