-- 300_obligation_orders.up.sql
--
-- Betriebsmittel Teil 2 (Version 0.82.176): Eine Prüfpflicht kann von selbst einen
-- Wartungsauftrag erzeugen. Dazu die Art 'replacement' (Wechselfrist, z. B. Schläuche),
-- „Fälligkeit zum Monatsende“ (TÜV) und der Verweis vom Nachweis auf den Auftrag.
-- Bestehende Pflichten bleiben unverändert (Schalter aus). Kein neues Recht.

ALTER TABLE infra_obligations
    ADD COLUMN IF NOT EXISTS create_task BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS month_end   BOOLEAN NOT NULL DEFAULT FALSE,
    -- Fälligkeit, für die schon ein Auftrag entstanden ist: Ein gelöschter oder übersprungener
    -- Auftrag kommt für denselben Termin nicht wieder.
    ADD COLUMN IF NOT EXISTS task_due    DATE;

DO $$
DECLARE c TEXT;
BEGIN
    FOR c IN
        SELECT conname FROM pg_constraint
         WHERE conrelid = 'infra_obligations'::regclass AND contype = 'c'
           AND pg_get_constraintdef(oid) ILIKE '%kind%'
           AND pg_get_constraintdef(oid) NOT ILIKE '%status%'
    LOOP
        EXECUTE format('ALTER TABLE infra_obligations DROP CONSTRAINT %I', c);
    END LOOP;
    ALTER TABLE infra_obligations ADD CONSTRAINT infra_obligations_kind_check
        CHECK (kind IN ('inspection', 'risk_assessment', 'cybersecurity', 'specification', 'replacement'));
END $$;

ALTER TABLE maintenance_tasks
    ADD COLUMN IF NOT EXISTS obligation_id UUID REFERENCES infra_obligations(id) ON DELETE SET NULL;

-- Höchstens ein offener Auftrag je Pflicht; zugleich Suchindex.
CREATE UNIQUE INDEX IF NOT EXISTS uq_maintenance_tasks_open_obligation
    ON maintenance_tasks (obligation_id)
    WHERE obligation_id IS NOT NULL AND status IN ('open', 'in_progress', 'pending');

ALTER TABLE infra_obligation_log
    ADD COLUMN IF NOT EXISTS task_id UUID REFERENCES maintenance_tasks(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_infra_obligation_log_task ON infra_obligation_log (task_id) WHERE task_id IS NOT NULL;
