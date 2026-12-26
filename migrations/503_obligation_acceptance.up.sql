-- 503_obligation_acceptance.up.sql
--
-- Projektmodus Teil C: die Art 'acceptance' (Abnahme bzw. Prüfung vor Inbetriebnahme, BetrSichV § 14)
-- an den Prüfungen und Nachweisen einer Anlage. Bestehende Einträge bleiben unverändert. Kein neues Recht:
-- es gelten die Rechte der übrigen Einträge.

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
        CHECK (kind IN ('inspection', 'risk_assessment', 'cybersecurity', 'specification', 'replacement', 'acceptance'));
END $$;
