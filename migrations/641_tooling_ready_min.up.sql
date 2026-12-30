-- 641_tooling_ready_min.up.sql
-- Werkzeugarchiv: Warnung „zu wenig einsatzbereit“ für Kleinteile. Eingeschaltet wird sie je Werkzeugart (ab Werk aus), dort steht
-- auch die Mindestzahl; sie gilt für jedes Teil einzeln. Der Mindestbestand des Ersatzteils bleibt davon unberührt.
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS ready_warn BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS ready_min NUMERIC(12,3) CHECK (ready_min > 0);

-- Abweichung am Teil: leer = Zahl der Art, 0 = keine Warnung. ready_alerted_at: Dieses Unterschreiten ist schon gemeldet.
ALTER TABLE tooling_parts ADD COLUMN IF NOT EXISTS ready_min NUMERIC(12,3) CHECK (ready_min >= 0);
ALTER TABLE tooling_parts ADD COLUMN IF NOT EXISTS ready_alerted_at TIMESTAMPTZ;
