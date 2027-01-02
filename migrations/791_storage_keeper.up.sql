-- 791_storage_keeper.up.sql
--
-- Verantwortliche Person eines Lagerorts (internal/web/storage_keeper.go). Sie gilt auch für alle Unterorte ohne eigenen
-- Eintrag und bekommt eine Nachricht, wenn jemand in der PDH-App Material oder ein Werkzeug neu anlegt, um es zu
-- vervollständigen. Leer: die Bereichsadministratoren des Lagers bzw. der Werkzeuge.
-- bm_responsible_id bleibt davon getrennt: Das ist die Ausgabestelle der Betriebsmittel (Leihen).
ALTER TABLE storage_nodes ADD COLUMN IF NOT EXISTS keeper_id uuid REFERENCES users(id) ON DELETE SET NULL;
