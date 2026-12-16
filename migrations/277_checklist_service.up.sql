-- Checklistenpunkt mit Verweis auf einen Dienst (Bereich Dienste), 0.82.161.
-- Wird der Dienst gelöscht, bleibt der Punkt ohne Verweis bestehen.
ALTER TABLE maintenance_checklist_template_items
    ADD COLUMN IF NOT EXISTS service_id UUID REFERENCES ui_services(id) ON DELETE SET NULL;
