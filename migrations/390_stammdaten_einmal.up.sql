-- 390_stammdaten_einmal.up.sql
--
-- Stammdaten nur einmal (0.90.0, Teil „Stammdaten zusammenführen“, 0.82.224):
--
-- 1. Hersteller: Die alten Freitexte `manufacturer` an Anlagen, Ersatzteilen und
--    IT-Geräten zeigen künftig immer auf einen Eintrag in „Hersteller & Lieferanten“
--    (business_partners). Eine Brücke (Auslöser) sorgt dafür, dass jeder Schreibweg –
--    Formular, Schnittstelle, Netzabgleich, Import – einen Hersteller nur noch über
--    manufacturer_id führt: Wer nur den Namen schreibt, bekommt den passenden vorhandenen
--    Eintrag (gleicher Name ohne Groß-/Kleinschreibung und Leerzeichen); ohne Treffer bleibt
--    der Name Freitext ohne Verknüpfung – neue Hersteller legt außerhalb dieser Migration nur
--    an, wer das Verzeichnis bearbeiten darf („+“). Platzhalter („-“, „?“, „k. A.“,
--    „unbekannt“ …) werden nie Hersteller. Der Text bleibt als Abbild des Namens stehen.
--    Abweichende alte Texte landen vorher in master_data_legacy_text (verlustfrei).
-- 2. Kostenstelle: Reste des Freitexts infrastructure.cost_center_legacy_text, die
--    Migration 026 nicht zuordnen konnte, bekommen ihre Kostenstelle (nur eindeutige).
-- 3. Externe Firmen an Vorgängen (record_external_parties) werden mit dem Verzeichnis
--    verknüpft, wenn genau ein Eintrag denselben Namen trägt.
-- 4. Zusammenführen von Dubletten: merged_into_id an business_partners und cost_centers
--    (der zusammengeführte Eintrag bleibt inaktiv stehen und zeigt auf den behaltenen),
--    Protokoll master_data_merges. Neue Verweise auf einen zusammengeführten Eintrag biegt
--    ein Auslöser still auf den behaltenen um (pdh_master_ref_follow).
--
-- Bestand wird mengenbasiert umgestellt (Hilfstabellen je Name), nicht Zeile für Zeile.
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
CREATE INDEX IF NOT EXISTS idx_business_partners_norm_short ON business_partners (pdh_master_norm(short_name)) WHERE short_name <> '';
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

-- ── Platzhalter: „-“, „?“, „k. A.“, „unbekannt“ … sind kein Hersteller ───────────
CREATE OR REPLACE FUNCTION pdh_master_placeholder(t text) RETURNS boolean
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT pdh_master_norm(t) !~ '[[:alnum:]]'
        OR pdh_master_norm(t) IN ('k.a.', 'k. a.', 'k.a', 'ka', 'n/a', 'n.a.', 'na', 'unbekannt', 'unknown',
                                  'kein', 'keine', 'keiner', 'none', 'ohne', 'x', 'xx', 'xxx', 'null', 'leer',
                                  'tbd', 'diverse', 'div.', 'sonstige', 'sonstiges')
$$;

-- ── Hersteller: vorhandenen Eintrag zu einem Namen finden ─────────────────────────
-- Legt nie etwas an: Neue Hersteller entstehen nur in dieser Migration (aus dem Bestand) und
-- über „+“ mit dem Recht „Verzeichnis bearbeiten“. Ein unbekannter Name bleibt Freitext ohne
-- Verknüpfung, ein Platzhalter ebenso. Ausgeblendete (gelöschte) Einträge zählen nicht.
CREATE OR REPLACE FUNCTION pdh_partner_for_name(p_name text) RETURNS uuid
LANGUAGE plpgsql STABLE AS $$
DECLARE
    norm text := pdh_master_norm(p_name);
    pid  uuid;
BEGIN
    IF pdh_master_placeholder(p_name) THEN
        RETURN NULL;
    END IF;
    SELECT id INTO pid FROM business_partners
     WHERE merged_into_id IS NULL AND hidden_at IS NULL AND pdh_master_norm(name) = norm
     ORDER BY active DESC, (kind IN ('manufacturer', 'both')) DESC, created_at, id
     LIMIT 1;
    IF pid IS NULL THEN
        SELECT id INTO pid FROM business_partners
         WHERE merged_into_id IS NULL AND hidden_at IS NULL AND short_name <> '' AND pdh_master_norm(short_name) = norm
         ORDER BY active DESC, (kind IN ('manufacturer', 'both')) DESC, created_at, id
         LIMIT 1;
    END IF;
    RETURN pid;
END;
$$;

-- Brücke: manufacturer_id ist die Quelle, manufacturer der Name als Abbild. Ein Name ohne
-- passenden Eintrag bleibt als Freitext stehen (manufacturer_id leer).
CREATE OR REPLACE FUNCTION pdh_manufacturer_bridge() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pname text;
BEGIN
    IF NEW.manufacturer_id IS NULL THEN
        -- Verknüpfung entfernt, Text unverändert: der alte Name geht mit
        IF TG_OP = 'UPDATE' AND OLD.manufacturer_id IS NOT NULL AND NEW.manufacturer IS NOT DISTINCT FROM OLD.manufacturer THEN
            NEW.manufacturer := NULL;
            RETURN NEW;
        END IF;
        IF btrim(coalesce(NEW.manufacturer, '')) = '' THEN
            NEW.manufacturer := NULL;
            RETURN NEW;
        END IF;
        NEW.manufacturer_id := pdh_partner_for_name(NEW.manufacturer);
        IF NEW.manufacturer_id IS NULL THEN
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

-- Bestand umstellen (mengenbasiert): jeder offene Freitext bekommt seinen Eintrag – einen
-- vorhandenen mit gleichem Namen oder Kurznamen, sonst einen neuen Hersteller. Platzhalter
-- bleiben Freitext.
DROP TABLE IF EXISTS pg_temp.pdh390_mfr;
CREATE TEMP TABLE pdh390_mfr ON COMMIT DROP AS
SELECT DISTINCT ON (pdh_master_norm(t)) pdh_master_norm(t) AS norm,
       left(regexp_replace(btrim(t), '\s+', ' ', 'g'), 200) AS label, NULL::uuid AS pid, false AS created
  FROM (SELECT manufacturer AS t FROM infrastructure WHERE manufacturer_id IS NULL
        UNION ALL SELECT manufacturer FROM spare_parts WHERE manufacturer_id IS NULL
        UNION ALL SELECT manufacturer FROM it_assets WHERE manufacturer_id IS NULL) s
 WHERE btrim(coalesce(t, '')) <> '' AND NOT pdh_master_placeholder(t)
 ORDER BY pdh_master_norm(t), regexp_replace(btrim(t), '\s+', ' ', 'g');
CREATE UNIQUE INDEX ON pdh390_mfr (norm);
ANALYZE pdh390_mfr;

UPDATE pdh390_mfr m SET pid = coalesce(
    (SELECT bp.id FROM business_partners bp
      WHERE bp.merged_into_id IS NULL AND bp.hidden_at IS NULL AND pdh_master_norm(bp.name) = m.norm
      ORDER BY bp.active DESC, (bp.kind IN ('manufacturer', 'both')) DESC, bp.created_at, bp.id LIMIT 1),
    (SELECT bp.id FROM business_partners bp
      WHERE bp.merged_into_id IS NULL AND bp.hidden_at IS NULL AND bp.short_name <> '' AND pdh_master_norm(bp.short_name) = m.norm
      ORDER BY bp.active DESC, (bp.kind IN ('manufacturer', 'both')) DESC, bp.created_at, bp.id LIMIT 1));
UPDATE business_partners SET kind = 'both', updated_at = NOW()
 WHERE kind = 'supplier' AND id IN (SELECT pid FROM pdh390_mfr WHERE pid IS NOT NULL);
UPDATE pdh390_mfr SET pid = pdh_uuid_v7(), created = true WHERE pid IS NULL;
INSERT INTO business_partners (id, name, kind, partner_no, notes)
SELECT n.pid, n.label, 'manufacturer', 'P-' || lpad(n.v::text, greatest(5, length(n.v::text)), '0'),
       'Aus dem Freitext „Hersteller“ übernommen.'
  FROM (SELECT pid, label, nextval('business_partner_no_seq') AS v FROM pdh390_mfr WHERE created ORDER BY norm) n;

-- Je Zeile, die sich ändert, das Ziel festhalten: offene Freitexte über die Namensliste (Suche je
-- Zeile im eindeutigen Index – unabhängig von veralteten Statistiken nie „jeder mit jedem“),
-- verknüpfte Zeilen mit abweichendem Abbild über ihre Kennung.
DROP TABLE IF EXISTS pg_temp.pdh390_rows;
CREATE TEMP TABLE pdh390_rows ON COMMIT DROP AS
SELECT x.tbl, x.id, x.pid, x.old, x.open, NULL::text AS name
  FROM (SELECT 'infrastructure'::text AS tbl, i.id, i.manufacturer AS old, i.manufacturer_id IS NULL AS open,
               coalesce(i.manufacturer_id, (SELECT m.pid FROM pdh390_mfr m WHERE m.norm = pdh_master_norm(i.manufacturer))) AS pid
          FROM infrastructure i WHERE i.manufacturer_id IS NOT NULL OR btrim(coalesce(i.manufacturer, '')) <> ''
        UNION ALL
        SELECT 'spare_parts', p.id, p.manufacturer, p.manufacturer_id IS NULL,
               coalesce(p.manufacturer_id, (SELECT m.pid FROM pdh390_mfr m WHERE m.norm = pdh_master_norm(p.manufacturer)))
          FROM spare_parts p WHERE p.manufacturer_id IS NOT NULL OR btrim(coalesce(p.manufacturer, '')) <> ''
        UNION ALL
        SELECT 'it_assets', a.id, a.manufacturer, a.manufacturer_id IS NULL,
               coalesce(a.manufacturer_id, (SELECT m.pid FROM pdh390_mfr m WHERE m.norm = pdh_master_norm(a.manufacturer)))
          FROM it_assets a WHERE a.manufacturer_id IS NOT NULL OR btrim(coalesce(a.manufacturer, '')) <> '') x
 WHERE x.pid IS NOT NULL;
ANALYZE pdh390_rows;
UPDATE pdh390_rows r SET name = left(bp.name, 100) FROM business_partners bp WHERE bp.id = r.pid;
DELETE FROM pdh390_rows WHERE name IS NULL OR (NOT open AND old IS NOT DISTINCT FROM name);
CREATE INDEX ON pdh390_rows (tbl, id);
ANALYZE pdh390_rows;

-- Vor dem Umstellen: jeder alte Text, der vom Namen des Eintrags abweicht, wird gesichert
-- (verlustfrei, auch Schreibweise und Zuordnung über den Kurznamen).
INSERT INTO master_data_legacy_text (table_name, column_name, row_id, value)
SELECT tbl, 'manufacturer', id, old FROM pdh390_rows
 WHERE btrim(coalesce(old, '')) <> '' AND old IS DISTINCT FROM name
ON CONFLICT (table_name, column_name, row_id) DO NOTHING;

-- Zuordnen und den Namen als Abbild nachziehen (Verbund über den Primärschlüssel).
UPDATE infrastructure i SET manufacturer_id = r.pid, manufacturer = r.name
  FROM pdh390_rows r WHERE r.tbl = 'infrastructure' AND i.id = r.id;
UPDATE spare_parts p SET manufacturer_id = r.pid, manufacturer = r.name
  FROM pdh390_rows r WHERE r.tbl = 'spare_parts' AND p.id = r.id;
UPDATE it_assets a SET manufacturer_id = r.pid, manufacturer = r.name
  FROM pdh390_rows r WHERE r.tbl = 'it_assets' AND a.id = r.id;

DROP TRIGGER IF EXISTS trg_infrastructure_manufacturer ON infrastructure;
CREATE TRIGGER trg_infrastructure_manufacturer BEFORE INSERT OR UPDATE OF manufacturer, manufacturer_id ON infrastructure
    FOR EACH ROW EXECUTE FUNCTION pdh_manufacturer_bridge();
DROP TRIGGER IF EXISTS trg_spare_parts_manufacturer ON spare_parts;
CREATE TRIGGER trg_spare_parts_manufacturer BEFORE INSERT OR UPDATE OF manufacturer, manufacturer_id ON spare_parts
    FOR EACH ROW EXECUTE FUNCTION pdh_manufacturer_bridge();
DROP TRIGGER IF EXISTS trg_it_assets_manufacturer ON it_assets;
CREATE TRIGGER trg_it_assets_manufacturer BEFORE INSERT OR UPDATE OF manufacturer, manufacturer_id ON it_assets
    FOR EACH ROW EXECUTE FUNCTION pdh_manufacturer_bridge();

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
-- Zugeordnet wird nur bei genau einem Treffer: erst über die Nummer, gibt es keine, über den
-- Namen („Name“, „Nummer Name“, „Nummer - Name“). Mehrdeutige Texte bleiben unverändert im
-- alten Feld stehen. Ganz unbekannte Texte werden eine neue Kostenstelle, wenn die Nummer frei ist.
DROP TABLE IF EXISTS pg_temp.pdh390_cc;
CREATE TEMP TABLE pdh390_cc ON COMMIT DROP AS
SELECT DISTINCT btrim(cost_center_legacy_text) AS val, 0 AS hits, NULL::uuid AS cc
  FROM infrastructure
 WHERE cost_center_id IS NULL AND btrim(coalesce(cost_center_legacy_text, '')) <> '';

UPDATE pdh390_cc c SET hits = s.hits, cc = CASE WHEN s.hits = 1 THEN s.cc END
  FROM (SELECT c2.val, count(x.id) AS hits, min(x.id::text)::uuid AS cc
          FROM pdh390_cc c2
          LEFT JOIN LATERAL (
              SELECT k.id FROM cost_centers k
               WHERE k.merged_into_id IS NULL AND pdh_master_norm(k.number) = pdh_master_norm(c2.val)
              UNION
              SELECT k.id FROM cost_centers k
               WHERE k.merged_into_id IS NULL
                 AND NOT EXISTS (SELECT 1 FROM cost_centers n
                                  WHERE n.merged_into_id IS NULL AND pdh_master_norm(n.number) = pdh_master_norm(c2.val))
                 AND (pdh_master_norm(k.name) = pdh_master_norm(c2.val)
                   OR pdh_master_norm(k.number || ' ' || k.name) = pdh_master_norm(c2.val)
                   OR pdh_master_norm(k.number || ' - ' || k.name) = pdh_master_norm(c2.val))) x ON true
         GROUP BY c2.val) s
 WHERE s.val = c.val;

UPDATE pdh390_cc c SET cc = pdh_uuid_v7()
  FROM (SELECT DISTINCT ON (left(val, 20)) val FROM pdh390_cc
         WHERE hits = 0 AND NOT EXISTS (SELECT 1 FROM cost_centers k WHERE lower(k.number) = lower(left(pdh390_cc.val, 20)))
         ORDER BY left(val, 20), val) f
 WHERE c.val = f.val AND EXISTS (SELECT 1 FROM users WHERE active);
INSERT INTO cost_centers (id, number, name, created_by, description)
SELECT c.cc, left(c.val, 20), left(c.val, 255),
       (SELECT id FROM users WHERE active ORDER BY created_at, id LIMIT 1),
       'Aus dem alten Freitext „Kostenstelle“ der Anlagen übernommen.'
  FROM pdh390_cc c
 WHERE c.hits = 0 AND c.cc IS NOT NULL;

UPDATE infrastructure i SET cost_center_id = c.cc
  FROM pdh390_cc c
 WHERE i.cost_center_id IS NULL AND btrim(i.cost_center_legacy_text) = c.val AND c.cc IS NOT NULL;

-- ── Externe Firmen an Vorgängen: mit dem Verzeichnis verknüpfen ───────────────────
UPDATE record_external_parties rp SET partner_id = m.pid
  FROM (
    SELECT x.id, min(bp.id::text)::uuid AS pid
      FROM record_external_parties x
      JOIN business_partners bp
        ON bp.merged_into_id IS NULL AND bp.hidden_at IS NULL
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

-- ── Neue Verweise auf zusammengeführte Einträge ───────────────────────────────────
-- Schreibt ein Weg (altes Formular, Schnittstelle, Abgleich, Import) die Kennung einer
-- zusammengeführten Dublette, zeigt der Verweis still auf den behaltenen Eintrag (Kette über
-- merged_into_id). Die Sperre FOR KEY SHARE wartet auf eine laufende Zusammenführung (sie sperrt
-- die Dublette FOR UPDATE) und liest danach deren neuen Stand – kein Verweis rutscht durch.
-- Argumente: Zieltabelle, danach die verweisenden Spalten.
CREATE OR REPLACE FUNCTION pdh_master_ref_follow() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    jn    jsonb := to_jsonb(NEW);
    jo    jsonb;
    patch jsonb := '{}'::jsonb;
    col   text;
    cur   uuid;
    nxt   uuid;
    i     integer;
    k     integer;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        jo := to_jsonb(OLD);
    END IF;
    FOR i IN 1 .. TG_NARGS - 1 LOOP
        col := TG_ARGV[i];
        CONTINUE WHEN jn ->> col IS NULL;
        CONTINUE WHEN TG_OP = 'UPDATE' AND (jo ->> col) IS NOT DISTINCT FROM (jn ->> col);
        cur := (jn ->> col)::uuid;
        FOR k IN 1 .. 20 LOOP
            nxt := NULL;
            IF TG_ARGV[0] = 'business_partners' THEN
                SELECT merged_into_id INTO nxt FROM business_partners WHERE id = cur FOR KEY SHARE;
            ELSE
                SELECT merged_into_id INTO nxt FROM cost_centers WHERE id = cur FOR KEY SHARE;
            END IF;
            EXIT WHEN nxt IS NULL;
            cur := nxt;
        END LOOP;
        IF cur::text <> jn ->> col THEN
            patch := patch || jsonb_build_object(col, cur);
        END IF;
    END LOOP;
    IF patch <> '{}'::jsonb THEN
        NEW := jsonb_populate_record(NEW, patch);
    END IF;
    RETURN NEW;
END $$;

-- Auslöser an jeder Tabelle mit Fremdschlüssel auf business_partners bzw. cost_centers (außer
-- merged_into_id selbst). Name mit „0“, damit er vor allen anderen Auslösern der Tabelle läuft
-- (z. B. der Hersteller-Brücke). Die Spaltenliste steht im Kommentar des Auslösers; die Funktion
-- legt nur an, was fehlt oder sich geändert hat, und wird vor jeder Zusammenführung aufgerufen,
-- damit auch Tabellen späterer Migrationen mitgehen.
CREATE OR REPLACE FUNCTION pdh_master_follow_install() RETURNS integer
LANGUAGE plpgsql AS $$
DECLARE
    r     RECORD;
    n     integer := 0;
    tname text;
    want  text;
BEGIN
    FOR r IN
        SELECT c.conrelid, c.conrelid::regclass::text AS rel,
               CASE WHEN c.confrelid = 'business_partners'::regclass THEN 'business_partners' ELSE 'cost_centers' END AS tgt,
               array_agg(DISTINCT a.attname::text ORDER BY a.attname::text) AS cols
          FROM pg_constraint c
          JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
         WHERE c.contype = 'f' AND array_length(c.conkey, 1) = 1
           AND c.confrelid IN ('business_partners'::regclass, 'cost_centers'::regclass)
           AND NOT (c.conrelid = c.confrelid AND a.attname = 'merged_into_id')
         GROUP BY c.conrelid, c.confrelid
    LOOP
        tname := 'trg_0_pdh_follow_' || CASE WHEN r.tgt = 'business_partners' THEN 'partner' ELSE 'cost_center' END;
        want := array_to_string(r.cols, ',');
        CONTINUE WHEN EXISTS (SELECT 1 FROM pg_trigger t
                               WHERE t.tgrelid = r.conrelid AND t.tgname = tname
                                 AND obj_description(t.oid, 'pg_trigger') = want);
        EXECUTE format('DROP TRIGGER IF EXISTS %I ON %s', tname, r.rel);
        EXECUTE format('CREATE TRIGGER %I BEFORE INSERT OR UPDATE OF %s ON %s FOR EACH ROW EXECUTE FUNCTION pdh_master_ref_follow(%L, %s)',
                       tname,
                       (SELECT string_agg(quote_ident(x), ', ') FROM unnest(r.cols) x),
                       r.rel, r.tgt,
                       (SELECT string_agg(quote_literal(x), ', ') FROM unnest(r.cols) x));
        EXECUTE format('COMMENT ON TRIGGER %I ON %s IS %L', tname, r.rel, want);
        n := n + 1;
    END LOOP;
    RETURN n;
END $$;

SELECT pdh_master_follow_install();