-- Umwandeln zwischen Vorgangsarten (0.82.101): die alte Adresse leitet auf den neuen
-- Datensatz weiter. Ketten (Ticket → Störung → Ticket) folgt recmove.Resolve.
CREATE TABLE IF NOT EXISTS record_moved (
  old_type text NOT NULL, old_id uuid NOT NULL,
  new_type text NOT NULL, new_id uuid NOT NULL,
  moved_at timestamptz NOT NULL DEFAULT now(), moved_by uuid REFERENCES users(id) ON DELETE SET NULL,
  PRIMARY KEY (old_type, old_id));
CREATE INDEX IF NOT EXISTS idx_record_moved_new ON record_moved (new_type, new_id);
