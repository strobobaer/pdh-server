-- Messwerte an der Anlage selbst auswählen: Ein Feld des Anlagenstamms kann an genau den Anlagen
-- als Messwert (Checklistenpunkt, Reiter „Messwerte“) aufgenommen werden, an denen es jemand
-- ausdrücklich wählt. field_measures.opt_in = Messgröße gilt nur an Anlagen mit infra_measures.picked.
-- Bestehende Messgrößen bleiben unverändert (opt_in = false: gilt an allen Anlagen mit dem Feldsatz).
-- Nur hinzufügend und wiederholbar.
ALTER TABLE field_measures ADD COLUMN IF NOT EXISTS opt_in boolean NOT NULL DEFAULT false;
ALTER TABLE infra_measures ADD COLUMN IF NOT EXISTS picked boolean NOT NULL DEFAULT false;
