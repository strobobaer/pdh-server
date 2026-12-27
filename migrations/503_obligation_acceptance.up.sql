-- 503_obligation_acceptance.up.sql
--
-- Projektmodus Teil C: die Art 'acceptance' (Abnahme bzw. Prüfung vor Inbetriebnahme, BetrSichV § 14)
-- an den Prüfungen und Nachweisen einer Anlage. Bestehende Einträge bleiben unverändert. Kein neues Recht:
-- es gelten die Rechte der übrigen Einträge.

ALTER TABLE infra_obligations DROP CONSTRAINT IF EXISTS infra_obligations_kind_check;
ALTER TABLE infra_obligations ADD CONSTRAINT infra_obligations_kind_check
    CHECK (kind IN ('inspection', 'risk_assessment', 'cybersecurity', 'specification', 'replacement', 'acceptance'));
