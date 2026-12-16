-- Schichtplan: freie Einträge für Personen ohne Benutzerkonto und externe Firmen,
-- je Tag in einer Schicht oder einem Sonderdienst.
CREATE TABLE IF NOT EXISTS plan_externals (
    id            UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    date          DATE NOT NULL,
    shift_id      UUID REFERENCES shift_definitions(id) ON DELETE CASCADE,
    duty_type_id  UUID REFERENCES duty_types(id) ON DELETE CASCADE,
    name          TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    phone         TEXT NOT NULL DEFAULT '' CHECK (char_length(phone) <= 40),
    -- leer = für alle Abteilungen (nur mit Planungsrecht überall anzulegen)
    department_id UUID REFERENCES departments(id) ON DELETE CASCADE,
    created_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT plan_externals_target CHECK ((shift_id IS NULL) <> (duty_type_id IS NULL))
);

CREATE INDEX IF NOT EXISTS plan_externals_date ON plan_externals (date);
