-- Meilensteine: festgesetzter Termin (Stand des zuletzt freigegebenen Meilenstein- oder Projektprotokolls)
-- und Grund der Verschiebung. Wiederholbar.

ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS baseline_date date;
ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS baseline_protocol text NOT NULL DEFAULT '';
ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS shift_reason text NOT NULL DEFAULT '';
