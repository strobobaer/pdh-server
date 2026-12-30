-- 661_vault_people_leave.up.sql
-- Kennwort-Tresor: was beim Ausscheiden zu merken ist. Wiederholbar.
ALTER TABLE vault_people
    ADD COLUMN IF NOT EXISTS had_access  BOOLEAN NOT NULL DEFAULT false, -- hatte Zugang zu den gemeinsamen Kennwörtern
    ADD COLUMN IF NOT EXISTS leave_noted BOOLEAN NOT NULL DEFAULT false, -- Aufgabe für dieses Ausscheiden ist gemerkt
    ADD COLUMN IF NOT EXISTS revoked_at  TIMESTAMPTZ;                    -- wann das PDH den Zugang zuletzt entzogen hat
