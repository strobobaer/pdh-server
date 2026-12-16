-- 265_asset_links.up.sql
-- Verknüpfungen zwischen Geräten und ihrer Umgebung (Betriebsmittel Teil 1,
-- Entwurf 5.2): Standort (located_at), „Gehört zu“ (part_of), „Versorgt“
-- (supplies) und „braucht Teil“ (uses_part, Material aus dem Lagerstamm).
-- Art und Kennung beider Enden stehen in der Zeile; es gibt bewusst keine
-- Fremdschlüssel auf die Ziele und keinen CHECK auf die Art, damit Schritt B
-- weitere Arten ohne Umbau ergänzen kann. Die Art prüft das Programm.
-- Löschen einer Anlage oder eines Teils räumt die Verknüpfungen auf und
-- schreibt an der Gegenseite eine Historienzeile (nur Kennungen, die Anzeige
-- setzt die Namen je Betrachter ein).

CREATE TABLE IF NOT EXISTS asset_links (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    from_kind   TEXT NOT NULL,
    from_id     UUID NOT NULL,
    to_kind     TEXT NOT NULL,
    to_id       UUID NOT NULL,
    role        TEXT NOT NULL CHECK (role IN ('located_at', 'part_of', 'supplies', 'uses_part')),
    note        TEXT NOT NULL DEFAULT '',
    position    TEXT NOT NULL DEFAULT '',
    qty         NUMERIC(14,3),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    CONSTRAINT asset_links_unique UNIQUE (from_kind, from_id, role, to_kind, to_id),
    CONSTRAINT asset_links_not_self CHECK ((from_kind, from_id) <> (to_kind, to_id)),
    -- Menge nur bei „braucht Teil“ und dann größer 0
    CONSTRAINT asset_links_qty CHECK (
        (role = 'uses_part' AND qty IS NOT NULL AND qty > 0)
        OR (role <> 'uses_part' AND qty IS NULL))
);

CREATE INDEX IF NOT EXISTS idx_asset_links_from ON asset_links (from_kind, from_id, role);
CREATE INDEX IF NOT EXISTS idx_asset_links_to   ON asset_links (to_kind, to_id, role);
-- Ein Gerät hat höchstens einen Standort.
CREATE UNIQUE INDEX IF NOT EXISTS idx_asset_links_located_once
    ON asset_links (from_kind, from_id) WHERE role = 'located_at';

-- Anlage endgültig gelöscht: Historie an der Gegenseite, dann Verknüpfungen weg.
CREATE OR REPLACE FUNCTION pdh_asset_links_on_infra_delete() RETURNS trigger AS $$
BEGIN
    -- Gegenseite eines gelöschten Geräts (z. B. Halle): „linked_<Rolle>“
    INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
    SELECT 'infrastructure', l.to_id, 'update', 'linked_' || l.role, OLD.id::text, '', '', NULL
    FROM asset_links l
    WHERE l.from_kind = 'infrastructure' AND l.from_id = OLD.id
      AND l.to_kind = 'infrastructure' AND l.to_id <> OLD.id;
    -- Gerät eines gelöschten Ziels (z. B. Stapler in gelöschter Halle): „link_<Rolle>“
    INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
    SELECT 'infrastructure', l.from_id, 'update', 'link_' || l.role, OLD.id::text, '', '', NULL
    FROM asset_links l
    WHERE l.to_kind = 'infrastructure' AND l.to_id = OLD.id
      AND l.from_kind = 'infrastructure' AND l.from_id <> OLD.id;
    DELETE FROM asset_links
    WHERE (from_kind = 'infrastructure' AND from_id = OLD.id)
       OR (to_kind = 'infrastructure' AND to_id = OLD.id);
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_asset_links_infra_delete ON infrastructure;
CREATE TRIGGER trg_asset_links_infra_delete
    AFTER DELETE ON infrastructure
    FOR EACH ROW EXECUTE FUNCTION pdh_asset_links_on_infra_delete();

-- Ersatzteil endgültig gelöscht: „braucht Teil“-Zeilen weg, Historie am Gerät.
CREATE OR REPLACE FUNCTION pdh_asset_links_on_part_delete() RETURNS trigger AS $$
BEGIN
    INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
    SELECT 'infrastructure', l.from_id, 'update', 'link_uses_part', OLD.id::text, '', '', NULL
    FROM asset_links l
    WHERE l.to_kind = 'spare_part' AND l.to_id = OLD.id AND l.from_kind = 'infrastructure';
    DELETE FROM asset_links WHERE to_kind = 'spare_part' AND to_id = OLD.id;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_asset_links_part_delete ON spare_parts;
CREATE TRIGGER trg_asset_links_part_delete
    AFTER DELETE ON spare_parts
    FOR EACH ROW EXECUTE FUNCTION pdh_asset_links_on_part_delete();

-- feldsaetze:begin
-- Mitgelieferte Feldsätze (Modul infrastructure). Je Satz nur, wenn es keinen
-- aktiven Feldsatz gleichen Namens gibt; dann wird nichts angehängt.
-- Materialangaben (Nennweite, Länge, Druck, Medium) stehen im Lagerstamm,
-- nicht hier.

DO $$
DECLARE sid UUID; fid UUID;
BEGIN
    IF EXISTS (SELECT 1 FROM field_sets WHERE module = 'infrastructure' AND active AND lower(name) = lower('Fahrzeug')) THEN
        RETURN;
    END IF;
    INSERT INTO field_sets (id, module, name, description, auto_match, sort_order)
    VALUES (pdh_uuid_v7(), 'infrastructure', 'Fahrzeug', 'Stapler, Radlader, Pkw, Lkw', 'vehicle', 110) RETURNING id INTO sid;
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
    VALUES (pdh_uuid_v7(), sid, 'Fahrzeugart', 'select', '', 10) RETURNING id INTO fid;
    INSERT INTO field_options (id, field_id, value, sort_order)
    SELECT pdh_uuid_v7(), fid, v, ord * 10
    FROM unnest(ARRAY['Stapler elektro','Stapler diesel','Stapler Gas','Radlader','Pkw','Lkw','Transporter','Sonstiges']) WITH ORDINALITY AS t(v, ord);
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
    VALUES (pdh_uuid_v7(), sid, 'Kennzeichen', 'text', '', 20);
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
    VALUES (pdh_uuid_v7(), sid, 'Antrieb', 'select', '', 30) RETURNING id INTO fid;
    INSERT INTO field_options (id, field_id, value, sort_order)
    SELECT pdh_uuid_v7(), fid, v, ord * 10
    FROM unnest(ARRAY['Diesel','Benzin','Elektro','Gas','Hybrid']) WITH ORDINALITY AS t(v, ord);
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order) VALUES
        (pdh_uuid_v7(), sid, 'Tankinhalt', 'number', 'l', 40),
        (pdh_uuid_v7(), sid, 'Akkukapazität', 'number', 'kWh', 50),
        (pdh_uuid_v7(), sid, 'Baujahr', 'number', '', 60);
END $$;

DO $$
DECLARE sid UUID; fid UUID;
BEGIN
    IF EXISTS (SELECT 1 FROM field_sets WHERE module = 'infrastructure' AND active AND lower(name) = lower('Druckgerät')) THEN
        RETURN;
    END IF;
    INSERT INTO field_sets (id, module, name, description, auto_match, sort_order)
    VALUES (pdh_uuid_v7(), 'infrastructure', 'Druckgerät', 'Kompressor, Druckbehälter, Trockner', 'pressure_device', 111) RETURNING id INTO sid;
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
    VALUES (pdh_uuid_v7(), sid, 'Geräteart', 'select', '', 10) RETURNING id INTO fid;
    INSERT INTO field_options (id, field_id, value, sort_order)
    SELECT pdh_uuid_v7(), fid, v, ord * 10
    FROM unnest(ARRAY['Kompressor','Druckbehälter','Trockner','Sonstiges']) WITH ORDINALITY AS t(v, ord);
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order) VALUES
        (pdh_uuid_v7(), sid, 'Max. Betriebsdruck', 'number', 'bar', 20),
        (pdh_uuid_v7(), sid, 'Volumen', 'number', 'l', 30),
        (pdh_uuid_v7(), sid, 'Baujahr', 'number', '', 40);
END $$;

DO $$
DECLARE sid UUID; fid UUID; ende TEXT; n INT := 0;
BEGIN
    IF EXISTS (SELECT 1 FROM field_sets WHERE module = 'infrastructure' AND active AND lower(name) = lower('Schlauchleitung')) THEN
        RETURN;
    END IF;
    INSERT INTO field_sets (id, module, name, description, auto_match, sort_order)
    VALUES (pdh_uuid_v7(), 'infrastructure', 'Schlauchleitung', 'Angaben zur einzelnen Leitung; der Schlauch selbst steht im Lagerstamm', 'hose', 112) RETURNING id INTO sid;
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order) VALUES
        (pdh_uuid_v7(), sid, 'Herstelldatum', 'date', '', 10),
        (pdh_uuid_v7(), sid, 'Einbaudatum', 'date', '', 20),
        (pdh_uuid_v7(), sid, 'Hersteller-/Chargennummer', 'text', '', 30),
        (pdh_uuid_v7(), sid, 'Wechselturnus', 'number', 'Monate', 40);
    -- Anschlüsse je Ende A und B
    FOREACH ende IN ARRAY ARRAY['A','B'] LOOP
        n := n + 1;
        INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
        VALUES (pdh_uuid_v7(), sid, 'Anschluss ' || ende || ' Bauform', 'select', '', 100 + n * 10) RETURNING id INTO fid;
        INSERT INTO field_options (id, field_id, value, sort_order)
        SELECT pdh_uuid_v7(), fid, v, ord * 10
        FROM unnest(ARRAY['DKOL','DKOS','CEL','CES','BSP','NPT','JIC','ORFS','SAE-Flansch','Steckkupplung','Sonstiges']) WITH ORDINALITY AS t(v, ord);
        INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
        VALUES (pdh_uuid_v7(), sid, 'Anschluss ' || ende || ' Größe/Gewinde', 'text', '', 101 + n * 10);
        INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
        VALUES (pdh_uuid_v7(), sid, 'Anschluss ' || ende || ' Winkel', 'select', '', 102 + n * 10) RETURNING id INTO fid;
        INSERT INTO field_options (id, field_id, value, sort_order)
        SELECT pdh_uuid_v7(), fid, v, ord * 10
        FROM unnest(ARRAY['gerade','45°','90°']) WITH ORDINALITY AS t(v, ord);
        INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order)
        VALUES (pdh_uuid_v7(), sid, 'Anschluss ' || ende || ' Anschlussstelle', 'text', '', 103 + n * 10);
    END LOOP;
END $$;

DO $$
DECLARE sid UUID;
BEGIN
    IF EXISTS (SELECT 1 FROM field_sets WHERE module = 'infrastructure' AND active AND lower(name) = lower('Brandmeldeanlage')) THEN
        RETURN;
    END IF;
    -- ohne automatische Zuordnung: von Hand an die Anlage hängen
    INSERT INTO field_sets (id, module, name, description, auto_match, sort_order)
    VALUES (pdh_uuid_v7(), 'infrastructure', 'Brandmeldeanlage', 'Angaben zur Brandmeldeanlage', '', 113) RETURNING id INTO sid;
    INSERT INTO field_defs (id, field_set_id, name, field_type, unit, sort_order) VALUES
        (pdh_uuid_v7(), sid, 'Errichter', 'text', '', 10),
        (pdh_uuid_v7(), sid, 'Anzahl Melder', 'number', '', 20),
        (pdh_uuid_v7(), sid, 'Meldergruppen', 'number', '', 30),
        (pdh_uuid_v7(), sid, 'Aufschaltung Feuerwehr', 'checkbox', '', 40),
        (pdh_uuid_v7(), sid, 'Wartungsfirma', 'text', '', 50);
END $$;
-- feldsaetze:end
