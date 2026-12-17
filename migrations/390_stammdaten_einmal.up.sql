-- 390_stammdaten_einmal.up.sql
--
-- Stammdaten nur einmal (0.90.0, Teil „Stammdaten zusammenführen“, 0.82.224):
--
-- 1. Hersteller: Die alten Freitexte `manufacturer` an Anlagen, Ersatzteilen und
--    IT-Geräten zeigen künftig immer auf einen Eintrag in „Hersteller & Lieferanten“
--    (business_partners). Eine Brücke (Auslöser) sorgt dafür, dass jeder Schreibweg –
--    Formular, Schnittstelle, Netzabgleich, Import – einen Hersteller nur noch über
--    manufacturer_id führt: Wer nur den Namen schreibt, bekommt den passenden Eintrag
--    (gleicher Name ohne Groß-/Kleinschreibung und Leerzeichen) oder einen neuen. Der
--    Text bleibt als Abbild des Namens stehen (Suche, ältere Versionen beim Rückweg).
--    Abweichende alte Texte landen vorher in master_data_legacy_text (verlustfrei).
-- 2. Kostenstelle: Reste des Freitexts infrastructure.cost_center_legacy_text, die
--    Migration 026 nicht zuordnen konnte, bekommen ihre Kostenstelle.
-- 3. Externe Firmen an Vorgängen (record_external_parties) werden mit dem Verzeichnis
--    verknüpft, wenn genau ein Eintrag denselben Namen trägt.
-- 4. Zusammenführen von Dubletten: merged_into_id an business_partners und cost_centers
--    (der zusammengeführte Eintrag bleibt inaktiv stehen und zeigt auf den behaltenen),
--    Protokoll master_data_merges.
--
-- Die Migration lässt sich wiederholen (IF NOT EXISTS, CREATE OR REPLACE, nur offene Zeilen).

-- ── Namen vergleichen ─────────────────────────────────────────────────────────────
-- pdh_master_norm: Vergleich ohne Groß-/Kleinschreibung und doppelte Leerzeichen.
CREATE OR REPLACE FUNCTION pdh_master_norm(t text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT lower(regexp_replace(btrim(coalesce(t, '')), '\s+', ' ', 'g'))
$$;

-- pdh_master_key: grober Schlüssel für Vorschläge möglicher Dubletten (nie für
-- automatische Zuordnungen): ohne Satzzeichen und ohne Rechtsform („Siemens AG“ = „siemens“).
CREATE OR REPLACE FUNCTION pdh_master_key(t text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT btrim(regexp_replace(
               regexp_replace(
                   ' ' || regexp_replace(pdh_master_norm(t), '[[:punct:]]+', ' ', 'g') || ' ',
                   ' (gmbh|mbh|ag|kg|kgaa|co|se|ug|ohg|gbr|ek|ltd|inc|llc|sa|sas|srl|spa|bv|nv|plc|corp|und|and)(?= )', ' ', 'g'),
               '\s+', ' ', 'g'))
$$;

CREATE INDEX IF NOT EXISTS idx_business_partners_norm ON business_partners (pdh_master_norm(name));
CREATE INDEX IF NOT EXISTS idx_cost_centers_norm ON cost_centers (pdh_master_norm(name));

-- ── Zusammenführen: Verweis und Protokoll ─────────────────────────────────────────
ALTER TABLE business_partners ADD COLUMN IF NOT EXISTS merged_into_id UUID REFERENCES business_partners(id) ON DELETE SET NULL;
ALTER TABLE business_partners ADD COLUMN IF NOT EXISTS merged_at TIMESTAMPTZ;
ALTER TABLE cost_centers ADD COLUMN IF NOT EXISTS merged_into_id UUID REFERENCES cost_centers(id) ON DELETE SET NULL;
ALTER TABLE cost_centers ADD COLUMN IF NOT EXISTS merged_at TIMESTAMPTZ;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'business_partners_merged_not_self') THEN
        ALTER TABLE business_partners ADD CONSTRAINT business_partners_merged_not_self CHECK (merged_into_id IS NULL OR merged_into_id <> id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'cost_centers_merged_not_self') THEN
        ALTER TABLE cost_centers ADD CONSTRAINT cost_centers_merged_not_self CHECK (merged_into_id IS NULL OR merged_into_id <> id);
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_business_partners_merged ON business_partners (merged_into_id) WHERE merged_into_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_cost_centers_merged ON cost_centers (merged_into_id) WHERE merged_into_id IS NOT NULL;

-- Protokoll jeder Zusammenführung. Kennungen ohne Fremdschlüssel: das Protokoll bleibt,
-- auch wenn ein Eintrag später endgültig gelöscht wird.
CREATE TABLE IF NOT EXISTS master_data_merges (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind            TEXT NOT NULL CHECK (kind IN ('partner', 'cost_center')),
    source_id       UUID NOT NULL,
    source_label    TEXT NOT NULL DEFAULT '',
    target_id       UUID NOT NULL,
    target_label    TEXT NOT NULL DEFAULT '',
    moved           JSONB NOT NULL DEFAULT '{}'::jsonb,  -- umgehängte Verweise je Tabelle
    kept            JSONB NOT NULL DEFAULT '{}'::jsonb,  -- Verweise, die festgeschrieben beim alten Eintrag bleiben
    dropped         JSONB NOT NULL DEFAULT '[]'::jsonb,  -- doppelte Verknüpfungen, die wegfielen (Zeile als JSON)
    filled          JSONB NOT NULL DEFAULT '[]'::jsonb,  -- leere Felder des behaltenen Eintrags, die ergänzt wurden
    reason          TEXT NOT NULL DEFAULT '',
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_by_name TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_master_data_merges_created ON master_data_merges (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_master_data_merges_source ON master_data_merges (kind, source_id);
CREATE INDEX IF NOT EXISTS idx_master_data_merges_target ON master_data_merges (kind, target_id);

-- Alte Freitexte, die beim Umstellen auf den Verzeichnisnamen überschrieben würden.
CREATE TABLE IF NOT EXISTS master_data_legacy_text (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    table_name  TEXT NOT NULL,
    column_name TEXT NOT NULL,
    row_id      UUID NOT NULL,
    value       TEXT NOT NULL,
    saved_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (table_name, column_name, row_id)
);

-- ── Hersteller: Eintrag zu einem Namen finden oder anlegen ────────────────────────
CREATE OR REPLACE FUNCTION pdh_partner_for_name(p_name text) RETURNS uuid
LANGUAGE plpgsql AS $$
DECLARE
    norm  text := pdh_master_norm(p_name);
    pid   uuid;
    pkind text;
BEGIN
    IF norm = '' THEN
        RETURN NULL;
    END IF;
    -- gleichzeitiges Anlegen desselben Namens: nur einer legt an
    PERFORM pg_advisory_xact_lock(hashtextextended('pdh_partner_name:' || norm, 0));
    SELECT id, kind INTO pid, pkind FROM business_partners
     WHERE merged_into_id IS NULL
       AND (pdh_master_norm(name) = norm OR (short_name <> '' AND pdh_master_norm(short_name) = norm))
     ORDER BY (pdh_master_norm(name) = norm) DESC, active DESC, (kind IN ('manufacturer', 'both')) DESC, created_at, id
     LIMIT 1;
    IF pid IS NULL THEN
        INSERT INTO business_partners (name, kind, partner_no, notes)
        VALUES (left(regexp_replace(btrim(p_name), '\s+', ' ', 'g'), 200), 'manufacturer',
                (SELECT 'P-' || lpad(v::text, greatest(5, length(v::text)), '0') FROM (SELECT nextval('business_partner_no_seq') AS v) s),
                'Aus dem Freitext „Hersteller“ übernommen.')
        RETURNING id INTO pid;
    ELSIF pkind = 'supplier' THEN
        UPDATE business_partners SET kind = 'both', updated_at = NOW() WHERE id = pid;
    END IF;
    RETURN pid;
END;
$$;

-- Brücke: manufacturer_id ist die Quelle, manufacturer der Name als Abbild.
CREATE OR REPLACE FUNCTION pdh_manufacturer_bridge() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pname text;
BEGIN
    IF NEW.manufacturer_id IS NULL THEN
        IF btrim(coalesce(NEW.manufacturer, '')) <> '' THEN
            NEW.manufacturer_id := pdh_partner_for_name(NEW.manufacturer);
        ELSE
            NEW.manufacturer := NULL;
            RETURN NEW;
        END IF;
    END IF;
    SELECT name INTO pname FROM business_partners WHERE id = NEW.manufacturer_id;
    IF pname IS NOT NULL THEN
        NEW.manufacturer := left(pname, 100);
    END IF;
    RETURN NEW;
END;
$$;

-- Vor dem Umstellen: abweichende alte Texte sichern (verlustfrei).
INSERT INTO master_data_legacy_text (table_name, column_name, row_id, value)
SELECT 'infrastructure', 'manufacturer', i.id, i.manufacturer FROM infrastructure i
  JOIN business_partners bp ON bp.id = i.manufacturer_id
 WHERE btrim(coalesce(i.manufacturer, '')) <> '' AND pdh_master_norm(i.manufacturer) <> pdh_master_norm(left(bp.name, 100))
ON CONFLICT (table_name, column_name, row_id) DO NOTHING;
INSERT INTO master_data_legacy_text (table_name, column_name, row_id, value)
SELECT 'spare_parts', 'manufacturer', p.id, p.manufacturer FROM spare_parts p
  JOIN business_partners bp ON bp.id = p.manufacturer_id
 WHERE btrim(coalesce(p.manufacturer, '')) <> '' AND pdh_master_norm(p.manufacturer) <> pdh_master_norm(left(bp.name, 100))
ON CONFLICT (table_name, column_name, row_id) DO NOTHING;
INSERT INTO master_data_legacy_text (table_name, column_name, row_id, value)
SELECT 'it_assets', 'manufacturer', a.id, a.manufacturer FROM it_assets a
  JOIN business_partners bp ON bp.id = a.manufacturer_id
 WHERE btrim(coalesce(a.manufacturer, '')) <> '' AND pdh_master_norm(a.manufacturer) <> pdh_master_norm(left(bp.name, 100))
ON CONFLICT (table_name, column_name, row_id) DO NOTHING;

DROP TRIGGER IF EXISTS trg_infrastructure_manufacturer ON infrastructure;
CREATE TRIGGER trg_infrastructure_manufacturer BEFORE INSERT OR UPDATE OF manufacturer, manufacturer_id ON infrastructure
    FOR EACH ROW EXECUTE FUNCTION pdh_manufacturer_bridge();
DROP TRIGGER IF EXISTS trg_spare_parts_manufacturer ON spare_parts;
CREATE TRIGGER trg_spare_parts_manufacturer BEFORE INSERT OR UPDATE OF manufacturer, manufacturer_id ON spare_parts
    FOR EACH ROW EXECUTE FUNCTION pdh_manufacturer_bridge();
DROP TRIGGER IF EXISTS trg_it_assets_manufacturer ON it_assets;
CREATE TRIGGER trg_it_assets_manufacturer BEFORE INSERT OR UPDATE OF manufacturer, manufacturer_id ON it_assets
    FOR EACH ROW EXECUTE FUNCTION pdh_manufacturer_bridge();

-- Bestand umstellen: die Brücke ordnet jeden offenen Freitext zu und zieht den Namen nach.
UPDATE infrastructure i SET manufacturer = i.manufacturer
 WHERE (i.manufacturer_id IS NULL AND btrim(coalesce(i.manufacturer, '')) <> '')
    OR (i.manufacturer_id IS NOT NULL AND i.manufacturer IS DISTINCT FROM (SELECT left(bp.name, 100) FROM business_partners bp WHERE bp.id = i.manufacturer_id));
UPDATE spare_parts p SET manufacturer = p.manufacturer
 WHERE (p.manufacturer_id IS NULL AND btrim(coalesce(p.manufacturer, '')) <> '')
    OR (p.manufacturer_id IS NOT NULL AND p.manufacturer IS DISTINCT FROM (SELECT left(bp.name, 100) FROM business_partners bp WHERE bp.id = p.manufacturer_id));
UPDATE it_assets a SET manufacturer = a.manufacturer
 WHERE (a.manufacturer_id IS NULL AND btrim(coalesce(a.manufacturer, '')) <> '')
    OR (a.manufacturer_id IS NOT NULL AND a.manufacturer IS DISTINCT FROM (SELECT left(bp.name, 100) FROM business_partners bp WHERE bp.id = a.manufacturer_id));

-- Umbenennen im Verzeichnis zieht das Abbild nach.
CREATE OR REPLACE FUNCTION pdh_partner_name_mirror() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.name IS DISTINCT FROM OLD.name THEN
        UPDATE infrastructure SET manufacturer = left(NEW.name, 100) WHERE manufacturer_id = NEW.id AND manufacturer IS DISTINCT FROM left(NEW.name, 100);
        UPDATE spare_parts    SET manufacturer = left(NEW.name, 100) WHERE manufacturer_id = NEW.id AND manufacturer IS DISTINCT FROM left(NEW.name, 100);
        UPDATE it_assets      SET manufacturer = left(NEW.name, 100) WHERE manufacturer_id = NEW.id AND manufacturer IS DISTINCT FROM left(NEW.name, 100);
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_business_partners_name_mirror ON business_partners;
CREATE TRIGGER trg_business_partners_name_mirror AFTER UPDATE OF name ON business_partners
    FOR EACH ROW EXECUTE FUNCTION pdh_partner_name_mirror();

-- ── Kostenstelle: Reste des alten Freitexts ───────────────────────────────────────
DO $$
DECLARE
    rec   RECORD;
    cc    UUID;
    owner UUID;
BEGIN
    SELECT id INTO owner FROM users WHERE active ORDER BY created_at, id LIMIT 1;
    FOR rec IN
        SELECT DISTINCT btrim(cost_center_legacy_text) AS val FROM infrastructure
         WHERE cost_center_id IS NULL AND btrim(coalesce(cost_center_legacy_text, '')) <> ''
    LOOP
        cc := NULL;
        SELECT id INTO cc FROM cost_centers
         WHERE merged_into_id IS NULL
           AND (pdh_master_norm(number) = pdh_master_norm(rec.val)
             OR pdh_master_norm(name) = pdh_master_norm(rec.val)
             OR pdh_master_norm(number || ' ' || name) = pdh_master_norm(rec.val)
             OR pdh_master_norm(number || ' - ' || name) = pdh_master_norm(rec.val))
         ORDER BY (pdh_master_norm(number) = pdh_master_norm(rec.val)) DESC, active DESC, created_at, id
         LIMIT 1;
        IF cc IS NULL AND owner IS NOT NULL AND NOT EXISTS (SELECT 1 FROM cost_centers WHERE number = left(rec.val, 20)) THEN
            INSERT INTO cost_centers (number, name, created_by, description)
            VALUES (left(rec.val, 20), left(rec.val, 255), owner, 'Aus dem alten Freitext „Kostenstelle“ der Anlagen übernommen.')
            RETURNING id INTO cc;
        END IF;
        IF cc IS NOT NULL THEN
            UPDATE infrastructure SET cost_center_id = cc
             WHERE cost_center_id IS NULL AND btrim(cost_center_legacy_text) = rec.val;
        END IF;
    END LOOP;
END $$;

-- ── Externe Firmen an Vorgängen: mit dem Verzeichnis verknüpfen ───────────────────
UPDATE record_external_parties rp SET partner_id = m.pid
  FROM (
    SELECT x.id, min(bp.id::text)::uuid AS pid
      FROM record_external_parties x
      JOIN business_partners bp
        ON bp.merged_into_id IS NULL
       AND pdh_master_norm(bp.name) = pdh_master_norm(CASE WHEN x.kind = 'company' THEN x.name ELSE x.company END)
     WHERE x.partner_id IS NULL
       AND btrim(CASE WHEN x.kind = 'company' THEN x.name ELSE x.company END) <> ''
     GROUP BY x.id
    HAVING count(*) = 1
  ) m
 WHERE rp.id = m.id;

-- ── Zusammengeführte Einträge bleiben aus ───────────────────────────────────────
-- Eine Dublette, die in einen anderen Eintrag zusammengeführt wurde, lässt sich auf keinem
-- Weg wieder einschalten (Formular, Schnittstelle, Abgleich): Sie trägt keine Verweise mehr.
CREATE OR REPLACE FUNCTION pdh_master_merged_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.merged_into_id IS NOT NULL AND NEW.active THEN
        RAISE EXCEPTION 'Dieser Eintrag wurde mit einem anderen zusammengeführt und bleibt ausgeschaltet.'
            USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS trg_business_partners_merged_guard ON business_partners;
CREATE TRIGGER trg_business_partners_merged_guard
    BEFORE INSERT OR UPDATE OF active, merged_into_id ON business_partners
    FOR EACH ROW EXECUTE FUNCTION pdh_master_merged_guard();
DROP TRIGGER IF EXISTS trg_cost_centers_merged_guard ON cost_centers;
CREATE TRIGGER trg_cost_centers_merged_guard
    BEFORE INSERT OR UPDATE OF active, merged_into_id ON cost_centers
    FOR EACH ROW EXECUTE FUNCTION pdh_master_merged_guard();