-- 550_tooling_usage.up.sql
-- Werkzeugarchiv, Paket 2 (0.82.488): Laufleistung und Wechselintervalle. Je Art beliebige Einheiten
-- (Betriebsstunden, Laufmeter, m³ …), Intervalle je Art oder je Werkzeug, Werte je Einsatz. Regelfall ist
-- die Eingabe von Hand beim Ausbau; ein Zähler der Anlage ist nur ein Vorschlag, geschätzt wird nie. Fehlt ein
-- Wert, gibt es keine Zeile oder value ist leer – nie 0. Nur hinzufügend; ältere Server ignorieren die Tabellen.

CREATE TABLE IF NOT EXISTS tooling_units (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name       VARCHAR(60) NOT NULL,
    short      VARCHAR(12) NOT NULL,
    active     BOOLEAN NOT NULL DEFAULT true,
    sort       INTEGER NOT NULL DEFAULT 100,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_units_name_uq ON tooling_units (lower(name));

-- Einheiten einer Art; main = Haupteinheit (steht zuerst); every = Intervall bis zum Wechsel.
CREATE TABLE IF NOT EXISTS tooling_kind_units (
    kind_id UUID NOT NULL REFERENCES tooling_kinds(id) ON DELETE CASCADE,
    unit_id UUID NOT NULL REFERENCES tooling_units(id) ON DELETE RESTRICT,
    main    BOOLEAN NOT NULL DEFAULT false,
    every   NUMERIC(14,3) CHECK (every > 0),
    PRIMARY KEY (kind_id, unit_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS tooling_kind_units_main_uq ON tooling_kind_units (kind_id) WHERE main;

ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS every_days INTEGER CHECK (every_days > 0);
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS warn_percent INTEGER NOT NULL DEFAULT 90 CHECK (warn_percent BETWEEN 1 AND 100);
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS make_task BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS responsible_to UUID REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE tooling_kinds ADD COLUMN IF NOT EXISTS responsible_group_id UUID REFERENCES user_groups(id) ON DELETE SET NULL;

-- Je Werkzeug: eigenes Intervall (leer = Vorgabe der Art) und Laufleistung vor der Übernahme ins PDH.
CREATE TABLE IF NOT EXISTS tooling_item_units (
    item_id     UUID NOT NULL REFERENCES tooling_items(id) ON DELETE CASCADE,
    unit_id     UUID NOT NULL REFERENCES tooling_units(id) ON DELETE RESTRICT,
    every       NUMERIC(14,3) CHECK (every > 0),
    start_value NUMERIC(14,3) CHECK (start_value >= 0),
    PRIMARY KEY (item_id, unit_id)
);
ALTER TABLE tooling_items ADD COLUMN IF NOT EXISTS every_days INTEGER CHECK (every_days > 0);

-- Zähler der Anlage, aus dem der Vorschlag kommt.
CREATE TABLE IF NOT EXISTS tooling_place_sources (
    place_id UUID NOT NULL REFERENCES tooling_places(id) ON DELETE CASCADE,
    unit_id  UUID NOT NULL REFERENCES tooling_units(id) ON DELETE RESTRICT,
    field_id UUID NOT NULL REFERENCES field_defs(id) ON DELETE CASCADE,
    PRIMARY KEY (place_id, unit_id)
);

-- Laufleistung eines Einsatzes. Läuft er noch, ist es ein von Hand eingetragener Zwischenstand (noted_at).
CREATE TABLE IF NOT EXISTS tooling_use_values (
    use_id           UUID NOT NULL REFERENCES tooling_uses(id) ON DELETE CASCADE,
    unit_id          UUID NOT NULL REFERENCES tooling_units(id) ON DELETE RESTRICT,
    value            NUMERIC(14,3) NOT NULL CHECK (value >= 0),
    source           VARCHAR(10) NOT NULL DEFAULT 'hand' CHECK (source IN ('hand', 'meter')),
    start_reading_id UUID REFERENCES asset_readings(id) ON DELETE SET NULL,
    end_reading_id   UUID REFERENCES asset_readings(id) ON DELETE SET NULL,
    noted_at         TIMESTAMPTZ NOT NULL,
    noted_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (use_id, unit_id)
);

-- Je Einsatz und Anlass genau eine Meldung bzw. Aufgabe.
CREATE TABLE IF NOT EXISTS tooling_alerts (
    use_id     UUID NOT NULL REFERENCES tooling_uses(id) ON DELETE CASCADE,
    kind       VARCHAR(10) NOT NULL CHECK (kind IN ('soon', 'due', 'missing', 'meter', 'task')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (use_id, kind)
);

ALTER TABLE tooling_uses ADD COLUMN IF NOT EXISTS due_on DATE;
ALTER TABLE tooling_uses ADD COLUMN IF NOT EXISTS change_task_id UUID REFERENCES tasks(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_tooling_uses_task ON tooling_uses (change_task_id) WHERE change_task_id IS NOT NULL;

-- Frist in Tagen: der Nachlauf der Arbeitstage prüft geänderte Einsätze (duedate, Art tooling_use).
DROP TRIGGER IF EXISTS trg_pdh_due_tooling_uses ON tooling_uses;
CREATE TRIGGER trg_pdh_due_tooling_uses AFTER INSERT OR UPDATE OF due_on, ended_at, voided_at ON tooling_uses
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'tooling_use');

-- Zuwachs eines Zählers der Anlage zwischen zwei Zeitpunkten. Ausgang ist der Stand zu genau p_from (exact),
-- sonst der erste danach: Was vor p_from lief, zählt nie mit, der Zuwachs ist dann ein Mindestwert. Dieselbe Minute gilt
-- nur dann als derselbe Zeitpunkt, wenn p_from oder die Ablesung auf die volle Minute steht (Eingabe ohne Sekunden).
-- Addiert werden die Anstiege; ein Eintrag „Zählertausch“ setzt nur neu an. Verbrauch: Summe der Einträge nach dem
-- Ausgang (der erste Eintrag danach kann noch Verbrauch von vorher enthalten). Ohne neueren Stand ist used leer.
CREATE OR REPLACE FUNCTION tooling_meter(p_infra UUID, p_field UUID, p_from TIMESTAMPTZ, p_to TIMESTAMPTZ)
RETURNS TABLE (used DOUBLE PRECISION, exact BOOLEAN, start_id UUID, start_at TIMESTAMPTZ, end_id UUID, end_at TIMESTAMPTZ) AS $$
    WITH art AS (
        SELECT COALESCE((SELECT m.kind FROM field_measures m WHERE m.field_id = p_field), 'counter') = 'consumption' AS summe
    ), r AS (
        SELECT id, measured_at, value_num, meter_reset, ROW_NUMBER() OVER w AS nr, LAG(value_num) OVER w AS prev,
               measured_at = p_from OR (date_trunc('minute', measured_at) = date_trunc('minute', p_from)
                   AND (measured_at = date_trunc('minute', measured_at) OR p_from = date_trunc('minute', p_from))) AS exact
          FROM asset_readings
         WHERE infrastructure_id = p_infra AND field_id = p_field AND voided_at IS NULL AND value_num IS NOT NULL
           AND (measured_at >= p_from OR measured_at = date_trunc('minute', p_from)) AND measured_at <= p_to
        WINDOW w AS (ORDER BY measured_at, entered_at, id)
    ), b AS ( -- genau p_from vor derselben Minute; mehrere gleichwertige: der letzte
        SELECT id, measured_at, nr, exact FROM r ORDER BY exact DESC, measured_at = p_from DESC, CASE WHEN exact THEN -nr ELSE nr END LIMIT 1
    ), e AS (
        SELECT id, measured_at, nr FROM r ORDER BY nr DESC LIMIT 1
    )
    SELECT (SELECT SUM(CASE WHEN art.summe THEN r.value_num WHEN r.meter_reset THEN 0 ELSE GREATEST(r.value_num - r.prev, 0) END) FROM r WHERE r.nr > b.nr)::float8,
           b.exact, b.id, b.measured_at, e.id, e.measured_at
      FROM art, b, e WHERE e.nr > b.nr
$$ LANGUAGE sql STABLE;

-- Vorgaben nur beim ersten Lauf. Bestehende Arten bekommen Betriebsstunden als Haupteinheit, ohne Intervall.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tooling_units) THEN
        INSERT INTO tooling_units (name, short, sort) VALUES
            ('Betriebsstunden', 'h', 10), ('Laufmeter', 'm', 20), ('Kubikmeter', 'm³', 30), ('Stück', 'Stk.', 40), ('Schnitte', 'Schn.', 50);
        INSERT INTO tooling_kind_units (kind_id, unit_id, main)
        SELECT k.id, u.id, true FROM tooling_kinds k CROSS JOIN tooling_units u WHERE u.name = 'Betriebsstunden';
    END IF;
END $$;

-- Verweise der neuen Tabellen folgen beim Zusammenführen von Stammdaten
SELECT pdh_master_follow_install();
