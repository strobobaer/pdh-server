-- Schichtplan: externe Eintraege bekommen neben der Mobilnummer (phone) eine Festnetznummer.
ALTER TABLE plan_externals ADD COLUMN IF NOT EXISTS phone_landline TEXT NOT NULL DEFAULT '' CHECK (char_length(phone_landline) <= 40);
