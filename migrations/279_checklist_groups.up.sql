-- 279: Gruppen in Checklisten (Baum). Ebenen sind mit " / " getrennt, leer = ohne Gruppe.
ALTER TABLE maintenance_checklist_template_items
    ADD COLUMN IF NOT EXISTS group_path TEXT NOT NULL DEFAULT '';