-- Meilensteine: festgesetzter Termin (Stand des zuletzt freigegebenen Meilenstein- oder Projektprotokolls)
-- und Grund der Verschiebung. Wiederholbar.

ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS baseline_date date;
ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS baseline_protocol text NOT NULL DEFAULT '';
ALTER TABLE project_milestones ADD COLUMN IF NOT EXISTS shift_reason text NOT NULL DEFAULT '';

-- Beim Einspielen schon überfällige Meilensteine bleiben still (Anwender 26.12.2026): der damalige
-- Termin wird gemerkt, erinnert wird erst wieder, wenn er verschoben wird. Gefüllt nur beim Anlegen
-- der Spalte, ein weiterer Lauf stellt nichts nachträglich still.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema()
            AND table_name = 'project_milestones' AND column_name = 'reminder_silent_date') THEN
        ALTER TABLE project_milestones ADD COLUMN reminder_silent_date date;
        UPDATE project_milestones SET reminder_silent_date = COALESCE(forecast_date, planned_date)
         WHERE reached_date IS NULL AND status NOT IN ('reached', 'dropped')
           AND COALESCE(forecast_date, planned_date) < CURRENT_DATE;
    END IF;
END $$;
