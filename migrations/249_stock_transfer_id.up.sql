-- 249_stock_transfer_id.up.sql
-- Umbuchen mit beiden Seiten (0.82.103).
--
-- Bis 0.82.102 buchte die Art „transfer“ nur am Quellort ab, am Ziel kam nichts an.
-- Eine Umbuchung besteht jetzt je Position aus zwei Bewegungen: Art „transfer“ an der
-- Quelle und Art „in“ am Ziel. transfer_id ist für alle Bewegungen einer Umbuchung gleich.
--
-- Bestand: Alte einseitige Umlagerungen behalten transfer_id NULL – wohin das Material
-- ging, ist nicht bekannt. Nur hinzufügend.

ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS transfer_id uuid;

CREATE INDEX IF NOT EXISTS idx_stock_movements_transfer ON stock_movements (transfer_id)
    WHERE transfer_id IS NOT NULL;
