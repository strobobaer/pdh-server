-- Meilensteine über die Schnittstelle: ein wiederholter Auftrag (request_id je Person) legt nie einen zweiten an.
-- request_hash: Fingerabdruck des Inhalts, damit dieselbe Kennung mit anderem Inhalt auffällt.
-- Nur hinzufügend und wiederholbar; ältere Server ignorieren die Spalten.
ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS request_id text CHECK (char_length(request_id) <= 120);
ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS request_hash text;
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_milestones_request ON project_milestones (created_by, request_id)
    WHERE request_id IS NOT NULL;
