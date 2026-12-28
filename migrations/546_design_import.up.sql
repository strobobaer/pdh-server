-- Design-Arbeitsplatz: mitgelieferte Schriften und Import (0.82.479). Nur hinzufügend und wiederholbar.
-- Textfolie: Inter und Roboto kommen vom PDH selbst; die Beschränkung bleibt der zweite Riegel gegen fremde Zeichen.
ALTER TABLE terminal_slides DROP CONSTRAINT IF EXISTS terminal_slides_text_font_check;
ALTER TABLE terminal_slides ADD CONSTRAINT terminal_slides_text_font_check
    CHECK (text_font IN ('', 'system', 'arial', 'verdana', 'serif', 'mono', 'inter', 'roboto'));

-- Importierte Schriften: geprüftes, neu aufgebautes TrueType. Der Schlüssel kommt aus dem Inhalt, dieselbe Schrift hat in
-- jedem PDH denselben. Neu importiert ist sie gesperrt, bis jemand die Lizenz bestätigt.
CREATE TABLE IF NOT EXISTS design_fonts (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    key         text NOT NULL UNIQUE CHECK (key ~ '^f[0-9a-f]{12}$'),
    name        text NOT NULL,
    copyright   text NOT NULL DEFAULT '',
    license     text NOT NULL DEFAULT '',
    license_url text NOT NULL DEFAULT '',
    regular     bytea NOT NULL,
    bold        bytea,
    -- Der Urheber behält sich den Namen vor (OFL „Reserved Font Name“): Anzeige „auf Basis von …“, in der Datei steht ein neutraler Name.
    reserved    boolean NOT NULL DEFAULT false,
    -- Sprachen, deren Buchstaben im normalen oder im fetten Schnitt fehlen (beim Einlesen geprüft)
    missing     text[] NOT NULL DEFAULT '{}',
    active      boolean NOT NULL DEFAULT false,
    created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    accepted_by uuid REFERENCES users(id) ON DELETE SET NULL,
    accepted_at timestamptz
);

-- Importierte Bausteine und Formatvorlagen (reine Daten, vor dem Speichern geprüft).
CREATE TABLE IF NOT EXISTS design_library (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind       text NOT NULL CHECK (kind IN ('block', 'style')),
    name       text NOT NULL,
    payload    jsonb NOT NULL,
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, name)
);
