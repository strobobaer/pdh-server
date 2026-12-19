-- D9c Ausfüllformulare: Ablage und Versand abgegebener Formulare durch Regeln (Auslöser-Modul D4).
-- Das Ereignis „form_submitted“ gehört zu einem abgegebenen Formular; die Zustellungen laufen über
-- report_deliveries mit report_kind = 'form' (Spalte gibt es seit 400). Keine neuen Rechte: Regeln verwalten
-- weiterhin nur Personen mit „Formulare verwalten“ (forms.admin).

ALTER TABLE doc_events ADD COLUMN IF NOT EXISTS form_instance_id uuid REFERENCES form_instances(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS doc_events_form_instance ON doc_events (form_instance_id) WHERE form_instance_id IS NOT NULL;
