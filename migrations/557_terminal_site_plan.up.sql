-- Lageplan-Auswahl Stufe 2 (Terminal und Kiosk): je Terminal, ob der Lageplan angeboten wird und womit er beginnt.
-- site_plan_mode: off = kein Lageplan, list = zusätzlich zur Liste (Vorgabe), plan = die Auswahl beginnt mit dem Lageplan.
-- site_plan_id:   Startplan; leer = der Plan der Anlage des Terminals. Ein Plan oberhalb dieser Anlage (Halle, Gelände)
--                 wird nur gezeigt, wenn er hier ausdrücklich gewählt ist.
-- site_plan_above_for: Anlage des Terminals, für die der Plan oberhalb ausdrücklich gewählt wurde. Steht das Terminal
--                 inzwischen woanders oder ist sie leer, gilt ein Plan oberhalb nicht.
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS site_plan_mode TEXT NOT NULL DEFAULT 'list'
    CHECK (site_plan_mode IN ('off', 'list', 'plan'));
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS site_plan_id UUID NULL REFERENCES infra_plans(id) ON DELETE SET NULL;
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS site_plan_above_for UUID NULL REFERENCES infrastructure(id) ON DELETE SET NULL;
