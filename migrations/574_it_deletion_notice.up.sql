-- IT-Assets löschen, zweite Nachbesserung (Entwurf 2026-12-29-it-assets-loeschen). Wiederholbar.

-- Zeitpunkt des letzten Bescheids: Zwischen ihm und dem Löschen liegen mindestens 24 Stunden, nicht nur ein Datumswechsel.
ALTER TABLE it_deletion_marks ADD COLUMN IF NOT EXISTS told1_at TIMESTAMPTZ;
UPDATE it_deletion_marks SET told1_at = (told1_on + 1)::timestamptz WHERE told1_on IS NOT NULL AND told1_at IS NULL;

-- Kennung des Versands, dem telling_until gehört: Ein überholter Versand verschickt nichts mehr und setzt die Reservierung des
-- Nachfolgers nicht zurück.
ALTER TABLE it_deletion_marks ADD COLUMN IF NOT EXISTS telling_id UUID;

-- time_entries hat mit 570 einen weiteren Verweis auf Kostenstellen: Auslöser für zusammengeführte Stammdaten erneuern (Migration 390).
SELECT pdh_master_follow_install();
