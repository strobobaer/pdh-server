-- Schichten der Abteilung (Anwender 01.01.2027): Prüfpläne „zu jedem Schichtbeginn“ richten sich nach den Schichten der
-- Abteilung der Anlage (internal/web/lab_trigger.go). Leer = wie die übergeordnete Abteilung, sonst alle aktiven Schichtmodelle.
ALTER TABLE departments ADD COLUMN IF NOT EXISTS shift_model_id UUID REFERENCES shift_models(id) ON DELETE SET NULL;
