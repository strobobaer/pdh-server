-- 234_sync_row_rule.up.sql
-- Störungsregel für „Ziel je Zeile“ (Entwurf 3.2, 0.82.80).
--
-- Statt einer einzigen Ja/Nein-Spalte entscheidet eine Regel aus Gruppen:
-- Bedingungen einer Gruppe gelten mit UND, Gruppen untereinander mit ODER.
-- Aufbau: {"any":[{"all":[{"col":"IstStoerung","op":"true"},
--                         {"col":"nachschlag:GrundNr","op":"in","vals":["Ölmangel"]}]}]}
--
-- Nur hinzufügend. Profile von 0.82.74 behalten row_target_column und
-- row_target_fault_value; das Programm bildet daraus die Regel, solange
-- row_target_rule leer ist.

ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS row_target_rule jsonb;
