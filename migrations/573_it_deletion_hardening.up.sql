-- IT-Assets löschen, Nachbesserung nach der Prüfung (Entwurf 2026-12-29-it-assets-loeschen, Abschnitt 11). Wiederholbar.

-- Zuständige Gruppe des gelöschten Vorgangs: Mit gone_infrastructure_id ergibt sie seine Abteilung – wer ihn nicht sehen durfte, liest auch
-- danach seinen Titel nicht. Ohne Fremdschlüssel, sonst hielte die Buchung die Gruppe fest.
ALTER TABLE time_entries ADD COLUMN IF NOT EXISTS gone_group_id UUID;
COMMENT ON COLUMN time_entries.gone_group_id IS 'Zuständige Gruppe des gelöschten Vorgangs';

-- Anlage des gelöschten Geräts: Wer dessen Namen an einer Buchung sieht, richtet sich nach ihr. gone_infrastructure_id bleibt die des Vorgangs.
ALTER TABLE time_entries ADD COLUMN IF NOT EXISTS gone_asset_infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL;
COMMENT ON COLUMN time_entries.gone_asset_infrastructure_id IS 'Anlage des gelöschten IT-Assets';

-- Ein laufender Auftrag gehört genau einem Server (owner). Er verlängert lease_until, solange er lebt; erst danach darf ein anderer
-- Server ihn als abgebrochen eintragen.
ALTER TABLE it_deletions ADD COLUMN IF NOT EXISTS owner UUID;
ALTER TABLE it_deletions ADD COLUMN IF NOT EXISTS lease_until TIMESTAMPTZ;

-- version wechselt mit jedem neuen Vormerken: Bescheid und Lauf gelten nur für die Fassung, die sie gelesen haben.
-- telling_until: Ein Server verschickt gerade den Bescheid.
ALTER TABLE it_deletion_marks ADD COLUMN IF NOT EXISTS version UUID NOT NULL DEFAULT pdh_uuid_v7();
ALTER TABLE it_deletion_marks ADD COLUMN IF NOT EXISTS telling_until TIMESTAMPTZ;

-- War das SNMP-Ziel vor dem Löschen eingeschaltet? Nur dann schaltet „Wieder zulassen“ es wieder ein.
ALTER TABLE it_net_blocked ADD COLUMN IF NOT EXISTS target_enabled BOOLEAN NOT NULL DEFAULT false;
