-- 282_inventur_nachweis.up.sql
-- Inventur Paket A – Nachweis (Datenbankteil der Bausteine B1 bis B9, Entwurf
-- docs/superpowers/specs/2026-12-09-inventur-nachweis-design.md).
--
-- Reihenfolge: 1 Geschäftsjahr, 2 Schema, 3 Recht, 4 Bereichsfunktion, 5 Altdaten nachtragen,
-- 6 Funktionen, 7 Fremdschlüssel auf RESTRICT, 8 Auslöser-Funktionen, 9 Ur-Siegel,
-- 10 Auslöser einschalten.
-- Die Altdaten stehen VOR den Auslösern, weil die Auslöser sie sonst als Änderung ablehnen.
--
-- Wiederholbar (FE-17): Bei einer Wiederherstellung älterer Sicherungen läuft die Migration
-- erneut. Alles ist IF NOT EXISTS / ON CONFLICT / "nur wo noch leer"; vorhandene Auslöser
-- bleiben unangetastet (auch ein abgeschalteter bleibt abgeschaltet – die Wiederherstellung
-- schaltet die trg_pdh_frozen_*-Auslöser erst nach den Migrationen wieder ein).
-- Es gibt keinen Abschaltweg über Einstellungen oder Datenbanknamen (FE-12).
--
-- Neue ENUM-Werte (consume, count, storno, reversed) werden in dieser Migration nirgends
-- als Literal benutzt (R4): Vergleiche laufen über type::text bzw. in PL/pgSQL-Funktionen.

------------------------------------------------------------------------------------------
-- Hilfsfunktion für wiederholbares Anlegen von Auslösern (am Ende wieder entfernt)
------------------------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION pdh_ensure_trigger(trg text, tbl regclass, timing text, fn text, per_row boolean DEFAULT true)
RETURNS void AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = trg AND tgrelid = tbl AND NOT tgisinternal) THEN
        EXECUTE format('CREATE TRIGGER %I %s ON %s FOR EACH %s EXECUTE FUNCTION %s',
                       trg, timing, tbl, CASE WHEN per_row THEN 'ROW' ELSE 'STATEMENT' END, fn);
    END IF;
END;
$$ LANGUAGE plpgsql;

------------------------------------------------------------------------------------------
-- 1. Geschäftsjahr (B1, FE-1 bis FE-3)
------------------------------------------------------------------------------------------
-- Die Zeitzone steht an genau einer Stelle.
CREATE OR REPLACE FUNCTION pdh_local_tz() RETURNS text AS $$ SELECT 'Europe/Berlin'::text $$
LANGUAGE sql IMMUTABLE;

-- Ortstag eines Zeitpunkts und Beginn eines Ortstags (Tagessiegel, Geschäftsjahr)
CREATE OR REPLACE FUNCTION pdh_local_day(ts timestamptz) RETURNS date AS $$
    SELECT (ts AT TIME ZONE pdh_local_tz())::date
$$ LANGUAGE sql STABLE;

CREATE OR REPLACE FUNCTION pdh_local_day_start(d date) RETURNS timestamptz AS $$
    SELECT d::timestamp AT TIME ZONE pdh_local_tz()
$$ LANGUAGE sql STABLE;

-- „gilt ab“ – nie rückwirkend; so verschiebt eine spätere Änderung kein vergangenes Jahr.
CREATE TABLE IF NOT EXISTS company_fiscal_calendar (
    valid_from  date PRIMARY KEY,
    start_month smallint NOT NULL CHECK (start_month BETWEEN 1 AND 12),
    start_day   smallint NOT NULL CHECK (start_day BETWEEN 1 AND 28)
);
INSERT INTO company_fiscal_calendar (valid_from, start_month, start_day)
VALUES (DATE '0001-01-01', 1, 1)
ON CONFLICT (valid_from) DO NOTHING;

-- Geschäftsjahr zu einem Zeitpunkt: Kennzeichen (2026 | 2026-27 | 2026R für ein Rumpfjahr),
-- Beginn und Ende. Ein Rumpfjahr entsteht, wenn ein neuer Kalender („gilt ab“) das laufende
-- Jahr verkürzt (oder das erste Jahr eines Kalenders nicht an dessen Jahresbeginn liegt).
CREATE OR REPLACE FUNCTION pdh_fiscal_period(ts timestamptz)
RETURNS TABLE(label text, start_date date, end_date date) AS $$
DECLARE
    d date; cv date; cm int; cd int; nxt date;
    y int; reg_start date; reg_end date; s date; e date; rump boolean;
BEGIN
    IF ts IS NULL THEN RETURN; END IF;
    d := pdh_local_day(ts);
    SELECT c.valid_from, c.start_month, c.start_day INTO cv, cm, cd
      FROM company_fiscal_calendar c WHERE c.valid_from <= d ORDER BY c.valid_from DESC LIMIT 1;
    IF NOT FOUND THEN cv := DATE '0001-01-01'; cm := 1; cd := 1; END IF;
    y := extract(year FROM d)::int;
    reg_start := make_date(y, cm, cd);
    IF reg_start > d THEN reg_start := make_date(y - 1, cm, cd); END IF;
    reg_end := (reg_start + INTERVAL '1 year')::date - 1;
    s := GREATEST(reg_start, cv);
    e := reg_end;
    rump := s > reg_start;
    SELECT min(c.valid_from) INTO nxt FROM company_fiscal_calendar c WHERE c.valid_from > d;
    IF nxt IS NOT NULL AND nxt - 1 < e THEN e := nxt - 1; rump := true; END IF;
    y := extract(year FROM s)::int;
    IF rump THEN
        label := y::text || 'R';
    ELSIF cm = 1 AND cd = 1 THEN
        label := y::text;
    ELSE
        label := y::text || '-' || lpad(((y + 1) % 100)::text, 2, '0');
    END IF;
    start_date := s;
    end_date := e;
    RETURN NEXT;
END;
$$ LANGUAGE plpgsql STABLE;

CREATE OR REPLACE FUNCTION pdh_fiscal_year(ts timestamptz) RETURNS text AS $$
    SELECT p.label FROM pdh_fiscal_period(ts) p
$$ LANGUAGE sql STABLE;

------------------------------------------------------------------------------------------
-- 2. Schema
------------------------------------------------------------------------------------------
ALTER TYPE stock_movement_type ADD VALUE IF NOT EXISTS 'consume';
ALTER TYPE stock_movement_type ADD VALUE IF NOT EXISTS 'count';
ALTER TYPE stock_movement_type ADD VALUE IF NOT EXISTS 'storno';
ALTER TYPE stocktake_status    ADD VALUE IF NOT EXISTS 'reversed';

-- Inventuren
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS fiscal_year     text;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS fiscal_year_end date;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS seq             integer;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS number text
    GENERATED ALWAYS AS ('INV-' || fiscal_year || '-' || lpad(seq::text, greatest(4, length(seq::text)), '0')) STORED;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS cancelled_by   uuid REFERENCES users(id);
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS cancelled_at   timestamptz;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS cancel_reason  text;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS root_node_id   uuid REFERENCES storage_nodes(id);
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS reversed_by    uuid REFERENCES users(id);
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS reversed_at    timestamptz;
ALTER TABLE inventory_sessions ADD COLUMN IF NOT EXISTS reversed_reason text;

ALTER TABLE inventory_session_items ADD COLUMN IF NOT EXISTS unit_price   numeric(12,4);
ALTER TABLE inventory_session_items ADD COLUMN IF NOT EXISTS price_source text;

-- Zuletzt gezählt (FE-32)
ALTER TABLE spare_part_stock ADD COLUMN IF NOT EXISTS last_counted_at timestamptz;

-- Lagerbewegungen: Preis, Wert, Inventurbezug, Storno, Grund
-- Position innerhalb einer Umbuchung: Quelle und Ziel derselben Zeile tragen dieselbe Zahl
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS transfer_pos integer;
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS unit_price   numeric(12,4);
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS price_source text;
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS value_delta numeric(14,2)
    GENERATED ALWAYS AS (round((qty_after - qty_before) * unit_price, 2)) STORED;
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS stocktake_id uuid REFERENCES inventory_sessions(id) ON DELETE RESTRICT;
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS cancels_id   uuid REFERENCES stock_movements(id) ON DELETE RESTRICT;
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS reason       text;

ALTER TABLE spare_part_stock ADD COLUMN IF NOT EXISTS last_counted_session_id uuid REFERENCES inventory_sessions(id) ON DELETE RESTRICT;

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'stock_movements_price_source_check') THEN
        ALTER TABLE stock_movements ADD CONSTRAINT stock_movements_price_source_check
            CHECK (price_source IS NULL OR price_source IN ('master', 'issue', 'origin', 'none'));
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS uq_stock_movements_cancels ON stock_movements (cancels_id) WHERE cancels_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_stock_movements_stocktake ON stock_movements (stocktake_id) WHERE stocktake_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_stock_movements_part_node_time ON stock_movements (part_id, storage_node_id, created_at DESC);
-- Die Zeit einer Buchung ist der Augenblick des Schreibens, nicht der Beginn ihrer Transaktion
-- (now()): Jede Buchung sperrt vorher das Teil, so folgt created_at der Reihenfolge der Bestände,
-- und der Stichtagsbestand (pdh_stock_at) übergeht keine gleichzeitige Buchung.
ALTER TABLE stock_movements ALTER COLUMN created_at SET DEFAULT clock_timestamp();

-- Prüfsumme der Dateien (Protokolle, Scans)
ALTER TABLE attachments ADD COLUMN IF NOT EXISTS sha256 varchar(64);

-- Zählverlauf: jede Speicherung ein Eintrag (nur fortschreibbar)
CREATE TABLE IF NOT EXISTS inventory_count_entries (
    id          uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    session_id  uuid NOT NULL REFERENCES inventory_sessions(id) ON DELETE RESTRICT,
    item_id     uuid NOT NULL REFERENCES inventory_session_items(id) ON DELETE RESTRICT,
    part_id     uuid REFERENCES spare_parts(id),
    counted_qty numeric(12,3) NOT NULL,
    counted_by  uuid REFERENCES users(id),
    counted_at  timestamptz NOT NULL DEFAULT now(),
    source      text NOT NULL CHECK (source IN ('page', 'window', 'api', 'legacy')),
    seen_qty    numeric(12,3),
    note        text
);
CREATE INDEX IF NOT EXISTS idx_inv_count_entries_item    ON inventory_count_entries (item_id, counted_at);
CREATE INDEX IF NOT EXISTS idx_inv_count_entries_session ON inventory_count_entries (session_id);

-- Bestätigung der Zählenden (ohne UNIQUE: jüngste zählt, FE-28)
CREATE TABLE IF NOT EXISTS inventory_confirmations (
    id           uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    session_id   uuid NOT NULL REFERENCES inventory_sessions(id) ON DELETE RESTRICT,
    user_id      uuid NOT NULL REFERENCES users(id),
    confirmed_at timestamptz NOT NULL DEFAULT now(),
    text_version text NOT NULL DEFAULT '1'
);
CREATE INDEX IF NOT EXISTS idx_inv_confirmations_session ON inventory_confirmations (session_id, user_id);

-- Alle Orte des Bereichs einer Inventur (auch leere Oberorte), Grundlage der Bereichssperre
CREATE TABLE IF NOT EXISTS inventory_session_nodes (
    session_id uuid NOT NULL REFERENCES inventory_sessions(id) ON DELETE RESTRICT,
    node_id    uuid NOT NULL REFERENCES storage_nodes(id) ON DELETE RESTRICT,
    PRIMARY KEY (session_id, node_id)
);
CREATE INDEX IF NOT EXISTS idx_inv_session_nodes_node ON inventory_session_nodes (node_id);

-- Verlauf und Statuswechsel einer Inventur (nur fortschreibbar; Quelle für Verlauf und Siegel)
CREATE TABLE IF NOT EXISTS inventory_session_events (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    session_id uuid NOT NULL REFERENCES inventory_sessions(id) ON DELETE RESTRICT,
    kind       text NOT NULL,
    user_id    uuid REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    reason     text,
    details    jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX IF NOT EXISTS idx_inv_session_events_session ON inventory_session_events (session_id, created_at);

-- Lückenlose Nummer je Geschäftsjahr (FE-26)
CREATE TABLE IF NOT EXISTS inventory_number_counters (
    fiscal_year text PRIMARY KEY,
    last        integer NOT NULL
);

-- Umhängen von Bewegungen beim Umwandeln Ticket <-> Störung (FE-6). Keine Fremdschlüssel auf
-- die Vorgänge: der alte Vorgang wird danach gelöscht.
CREATE TABLE IF NOT EXISTS stock_movement_relinks (
    id            uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    movement_id   uuid NOT NULL REFERENCES stock_movements(id) ON DELETE RESTRICT,
    old_fault_id  uuid,
    old_ticket_id uuid,
    new_fault_id  uuid,
    new_ticket_id uuid,
    user_id       uuid REFERENCES users(id),
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_stock_movement_relinks_mv ON stock_movement_relinks (movement_id);

-- Tagessiegel (Prüfsummenkette, Ansatz C). kind 'base' = Ur-Siegel für alles vor dem Update.
CREATE TABLE IF NOT EXISTS ledger_seals (
    day          date PRIMARY KEY,
    kind         text NOT NULL DEFAULT 'day' CHECK (kind IN ('day', 'base')),
    algo_version integer NOT NULL DEFAULT 1,
    rows         integer NOT NULL,
    hash         bytea NOT NULL,
    prev_hash    bytea,
    sealed_at    timestamptz NOT NULL DEFAULT now(),
    note         text
);

CREATE TABLE IF NOT EXISTS ledger_seal_events (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind       text NOT NULL,
    message    text NOT NULL DEFAULT '',
    details    jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);

------------------------------------------------------------------------------------------
-- 3. Recht inventory.audit (B7, FE-36) – nur beim ersten Anlegen vergeben
------------------------------------------------------------------------------------------
DO $$
DECLARE pid uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('inventory.audit', 'Lager: Inventuren, Protokolle, Inventar zum Stichtag und Lagerbuch-Prüfung ansehen', 'Lager')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    -- Rollen mit Korrektur- oder Administratorrecht, mit derselben Abteilungsebene; wo eines der
    -- Rechte überall gilt, gewinnt „überall“ (eine Zeile je Rolle und Recht).
    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT DISTINCT ON (rp.role_id) rp.role_id, pid, rp.department_id
      FROM role_permissions rp
      JOIN permissions o ON o.id = rp.permission_id AND o.key IN ('inventory.correct', 'inventory.admin')
     ORDER BY rp.role_id, rp.department_id NULLS FIRST
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
     WHERE EXCLUDED.department_id IS NULL;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, pid FROM roles r WHERE r.key = 'admin'
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT DISTINCT ON (up.user_id) up.user_id, pid, up.granted, up.department_id
      FROM user_permissions up
      JOIN permissions o ON o.id = up.permission_id AND o.key IN ('inventory.correct', 'inventory.admin')
     WHERE up.granted
     ORDER BY up.user_id, up.department_id NULLS FIRST
    ON CONFLICT (user_id, permission_id) DO UPDATE SET department_id = NULL
     WHERE EXCLUDED.department_id IS NULL;
END $$;

------------------------------------------------------------------------------------------
-- 3b. Sonderrecht Stornieren (Vorgabe des Anwenders: „Storno darf nicht jeder“)
------------------------------------------------------------------------------------------
-- Beim ersten Anlegen NUR an die Rolle admin und an Rollen und Personen mit inventory.admin (mit
-- derselben Abteilungsebene) – nicht an alle mit inventory.correct.
DO $$
DECLARE pid uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('inventory.storno', 'Lager: Buchungen und Inventuren stornieren', 'Lager')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT rp.role_id, pid, rp.department_id
      FROM role_permissions rp
      JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.admin'
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, pid FROM roles r WHERE r.key = 'admin'
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT up.user_id, pid, up.granted, up.department_id
      FROM user_permissions up
      JOIN permissions o ON o.id = up.permission_id AND o.key = 'inventory.admin'
     WHERE up.granted
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;

------------------------------------------------------------------------------------------
-- 3c. Betriebsmittelausgabe: Storno und erweiterte Korrektur (nichts wird gelöscht)
------------------------------------------------------------------------------------------
-- storno_movement_id: die Bewegung wurde storniert, die Zeile zählt nicht mehr.
-- superseded_*: die Zeile wurde berichtigt (Person, Kostenstelle, Anlage); replaces_id der neuen
-- Zeile zeigt auf sie. Zu einer Bewegung gibt es höchstens eine nicht ersetzte Zeile.
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS storno_movement_id UUID REFERENCES stock_movements(id);
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS superseded_at      TIMESTAMPTZ;
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS superseded_by      UUID REFERENCES users(id);
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS superseded_reason  TEXT;
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS replaces_id        UUID REFERENCES bm_issues(id);
ALTER TABLE bm_issues DROP CONSTRAINT IF EXISTS bm_issues_one_movement;
-- recorded_at: wann die Zeile geschrieben wurde (created_at bleibt bei einer Berichtigung der
-- Zeitpunkt der Buchung). Nach ihm wird versiegelt.
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS recorded_at TIMESTAMPTZ;
UPDATE bm_issues SET recorded_at = created_at WHERE recorded_at IS NULL;
ALTER TABLE bm_issues ALTER COLUMN recorded_at SET DEFAULT now();
ALTER TABLE bm_issues ALTER COLUMN recorded_at SET NOT NULL;
CREATE INDEX IF NOT EXISTS idx_bm_issues_recorded   ON bm_issues (recorded_at);
CREATE INDEX IF NOT EXISTS idx_bm_issues_superseded ON bm_issues (superseded_at) WHERE superseded_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_bm_issues_storno     ON bm_issues (storno_movement_id) WHERE storno_movement_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS bm_issues_one_current ON bm_issues (movement_id) WHERE superseded_at IS NULL;
CREATE INDEX IF NOT EXISTS bm_issues_replaces ON bm_issues (replaces_id) WHERE replaces_id IS NOT NULL;
-- Was zählt: weder storniert noch ersetzt. Mengen, Kosten und offene Posten lesen nur diese Sicht.
CREATE OR REPLACE VIEW bm_issues_valid AS
SELECT id, movement_id, kind, part_id, storage_node_id, person_id, cost_center_id, infrastructure_id,
       qty, unit_price, cost, created_by, created_at
  FROM bm_issues WHERE storno_movement_id IS NULL AND superseded_at IS NULL;

------------------------------------------------------------------------------------------
-- 4. Hilfsfunktion: Bereich einer Inventur (aus resolveRange nachgebaut)
------------------------------------------------------------------------------------------
-- Alle aktiven Orte von „von“ bis „bis“ (Geschwister unter demselben Elternort, nach Name) samt
-- Unterorten. Nichts, wenn die Orte nicht (mehr) passen.
CREATE OR REPLACE FUNCTION pdh_stocktake_range_nodes(from_node uuid, to_node uuid) RETURNS SETOF uuid AS $$
DECLARE
    fp uuid; tp uuid; ids uuid[]; fi int; ti int; x int;
BEGIN
    SELECT parent_id INTO fp FROM storage_nodes WHERE id = from_node AND active;
    IF NOT FOUND THEN RETURN; END IF;
    SELECT parent_id INTO tp FROM storage_nodes WHERE id = to_node AND active;
    IF NOT FOUND THEN RETURN; END IF;
    IF fp IS DISTINCT FROM tp THEN RETURN; END IF;
    SELECT array_agg(n.id ORDER BY n.name) INTO ids FROM storage_nodes n
     WHERE n.parent_id IS NOT DISTINCT FROM fp AND n.active;
    fi := array_position(ids, from_node);
    ti := array_position(ids, to_node);
    IF fi IS NULL OR ti IS NULL THEN RETURN; END IF;
    IF fi > ti THEN x := fi; fi := ti; ti := x; END IF;
    RETURN QUERY
        WITH RECURSIVE sub AS (
            SELECT sn.id FROM storage_nodes sn WHERE sn.id = ANY (ids[fi:ti]) AND sn.active
            UNION ALL
            SELECT c.id FROM storage_nodes c JOIN sub ON c.parent_id = sub.id WHERE c.active
        ) SELECT sub.id FROM sub;
END;
$$ LANGUAGE plpgsql STABLE;

------------------------------------------------------------------------------------------
-- 5. Altdaten nachtragen (vor den Auslösern)
------------------------------------------------------------------------------------------
-- Nummern (B5): je Geschäftsjahr nach created_at, an schon vorhandene anschließend
UPDATE inventory_sessions s
   SET fiscal_year = n.fy, fiscal_year_end = n.fye, seq = n.seq
  FROM (
        SELECT x.id, x.fy, x.fye,
               COALESCE((SELECT max(o.seq) FROM inventory_sessions o WHERE o.fiscal_year = x.fy), 0)
               + row_number() OVER (PARTITION BY x.fy ORDER BY x.created_at, x.id) AS seq
          FROM (SELECT s2.id, s2.created_at, p.label AS fy, p.end_date AS fye
                  FROM inventory_sessions s2 CROSS JOIN LATERAL pdh_fiscal_period(s2.created_at) p
                 WHERE s2.seq IS NULL) x
       ) n
 WHERE s.id = n.id AND s.seq IS NULL;

INSERT INTO inventory_number_counters (fiscal_year, last)
SELECT fiscal_year, max(seq) FROM inventory_sessions WHERE seq IS NOT NULL GROUP BY fiscal_year
ON CONFLICT (fiscal_year) DO UPDATE SET last = GREATEST(inventory_number_counters.last, EXCLUDED.last);

ALTER TABLE inventory_sessions ALTER COLUMN fiscal_year     SET NOT NULL;
ALTER TABLE inventory_sessions ALTER COLUMN fiscal_year_end SET NOT NULL;
ALTER TABLE inventory_sessions ALTER COLUMN seq             SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_inventory_sessions_number ON inventory_sessions (fiscal_year, seq);

-- Abbruchdaten: bis 0.82.102 stand die abbrechende Person in booked_by/booked_at
UPDATE inventory_sessions
   SET cancelled_by = booked_by, cancelled_at = booked_at,
       cancel_reason = 'vor Einführung des Abbruchgrunds ohne Grund abgebrochen'
 WHERE status::text = 'cancelled' AND cancel_reason IS NULL;

-- Bereich: ein Ort, wenn von = bis; sonst leer (Bereich „von – bis“ der alten Fenster-Inventuren)
UPDATE inventory_sessions SET root_node_id = from_node_id
 WHERE root_node_id IS NULL AND from_node_id = to_node_id;

-- Zähleinträge der schon gezählten Zeilen (frühere Zählungen sind unbekannt)
INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, counted_at, source, note)
SELECT i.session_id, i.id, i.part_id, i.counted_qty, i.counted_by, COALESCE(i.counted_at, now()), 'legacy',
       'übernommen – frühere Zählungen unbekannt'
  FROM inventory_session_items i
 WHERE i.counted_qty IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM inventory_count_entries e WHERE e.item_id = i.id);

-- Bewegungen alter Inventuren der Inventur zuordnen (FE-33): Bezug „Inventur <8 Zeichen>“,
-- Zeitpunkt = Buchungszeitpunkt der Sitzung und (Teil, Ort) einer Zeile – nur bei genau einer Sitzung
UPDATE stock_movements m
   SET stocktake_id = x.sid
  FROM (
        SELECT m2.id AS mid, (array_agg(s.id))[1] AS sid, count(DISTINCT s.id) AS n
          FROM stock_movements m2
          JOIN inventory_sessions s ON m2.reference = 'Inventur ' || left(s.id::text, 8)
                                   AND s.booked_at = m2.created_at
                                   AND s.status::text IN ('booked', 'reversed')
          JOIN inventory_session_items i ON i.session_id = s.id AND i.part_id = m2.part_id
                                        AND i.storage_node_id = m2.storage_node_id
         WHERE m2.type::text = 'inventory' AND m2.stocktake_id IS NULL
         GROUP BY m2.id
       ) x
 WHERE m.id = x.mid AND x.n = 1 AND m.stocktake_id IS NULL;

-- Zuletzt gezählt aus den gebuchten alten Zeilen
UPDATE spare_part_stock st
   SET last_counted_at = x.at, last_counted_session_id = x.sid
  FROM (
        SELECT DISTINCT ON (i.part_id, i.storage_node_id) i.part_id, i.storage_node_id, s.booked_at AS at, s.id AS sid
          FROM inventory_session_items i
          JOIN inventory_sessions s ON s.id = i.session_id AND s.status::text = 'booked'
         WHERE i.part_id IS NOT NULL AND i.counted_qty IS NOT NULL AND s.booked_at IS NOT NULL
         ORDER BY i.part_id, i.storage_node_id, s.booked_at DESC
       ) x
 WHERE st.part_id = x.part_id AND st.storage_node_id = x.storage_node_id AND st.last_counted_at IS NULL;

-- Bereichsorte: offene Inventuren aus von/bis neu berechnet plus die Orte ihrer Zeilen;
-- gebuchte Inventuren: die Orte ihrer Zeilen (für „zuletzt gezählt“ am Lagerort)
INSERT INTO inventory_session_nodes (session_id, node_id)
SELECT s.id, n.node_id
  FROM inventory_sessions s
 CROSS JOIN LATERAL (
        SELECT r AS node_id FROM pdh_stocktake_range_nodes(s.from_node_id, s.to_node_id) r
        UNION
        SELECT i.storage_node_id FROM inventory_session_items i WHERE i.session_id = s.id
       ) n
 WHERE s.status::text = 'open'
ON CONFLICT DO NOTHING;

INSERT INTO inventory_session_nodes (session_id, node_id)
SELECT DISTINCT i.session_id, i.storage_node_id
  FROM inventory_session_items i JOIN inventory_sessions s ON s.id = i.session_id
 WHERE s.status::text = 'booked'
ON CONFLICT DO NOTHING;

-- Ereignisse: Anlegen, Nummerierung, Abschluss
INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, details)
SELECT s.id, 'created', s.created_by, s.created_at, jsonb_build_object('legacy', true)
  FROM inventory_sessions s
 WHERE NOT EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind = 'created');

INSERT INTO inventory_session_events (session_id, kind, user_id, details)
SELECT s.id, 'numbered_late', NULL, jsonb_build_object('number', s.number)
  FROM inventory_sessions s
 WHERE NOT EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind = 'numbered_late')
   AND NOT EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind = 'created'
                                                              AND NOT (e.details ? 'legacy'));

INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, details)
SELECT s.id, 'booked', s.booked_by, s.booked_at, jsonb_build_object('legacy', true)
  FROM inventory_sessions s
 WHERE s.status::text = 'booked' AND s.booked_at IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind = 'booked');

INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, reason, details)
SELECT s.id, 'cancelled', s.cancelled_by, COALESCE(s.cancelled_at, s.created_at), s.cancel_reason, jsonb_build_object('legacy', true)
  FROM inventory_sessions s
 WHERE s.status::text = 'cancelled'
   AND NOT EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind = 'cancelled');

-- Offene Inventuren: Bereich neu berechnet, in einem neu gesperrten Ort liegen schon Buchungen
-- nach dem Anlegen -> Vermerk im Verlauf
INSERT INTO inventory_session_events (session_id, kind, details)
SELECT s.id, 'range_recalculated',
       jsonb_build_object('nodes_with_bookings', to_jsonb(array_agg(DISTINCT m.storage_node_id)))
  FROM inventory_sessions s
  JOIN inventory_session_nodes n ON n.session_id = s.id
  JOIN stock_movements m ON m.storage_node_id = n.node_id AND m.created_at > s.created_at
 WHERE s.status::text = 'open'
   AND NOT EXISTS (SELECT 1 FROM inventory_session_items i WHERE i.session_id = s.id AND i.storage_node_id = n.node_id)
   AND NOT EXISTS (SELECT 1 FROM inventory_session_events e WHERE e.session_id = s.id AND e.kind = 'range_recalculated')
 GROUP BY s.id;

------------------------------------------------------------------------------------------
-- 6. Funktionen
------------------------------------------------------------------------------------------
-- Offene Inventur, deren Bereich den Ort selbst oder einen Vorfahren enthält (FE-40)
CREATE OR REPLACE FUNCTION pdh_open_stocktake_for(node uuid) RETURNS uuid AS $$
    WITH RECURSIVE chain AS (
        SELECT sn.id, sn.parent_id, 0 AS d FROM storage_nodes sn WHERE sn.id = node
        UNION ALL
        SELECT p.id, p.parent_id, c.d + 1 FROM chain c JOIN storage_nodes p ON p.id = c.parent_id WHERE c.d < 50
    )
    SELECT s.id
      FROM chain c
      JOIN inventory_session_nodes n ON n.node_id = c.id
      JOIN inventory_sessions s ON s.id = n.session_id
     WHERE s.status::text = 'open'
     ORDER BY s.created_at, s.id
     LIMIT 1
$$ LANGUAGE sql STABLE;

-- Bestand zum Stichtag je (Teil, Ort): qty_after der letzten Bewegung bis zum Stichtag (FE-24).
-- Liegt der Stichtag vor der ersten Bewegung, gilt qty_before dieser Bewegung, gibt es gar keine,
-- der heutige Bestand – beides mit no_proof = true („ohne Buchungsnachweis“).
-- Der Stückpreis ist der letzte bekannte Preis des Teils bis zum Stichtag (NULL = unbekannt).
CREATE OR REPLACE FUNCTION pdh_stock_at(stichtag timestamptz, node_ids uuid[])
RETURNS TABLE(part_id uuid, storage_node_id uuid, qty numeric, unit_price numeric, price_source text, no_proof boolean) AS $$
    WITH pairs AS (
        SELECT st.part_id, st.storage_node_id FROM spare_part_stock st WHERE st.storage_node_id = ANY (node_ids)
        UNION
        SELECT m.part_id, m.storage_node_id FROM stock_movements m WHERE m.storage_node_id = ANY (node_ids)
    ), last_m AS (
        SELECT DISTINCT ON (m.part_id, m.storage_node_id) m.part_id, m.storage_node_id, m.qty_after
          FROM stock_movements m
          JOIN pairs p ON p.part_id = m.part_id AND p.storage_node_id = m.storage_node_id
         WHERE m.created_at <= stichtag
         ORDER BY m.part_id, m.storage_node_id, m.created_at DESC, m.id DESC
    ), first_m AS (
        SELECT DISTINCT ON (m.part_id, m.storage_node_id) m.part_id, m.storage_node_id, m.qty_before
          FROM stock_movements m
          JOIN pairs p ON p.part_id = m.part_id AND p.storage_node_id = m.storage_node_id
         ORDER BY m.part_id, m.storage_node_id, m.created_at ASC, m.id ASC
    ), price AS (
        SELECT DISTINCT ON (m.part_id) m.part_id, m.unit_price, m.price_source
          FROM stock_movements m
         WHERE m.created_at <= stichtag AND m.unit_price IS NOT NULL
           AND m.part_id IN (SELECT p.part_id FROM pairs p)
         ORDER BY m.part_id, m.created_at DESC, m.id DESC
    )
    SELECT p.part_id, p.storage_node_id,
           COALESCE(l.qty_after, f.qty_before, st.qty, 0::numeric),
           pr.unit_price, pr.price_source,
           (l.qty_after IS NULL)
      FROM pairs p
      LEFT JOIN last_m l  ON l.part_id = p.part_id AND l.storage_node_id = p.storage_node_id
      LEFT JOIN first_m f ON f.part_id = p.part_id AND f.storage_node_id = p.storage_node_id
      LEFT JOIN spare_part_stock st ON st.part_id = p.part_id AND st.storage_node_id = p.storage_node_id
      LEFT JOIN price pr  ON pr.part_id = p.part_id
$$ LANGUAGE sql STABLE;

-- Feste Textform einer Zeile für das Tagessiegel (FE-13, algo_version 1).
-- Zeiten als Mikrosekunden seit 1970, Zahlen mit 4 Nachkommastellen, NULL als \N,
-- Trennzeichen chr(31); unabhängig von Zeitzone und Sitzung.
CREATE OR REPLACE FUNCTION pdh_ledger_row_text(tbl text, r jsonb) RETURNS text AS $$
DECLARE
    spec text;
    part text; k text; kind text; v jsonb; cell text;
    out text[] := ARRAY[]::text[];
BEGIN
    spec := CASE tbl
        WHEN 'stock_movements' THEN
            'id:s,part_id:s,type:s,qty:n,qty_before:n,qty_after:n,reference:s,notes:s,created_by:s,created_at:t,'
            || 'storage_node_id:s,maintenance_task_id:s,task_id:s,reservation_id:s,infrastructure_id:s,transfer_id:s,'
            || 'unit_price:n,price_source:s,value_delta:n,stocktake_id:s,cancels_id:s,reason:s,transfer_pos:n'
        WHEN 'inventory_count_entries' THEN
            'id:s,session_id:s,item_id:s,part_id:s,counted_qty:n,counted_by:s,counted_at:t,source:s,seen_qty:n,note:s'
        WHEN 'inventory_confirmations' THEN 'id:s,session_id:s,user_id:s,confirmed_at:t,text_version:s'
        WHEN 'inventory_session_events' THEN 'id:s,session_id:s,kind:s,user_id:s,created_at:t,reason:s,details:j'
        WHEN 'stock_movement_relinks' THEN
            'id:s,movement_id:s,old_fault_id:s,old_ticket_id:s,new_fault_id:s,new_ticket_id:s,user_id:s,created_at:t'
        WHEN 'attachments' THEN 'id:s,ref_type:s,ref_id:s,doc_kind:s,size_bytes:n,sha256:s,created_at:t'
        -- Betriebsmittelausgabe: die Zeile und, je für sich, ihre später gesetzten Kennzeichen
        WHEN 'bm_issues' THEN
            'id:s,movement_id:s,kind:s,part_id:s,storage_node_id:s,person_id:s,cost_center_id:s,infrastructure_id:s,'
            || 'qty:n,unit_price:n,cost:n,created_by:s,created_at:t,replaces_id:s,recorded_at:t'
        WHEN 'bm_issues_superseded' THEN 'id:s,superseded_at:t,superseded_by:s,superseded_reason:s'
        WHEN 'bm_issues_storno' THEN 'id:s,storno_movement_id:s'
        ELSE NULL END;
    IF spec IS NULL THEN RAISE EXCEPTION 'pdh_ledger_row_text: unbekannte Tabelle %', tbl; END IF;
    FOREACH part IN ARRAY string_to_array(spec, ',') LOOP
        k := split_part(part, ':', 1);
        kind := split_part(part, ':', 2);
        v := r -> k;
        IF v IS NULL OR jsonb_typeof(v) = 'null' THEN
            cell := '\N';
        ELSIF kind = 't' THEN
            cell := floor(extract(epoch FROM (r ->> k)::timestamptz) * 1000000)::bigint::text;
        ELSIF kind = 'n' THEN
            cell := ((r ->> k)::numeric(18,4))::text;
        ELSIF kind = 'j' THEN
            cell := v::text;
        ELSE
            cell := r ->> k;
        END IF;
        IF kind IN ('s', 'j') THEN
            cell := replace(replace(replace(cell, E'\\', E'\\\\'), chr(31), E'\\x1f'), E'\n', E'\\n');
        END IF;
        out := out || cell;
    END LOOP;
    RETURN tbl || chr(31) || array_to_string(out, chr(31));
END;
$$ LANGUAGE plpgsql STABLE;

-- Siegeln und Nachrechnen lesen je Tag nach dem Zeitpunkt (Bewegungen: idx_movement_date)
CREATE INDEX IF NOT EXISTS idx_inv_count_entries_time   ON inventory_count_entries (counted_at);
CREATE INDEX IF NOT EXISTS idx_inv_confirmations_time   ON inventory_confirmations (confirmed_at);
CREATE INDEX IF NOT EXISTS idx_inv_session_events_time  ON inventory_session_events (created_at);
CREATE INDEX IF NOT EXISTS idx_stock_movement_relinks_time ON stock_movement_relinks (created_at);
CREATE INDEX IF NOT EXISTS idx_attachments_stocktake_time ON attachments (created_at) WHERE doc_kind LIKE 'stocktake\_%';

-- Alle versiegelten Zeilen eines Zeitraums [von, bis) in fester Reihenfolge (Tabelle, Zeit, id)
CREATE OR REPLACE FUNCTION pdh_ledger_rows(from_ts timestamptz, to_ts timestamptz)
RETURNS TABLE(tbl text, ts timestamptz, id text, txt text) AS $$
    SELECT 'stock_movements'::text, m.created_at, m.id::text, pdh_ledger_row_text('stock_movements', to_jsonb(m))
      FROM stock_movements m WHERE m.created_at >= from_ts AND m.created_at < to_ts
    UNION ALL
    SELECT 'inventory_count_entries', e.counted_at, e.id::text, pdh_ledger_row_text('inventory_count_entries', to_jsonb(e))
      FROM inventory_count_entries e WHERE e.counted_at >= from_ts AND e.counted_at < to_ts
    UNION ALL
    SELECT 'inventory_confirmations', c.confirmed_at, c.id::text, pdh_ledger_row_text('inventory_confirmations', to_jsonb(c))
      FROM inventory_confirmations c WHERE c.confirmed_at >= from_ts AND c.confirmed_at < to_ts
    UNION ALL
    SELECT 'inventory_session_events', v.created_at, v.id::text, pdh_ledger_row_text('inventory_session_events', to_jsonb(v))
      FROM inventory_session_events v WHERE v.created_at >= from_ts AND v.created_at < to_ts
    UNION ALL
    SELECT 'stock_movement_relinks', l.created_at, l.id::text, pdh_ledger_row_text('stock_movement_relinks', to_jsonb(l))
      FROM stock_movement_relinks l WHERE l.created_at >= from_ts AND l.created_at < to_ts
    UNION ALL
    SELECT 'attachments', a.created_at, a.id::text, pdh_ledger_row_text('attachments', to_jsonb(a))
      FROM attachments a WHERE a.doc_kind LIKE 'stocktake\_%' AND a.created_at >= from_ts AND a.created_at < to_ts
    UNION ALL
    SELECT 'bm_issues', b.recorded_at, b.id::text, pdh_ledger_row_text('bm_issues', to_jsonb(b))
      FROM bm_issues b WHERE b.recorded_at >= from_ts AND b.recorded_at < to_ts
    UNION ALL
    SELECT 'bm_issues_superseded', b.superseded_at, b.id::text, pdh_ledger_row_text('bm_issues_superseded', to_jsonb(b))
      FROM bm_issues b WHERE b.superseded_at >= from_ts AND b.superseded_at < to_ts
    UNION ALL
    SELECT 'bm_issues_storno', s.created_at, b.id::text, pdh_ledger_row_text('bm_issues_storno', to_jsonb(b))
      FROM bm_issues b JOIN stock_movements s ON s.id = b.storno_movement_id
     WHERE s.created_at >= from_ts AND s.created_at < to_ts
$$ LANGUAGE sql STABLE;

-- Prüfsumme eines Zeitraums, verkettet mit dem vorigen Siegel (algo_version 1):
-- sha256(prev_hex \n "ledger-v1" \n Zeilen-Prüfsummen in fester Reihenfolge)
CREATE OR REPLACE FUNCTION pdh_ledger_hash(from_ts timestamptz, to_ts timestamptz, prev bytea)
RETURNS TABLE(row_count integer, hash bytea) AS $$
    SELECT count(*)::integer,
           sha256(convert_to(
               COALESCE(encode(prev, 'hex'), '') || E'\n' || 'ledger-v1' || E'\n'
               || COALESCE(string_agg(encode(sha256(convert_to(r.txt, 'UTF8')), 'hex'), '' ORDER BY r.tbl, r.ts, r.id), ''),
               'UTF8'))
      FROM pdh_ledger_rows(from_ts, to_ts) r
$$ LANGUAGE sql STABLE;

-- Verbrauch je Vorgang und Teil (FE-19): stock_effect = Bestandswirkung aller Bewegungen mit
-- diesem Vorgangsbezug (wie die Materiallisten am Vorgang); consumed = Wirkung von out/in/storno
-- plus Menge der consume-Zeilen (offene Reservierungen nicht).
CREATE OR REPLACE VIEW stock_consumption AS
WITH m AS (
    SELECT 'fault'::text AS ref_type, fault_id AS ref_id, part_id, type, qty, qty_before, qty_after
      FROM stock_movements WHERE fault_id IS NOT NULL
    UNION ALL
    SELECT 'ticket', ticket_id, part_id, type, qty, qty_before, qty_after
      FROM stock_movements WHERE ticket_id IS NOT NULL
    UNION ALL
    SELECT 'task', task_id, part_id, type, qty, qty_before, qty_after
      FROM stock_movements WHERE task_id IS NOT NULL
    UNION ALL
    SELECT 'maintenance_task', maintenance_task_id, part_id, type, qty, qty_before, qty_after
      FROM stock_movements WHERE maintenance_task_id IS NOT NULL
    UNION ALL
    SELECT 'infrastructure', infrastructure_id, part_id, type, qty, qty_before, qty_after
      FROM stock_movements WHERE infrastructure_id IS NOT NULL
)
SELECT ref_type, ref_id, part_id,
       SUM(qty_before - qty_after) AS stock_effect,
       SUM(CASE WHEN type::text IN ('out', 'in', 'storno') THEN qty_before - qty_after
                WHEN type::text = 'consume' THEN qty
                ELSE 0 END) AS consumed
  FROM m
 GROUP BY ref_type, ref_id, part_id;

------------------------------------------------------------------------------------------
-- 7. Fremdschlüssel auf RESTRICT (FE-8) – alle passenden über pg_constraint
------------------------------------------------------------------------------------------
DO $$
DECLARE c record; def text;
BEGIN
    FOR c IN
        SELECT con.conrelid::regclass AS tbl, con.conname, pg_get_constraintdef(con.oid) AS def
          FROM pg_constraint con
         WHERE con.contype = 'f' AND con.confdeltype IN ('n', 'c', 'd')
           AND (
                (con.conrelid = 'stock_movements'::regclass AND con.confrelid IN
                    ('faults'::regclass, 'tickets'::regclass, 'tasks'::regclass,
                     'maintenance_tasks'::regclass, 'infrastructure'::regclass))
             OR (con.conrelid = 'bm_issues'::regclass AND con.confrelid IN
                    ('stock_movements'::regclass, 'spare_parts'::regclass, 'storage_nodes'::regclass,
                     'cost_centers'::regclass, 'infrastructure'::regclass))
             OR (con.conrelid = 'inventory_session_items'::regclass AND con.confrelid = 'inventory_sessions'::regclass)
           )
    LOOP
        def := regexp_replace(c.def, 'ON DELETE (SET NULL|CASCADE|SET DEFAULT)', 'ON DELETE RESTRICT');
        EXECUTE format('ALTER TABLE %s DROP CONSTRAINT IF EXISTS %I', c.tbl, c.conname);
        EXECUTE format('ALTER TABLE %s ADD CONSTRAINT %I %s', c.tbl, c.conname, def);
    END LOOP;
END $$;

------------------------------------------------------------------------------------------
-- 8. Auslöser-Funktionen
------------------------------------------------------------------------------------------
-- Lagerbewegungen: nur hinzufügen (FE-5, FE-6). Einzige Ausnahme: Umhängen beim Umwandeln
-- Ticket <-> Störung, freigegeben mit set_config('pdh.movement_relink', 'on', true); das
-- Protokoll schreibt der Auslöser selbst.
CREATE OR REPLACE FUNCTION pdh_frozen_stock_movements() RETURNS trigger AS $$
DECLARE actor uuid;
BEGIN
    IF TG_OP = 'UPDATE'
       AND COALESCE(current_setting('pdh.movement_relink', true), '') = 'on'
       AND (to_jsonb(NEW) - 'fault_id' - 'ticket_id') = (to_jsonb(OLD) - 'fault_id' - 'ticket_id')
       AND ((OLD.fault_id IS NOT NULL AND NEW.fault_id IS NULL AND OLD.ticket_id IS NULL AND NEW.ticket_id IS NOT NULL)
         OR (OLD.ticket_id IS NOT NULL AND NEW.ticket_id IS NULL AND OLD.fault_id IS NULL AND NEW.fault_id IS NOT NULL))
    THEN
        BEGIN
            actor := NULLIF(current_setting('pdh.actor', true), '')::uuid;
        EXCEPTION WHEN others THEN
            actor := NULL;
        END;
        INSERT INTO stock_movement_relinks (movement_id, old_fault_id, old_ticket_id, new_fault_id, new_ticket_id, user_id)
        VALUES (OLD.id, OLD.fault_id, OLD.ticket_id, NEW.fault_id, NEW.ticket_id, actor);
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Lagerbuchungen sind festgeschrieben – Korrekturen bitte als Storno oder Korrektur buchen.' USING ERRCODE = 'P0001';
END;
$$ LANGUAGE plpgsql;

-- Betriebsmittelausgabe: nichts löschen; nachträglich nur je einmal das Storno-Kennzeichen oder
-- die Angaben „ersetzt durch eine Berichtigung“.
CREATE OR REPLACE FUNCTION pdh_frozen_bm_issues() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.storno_movement_id IS NULL AND NEW.storno_movement_id IS NOT NULL
           AND (to_jsonb(NEW) - 'storno_movement_id') = (to_jsonb(OLD) - 'storno_movement_id') THEN
            RETURN NEW;
        END IF;
        IF OLD.superseded_at IS NULL AND NEW.superseded_at IS NOT NULL
           AND (to_jsonb(NEW) - 'superseded_at' - 'superseded_by' - 'superseded_reason')
             = (to_jsonb(OLD) - 'superseded_at' - 'superseded_by' - 'superseded_reason') THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'Betriebsmittelausgaben sind festgeschrieben – bitte stornieren oder berichtigen.' USING ERRCODE = 'P0001';
END;
$$ LANGUAGE plpgsql;

-- TRUNCATE (zeilenbezogene Auslöser greifen dort nicht)
CREATE OR REPLACE FUNCTION pdh_frozen_truncate() RETURNS trigger AS $$
BEGIN
    -- Anhänge sind nur festgeschrieben, soweit es Nachweise einer Inventur gibt
    IF TG_TABLE_NAME = 'attachments' AND NOT EXISTS (SELECT 1 FROM attachments WHERE doc_kind LIKE 'stocktake\_%') THEN
        RETURN NULL;
    END IF;
    RAISE EXCEPTION 'Die Tabelle „%“ ist festgeschrieben und kann nicht geleert werden.', TG_TABLE_NAME USING ERRCODE = 'P0001';
END;
$$ LANGUAGE plpgsql;

-- Nur fortschreibbare Tabellen: kein UPDATE, kein DELETE
CREATE OR REPLACE FUNCTION pdh_append_only() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'Einträge in „%“ sind festgeschrieben und können nicht geändert oder gelöscht werden.', TG_TABLE_NAME USING ERRCODE = 'P0001';
END;
$$ LANGUAGE plpgsql;

-- Inventuren: Änderungen nur wie vorgesehen (open -> booked | cancelled, booked -> reversed)
CREATE OR REPLACE FUNCTION pdh_frozen_inventory_sessions() RETURNS trigger AS $$
DECLARE
    o text := OLD.status::text; n text := NEW.status::text;
    skip text[] := ARRAY['status', 'booked_by', 'booked_at', 'cancelled_by', 'cancelled_at', 'cancel_reason',
                         'reversed_by', 'reversed_at', 'reversed_reason', 'number'];
    jo jsonb; jn jsonb; k text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Inventuren sind festgeschrieben und können nicht gelöscht werden.' USING ERRCODE = 'P0001';
    END IF;
    jo := to_jsonb(OLD); jn := to_jsonb(NEW);
    FOREACH k IN ARRAY skip LOOP jo := jo - k; jn := jn - k; END LOOP;
    IF o = 'open' THEN
        -- offen: nur der Bereich (root_node_id) darf noch ergänzt werden
        jo := jo - 'root_node_id'; jn := jn - 'root_node_id';
    END IF;
    IF jo IS DISTINCT FROM jn THEN
        RAISE EXCEPTION 'Die Inventur % ist festgeschrieben – die Angaben bleiben unverändert.', OLD.number USING ERRCODE = 'P0001';
    END IF;
    IF o = 'open' AND n = 'open' THEN RETURN NEW; END IF;
    IF o = 'open' AND n = 'booked' THEN
        IF NEW.booked_by IS NULL OR NEW.booked_at IS NULL THEN
            RAISE EXCEPTION 'Beim Buchen einer Inventur müssen Person und Zeit gesetzt sein.' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    IF o = 'open' AND n = 'cancelled' THEN
        IF NEW.cancelled_by IS NULL OR NEW.cancelled_at IS NULL
           OR char_length(btrim(COALESCE(NEW.cancel_reason, ''))) < 10 THEN
            RAISE EXCEPTION 'Zum Abbrechen einer Inventur gehören Person, Zeit und ein Grund (mindestens 10 Zeichen).' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    IF o = 'booked' AND n = 'reversed' THEN
        IF NEW.reversed_by IS NULL OR NEW.reversed_at IS NULL
           OR char_length(btrim(COALESCE(NEW.reversed_reason, ''))) < 10 THEN
            RAISE EXCEPTION 'Zum Stornieren einer Inventur gehören Person, Zeit und ein Grund (mindestens 10 Zeichen).' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    IF o = n AND o IN ('booked', 'cancelled', 'reversed') AND to_jsonb(OLD) = to_jsonb(NEW) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Die Inventur % ist abgeschlossen und festgeschrieben.', OLD.number USING ERRCODE = 'P0001';
END;
$$ LANGUAGE plpgsql;

-- Zeilen einer Inventur: nur bei offener Sitzung, nie löschen
CREATE OR REPLACE FUNCTION pdh_frozen_inventory_items() RETURNS trigger AS $$
DECLARE st text; num text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Zeilen einer Inventur sind festgeschrieben und können nicht gelöscht werden.' USING ERRCODE = 'P0001';
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.session_id IS DISTINCT FROM OLD.session_id THEN
        RAISE EXCEPTION 'Eine Zeile gehört fest zu ihrer Inventur.' USING ERRCODE = 'P0001';
    END IF;
    -- FOR SHARE: ein laufender Abschluss (Buchen, Abbrechen) wird abgewartet, sonst käme die
    -- Zeile noch nach dem Abschluss in die festgeschriebene Inventur.
    SELECT s.status::text, s.number INTO st, num FROM inventory_sessions s WHERE s.id = NEW.session_id FOR SHARE;
    IF st IS DISTINCT FROM 'open' THEN
        RAISE EXCEPTION 'Die Inventur % ist abgeschlossen – die Zählliste bleibt unverändert.', COALESCE(num, '') USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Zähleinträge, Bestätigungen, Bereichsorte: hinzufügen nur bei offener Inventur
CREATE OR REPLACE FUNCTION pdh_frozen_session_insert() RETURNS trigger AS $$
DECLARE st text; num text;
BEGIN
    -- FOR SHARE: ein laufender Abschluss (Buchen, Abbrechen) wird abgewartet, sonst käme die
    -- Zeile noch nach dem Abschluss in die festgeschriebene Inventur.
    SELECT s.status::text, s.number INTO st, num FROM inventory_sessions s WHERE s.id = NEW.session_id FOR SHARE;
    IF st IS DISTINCT FROM 'open' THEN
        RAISE EXCEPTION 'Die Inventur % ist abgeschlossen – es kann nichts mehr hinzugefügt werden.', COALESCE(num, '') USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Versiegelter Ortstag: nichts mehr einfügen, was in einen schon versiegelten Tag oder in den
-- Zeitraum des Ur-Siegels fiele. Spalte mit dem Zeitpunkt als Argument (TG_ARGV[0]).
-- Jeder Schreiber hält die Siegelsperre (ledger.LockName) bis zum Ende seiner Transaktion
-- geteilt: Der Siegellauf (exklusiv) wartet so auf offene Buchungen und rechnet sie mit.
CREATE OR REPLACE FUNCTION pdh_frozen_sealed_day() RETURNS trigger AS $$
DECLARE ts timestamptz; d date;
BEGIN
    ts := (to_jsonb(NEW) ->> TG_ARGV[0])::timestamptz;
    IF ts IS NULL THEN RETURN NEW; END IF;
    -- von den Anhängen sind nur die Nachweise der Inventur versiegelt
    IF TG_TABLE_NAME = 'attachments' AND COALESCE(to_jsonb(NEW) ->> 'doc_kind', '') NOT LIKE 'stocktake\_%' THEN RETURN NEW; END IF;
    PERFORM pg_advisory_xact_lock_shared(hashtext('ledger_seal'));
    d := pdh_local_day(ts);
    IF EXISTS (SELECT 1 FROM ledger_seals ls WHERE (ls.kind = 'day' AND ls.day = d) OR (ls.kind = 'base' AND ls.day >= d)) THEN
        RAISE EXCEPTION 'Der Tag % ist bereits versiegelt – dazu kann nichts mehr hinzugefügt werden.', to_char(d, 'DD.MM.YYYY') USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Anhänge der Inventur (Protokoll, Storno-Nachtrag, Scan): nicht löschbar, Datei und Zuordnung
-- unveränderbar (FE-11). Die Prüfsumme darf einmal nachgetragen werden, wenn sie noch fehlt und
-- der Tag des Anhangs noch nicht versiegelt ist (sie geht in das Siegel ein, wie created_at).
CREATE OR REPLACE FUNCTION pdh_frozen_attachments() RETURNS trigger AS $$
BEGIN
    IF OLD.doc_kind IS NULL OR OLD.doc_kind NOT LIKE 'stocktake\_%' THEN
        IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
        IF NEW.doc_kind LIKE 'stocktake\_%' THEN
            RAISE EXCEPTION 'Protokolle und Scans der Inventur sind festgeschrieben – ein vorhandener Anhang wird nicht nachträglich dazu.' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Protokolle und Scans der Inventur sind festgeschrieben und können nicht gelöscht werden.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.filepath IS DISTINCT FROM OLD.filepath OR NEW.size_bytes IS DISTINCT FROM OLD.size_bytes
       OR NEW.ref_type IS DISTINCT FROM OLD.ref_type OR NEW.ref_id IS DISTINCT FROM OLD.ref_id
       OR NEW.doc_kind IS DISTINCT FROM OLD.doc_kind OR NEW.created_at IS DISTINCT FROM OLD.created_at
       OR (OLD.sha256 IS NOT NULL AND NEW.sha256 IS DISTINCT FROM OLD.sha256) THEN
        RAISE EXCEPTION 'Protokolle und Scans der Inventur sind festgeschrieben und können nicht geändert werden.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.sha256 IS DISTINCT FROM OLD.sha256 THEN
        PERFORM pg_advisory_xact_lock_shared(hashtext('ledger_seal'));
        IF EXISTS (SELECT 1 FROM ledger_seals ls WHERE (ls.kind = 'day' AND ls.day = pdh_local_day(OLD.created_at))
                                                    OR (ls.kind = 'base' AND ls.day >= pdh_local_day(OLD.created_at))) THEN
            RAISE EXCEPTION 'Der Tag % ist bereits versiegelt – die Prüfsumme kann nicht mehr nachgetragen werden.',
                to_char(pdh_local_day(OLD.created_at), 'DD.MM.YYYY') USING ERRCODE = 'P0001';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Nummer beim Anlegen einer Inventur (FE-26): lückenlos, in derselben Transaktion; scheitert das
-- Anlegen, rollt der Zähler mit zurück. Gesetzte Werte (Wiederherstellung) bleiben.
CREATE OR REPLACE FUNCTION pdh_inventory_session_number() RETURNS trigger AS $$
DECLARE fy text; fye date; n int;
BEGIN
    IF NEW.seq IS NULL OR NEW.fiscal_year IS NULL THEN
        SELECT p.label, p.end_date INTO fy, fye FROM pdh_fiscal_period(NEW.created_at) p;
        INSERT INTO inventory_number_counters (fiscal_year, last) VALUES (fy, 1)
        ON CONFLICT (fiscal_year) DO UPDATE SET last = inventory_number_counters.last + 1
        RETURNING last INTO n;
        NEW.fiscal_year := fy;
        NEW.fiscal_year_end := fye;
        NEW.seq := n;
    ELSIF NEW.fiscal_year_end IS NULL THEN
        SELECT p.end_date INTO fye FROM pdh_fiscal_period(NEW.created_at) p;
        NEW.fiscal_year_end := fye;
    END IF;
    IF NEW.root_node_id IS NULL AND NEW.from_node_id = NEW.to_node_id THEN
        NEW.root_node_id := NEW.from_node_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Was Protokoll und Nachtrag aus den Stammdaten drucken (Pfade, Teile, Namen), mit dem Stand des
-- Abschlusses. Es liegt im Ereignis, ist damit mitversiegelt, und ein später erzeugtes Dokument
-- sieht aus wie ein gleich erzeugtes.
CREATE OR REPLACE FUNCTION pdh_inventory_snapshot(sid uuid) RETURNS jsonb AS $$
    WITH RECURSIVE up AS (
        SELECT n.id AS leaf, n.parent_id, ARRAY[n.name::text] AS path, 1 AS depth
          FROM storage_nodes n
         WHERE n.id IN (SELECT i.storage_node_id FROM inventory_session_items i WHERE i.session_id = sid
                        UNION SELECT unnest(ARRAY[s.from_node_id, s.to_node_id, s.root_node_id])
                                FROM inventory_sessions s WHERE s.id = sid)
        UNION ALL
        SELECT up.leaf, n.parent_id, n.name::text || up.path, up.depth + 1
          FROM up JOIN storage_nodes n ON n.id = up.parent_id WHERE up.depth < 50
    ), paths AS (
        SELECT DISTINCT ON (leaf) leaf, path FROM up ORDER BY leaf, depth DESC
    )
    SELECT jsonb_build_object(
        'nodes', (SELECT COALESCE(jsonb_object_agg(leaf, to_jsonb(path)), '{}'::jsonb) FROM paths),
        'parts', (SELECT COALESCE(jsonb_object_agg(p.id, jsonb_build_array(
                          COALESCE(p.part_number, ''), COALESCE(p.name, ''), COALESCE(p.unit, ''))), '{}'::jsonb)
                    FROM spare_parts p
                   WHERE p.id IN (SELECT i.part_id FROM inventory_session_items i WHERE i.session_id = sid)),
        'users', (SELECT COALESCE(jsonb_object_agg(u.id,
                          COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, '')), '{}'::jsonb)
                    FROM users u
                   WHERE u.id IN (SELECT unnest(ARRAY[s.created_by, s.booked_by, s.cancelled_by, s.reversed_by])
                                    FROM inventory_sessions s WHERE s.id = sid
                                  UNION SELECT e.counted_by FROM inventory_count_entries e WHERE e.session_id = sid
                                  UNION SELECT c.user_id FROM inventory_confirmations c WHERE c.session_id = sid
                                  UNION SELECT v.user_id FROM inventory_session_events v WHERE v.session_id = sid)))
$$ LANGUAGE sql STABLE;

-- Verlauf: Anlegen und Statuswechsel schreibt die Datenbank selbst (Go schreibt nur die übrigen
-- Ereignisse: gezählt, Teil ergänzt, bestätigt, Protokoll erzeugt)
CREATE OR REPLACE FUNCTION pdh_inventory_session_events() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, details)
        VALUES (NEW.id, 'created', NEW.created_by, NEW.created_at, jsonb_build_object('number', NEW.number));
    ELSIF NEW.status IS DISTINCT FROM OLD.status THEN
        IF NEW.status::text = 'booked' THEN
            INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, details)
            VALUES (NEW.id, 'booked', NEW.booked_by, COALESCE(NEW.booked_at, now()),
                    jsonb_build_object('snapshot', pdh_inventory_snapshot(NEW.id)));
        ELSIF NEW.status::text = 'cancelled' THEN
            INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, reason, details)
            VALUES (NEW.id, 'cancelled', NEW.cancelled_by, COALESCE(NEW.cancelled_at, now()), NEW.cancel_reason,
                    jsonb_build_object('snapshot', pdh_inventory_snapshot(NEW.id)));
        ELSIF NEW.status::text = 'reversed' THEN
            INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, reason, details)
            VALUES (NEW.id, 'reversed', NEW.reversed_by, COALESCE(NEW.reversed_at, now()), NEW.reversed_reason,
                    jsonb_build_object('snapshot', pdh_inventory_snapshot(NEW.id)));
        END IF;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Regeln für neue Bewegungen: Buchungsart „Inventur“ nur aus einer Zählung (FE-29), Grund bei
-- Korrektur und Storno (FE-31), Storno mit Pflichtverweis (B8, FE-39), bestandsneutrale Arten.
CREATE OR REPLACE FUNCTION pdh_stock_movement_rules() RETURNS trigger AS $$
DECLARE
    tp text := NEW.type::text;
    orig stock_movements%ROWTYPE;
BEGIN
    IF tp IN ('inventory', 'count') THEN
        IF NEW.stocktake_id IS NULL
           OR COALESCE(current_setting('pdh.stocktake_booking', true), '') <> NEW.stocktake_id::text THEN
            RAISE EXCEPTION 'Inventurbuchungen entstehen nur beim Buchen einer Zählliste (Inventur).' USING ERRCODE = 'P0001';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM inventory_sessions s WHERE s.id = NEW.stocktake_id AND s.status::text = 'open' FOR SHARE) THEN
            RAISE EXCEPTION 'Die Inventur ist nicht mehr offen – es kann nichts mehr gebucht werden.' USING ERRCODE = 'P0001';
        END IF;
    END IF;
    IF tp IN ('consume', 'count') AND NEW.qty_before IS DISTINCT FROM NEW.qty_after THEN
        RAISE EXCEPTION 'Diese Buchungsart ändert den Bestand nicht (Bestand vorher und nachher müssen gleich sein).' USING ERRCODE = 'P0001';
    END IF;
    IF tp IN ('correction', 'storno') AND char_length(btrim(COALESCE(NEW.reason, ''))) = 0 THEN
        RAISE EXCEPTION 'Für eine Korrektur oder ein Storno ist ein Grund Pflicht.' USING ERRCODE = 'P0001';
    END IF;
    IF tp = 'storno' THEN
        IF NEW.cancels_id IS NULL THEN
            RAISE EXCEPTION 'Ein Storno braucht den Verweis auf die stornierte Buchung.' USING ERRCODE = 'P0001';
        END IF;
        SELECT * INTO orig FROM stock_movements WHERE id = NEW.cancels_id;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'Die zu stornierende Buchung gibt es nicht.' USING ERRCODE = 'P0001';
        END IF;
        IF orig.type::text NOT IN ('in', 'out', 'transfer', 'correction')
           AND NOT (orig.type::text = 'inventory' AND orig.stocktake_id IS NOT NULL
                    AND COALESCE(current_setting('pdh.stocktake_reversal', true), '') = orig.stocktake_id::text) THEN
            RAISE EXCEPTION 'Diese Buchung lässt sich nicht stornieren (Reservierungen, Verbrauch, Zählungen und Stornos nicht; Inventuren nur als Ganzes).' USING ERRCODE = 'P0001';
        END IF;
        IF EXISTS (SELECT 1 FROM stock_movements x WHERE x.cancels_id = NEW.cancels_id) THEN
            RAISE EXCEPTION 'Diese Buchung wurde bereits storniert.' USING ERRCODE = 'P0001';
        END IF;
        IF orig.part_id IS DISTINCT FROM NEW.part_id OR orig.storage_node_id IS DISTINCT FROM NEW.storage_node_id THEN
            RAISE EXCEPTION 'Ein Storno gilt für dasselbe Teil am selben Lagerort wie die stornierte Buchung.' USING ERRCODE = 'P0001';
        END IF;
        IF NEW.qty_after - NEW.qty_before IS DISTINCT FROM orig.qty_before - orig.qty_after THEN
            RAISE EXCEPTION 'Ein Storno ist die genaue Gegenbuchung: Es macht die Bestandsänderung der stornierten Buchung vollständig rückgängig.' USING ERRCODE = 'P0001';
        END IF;
    ELSIF NEW.cancels_id IS NOT NULL THEN
        RAISE EXCEPTION 'Nur ein Storno darf auf eine andere Buchung verweisen.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Eine Umbuchung wird nur als Ganzes storniert: Am Ende der Transaktion sind je Position gleich
-- viele Abgangs- wie Zugangszeilen storniert.
CREATE OR REPLACE FUNCTION pdh_storno_transfer_pair() RETURNS trigger AS $$
DECLARE orig stock_movements%ROWTYPE; lopsided boolean;
BEGIN
    SELECT * INTO orig FROM stock_movements WHERE id = NEW.cancels_id;
    IF orig.transfer_id IS NULL THEN RETURN NULL; END IF;
    SELECT count(*) FILTER (WHERE o.type::text = 'transfer') <> count(*) FILTER (WHERE o.type::text = 'in') INTO lopsided
      FROM stock_movements o JOIN stock_movements c ON c.cancels_id = o.id
     WHERE o.transfer_id = orig.transfer_id AND o.part_id = orig.part_id AND o.transfer_pos IS NOT DISTINCT FROM orig.transfer_pos;
    IF lopsided THEN
        RAISE EXCEPTION 'Eine Umbuchung wird nur als Ganzes storniert – beide Seiten gemeinsam.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Teile-/Platzsperre (073), seit 282: bestandsneutrale Arten (Verbrauch, Zählung ohne
-- Abweichung) sind ausgenommen (FE-18, FE-30) – Vorgänge lassen sich weiter abschließen.
CREATE OR REPLACE FUNCTION pdh_block_locked_stock() RETURNS trigger AS $$
DECLARE
    t TEXT;
BEGIN
    IF NEW.type::text IN ('consume', 'count') THEN RETURN NEW; END IF;
    SELECT part_number || ' · ' || name INTO t FROM spare_parts WHERE id = NEW.part_id AND locked_at IS NOT NULL;
    IF FOUND THEN
        RAISE EXCEPTION 'Ersatzteil „%“ ist gesperrt – keine Buchung möglich', t USING ERRCODE = 'P0001';
    END IF;
    IF NEW.storage_node_id IS NOT NULL THEN
        SELECT name INTO t FROM storage_nodes WHERE id = NEW.storage_node_id AND locked_at IS NOT NULL;
        IF FOUND THEN
            RAISE EXCEPTION 'Lagerplatz „%“ ist gesperrt – keine Buchung möglich', t USING ERRCODE = 'P0001';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Bereichssperre (FE-40): Bewegungen im Bereich einer offenen Inventur nur von dieser Inventur
-- (consume und count ausgenommen). Die geteilte Inventursperre nimmt der Auslöser selbst.
CREATE OR REPLACE FUNCTION pdh_stock_area_lock() RETURNS trigger AS $$
DECLARE sid uuid; num text; nm text;
BEGIN
    IF NEW.storage_node_id IS NULL OR NEW.type::text IN ('consume', 'count') THEN RETURN NEW; END IF;
    PERFORM pg_advisory_xact_lock_shared(hashtext('inventory_stocktake'));
    sid := pdh_open_stocktake_for(NEW.storage_node_id);
    IF sid IS NOT NULL AND NEW.stocktake_id IS DISTINCT FROM sid THEN
        SELECT s.number INTO num FROM inventory_sessions s WHERE s.id = sid;
        SELECT n.name INTO nm FROM storage_nodes n WHERE n.id = NEW.storage_node_id;
        RAISE EXCEPTION 'Am Lagerort „%“ läuft die Inventur % – bitte erst buchen oder abbrechen.', nm, num USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Bereichssperre auf den Lagerorten: Anlegen, Kopieren, Verschieben in den Bereich hinein oder
-- aus ihm heraus (FE-40)
CREATE OR REPLACE FUNCTION pdh_storage_area_lock() RETURNS trigger AS $$
DECLARE sid uuid; num text; nm text; chk uuid;
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.parent_id IS NOT DISTINCT FROM OLD.parent_id THEN RETURN NEW; END IF;
    PERFORM pg_advisory_xact_lock_shared(hashtext('inventory_stocktake'));
    IF TG_OP = 'UPDATE' THEN
        chk := OLD.id;                       -- der Ort selbst und seine bisherigen Vorfahren
        sid := pdh_open_stocktake_for(chk);
    END IF;
    IF sid IS NULL AND NEW.parent_id IS NOT NULL THEN
        chk := NEW.parent_id;                -- der neue Elternort
        sid := pdh_open_stocktake_for(chk);
    END IF;
    IF sid IS NOT NULL THEN
        SELECT s.number INTO num FROM inventory_sessions s WHERE s.id = sid;
        SELECT n.name INTO nm FROM storage_nodes n WHERE n.id = chk;
        RAISE EXCEPTION 'Am Lagerort „%“ läuft die Inventur % – bitte erst buchen oder abbrechen.', nm, num USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Rückbuchung einer Reservierung (zuletzt 250), seit 282 (FE-23): Kennung mit pdh_uuid_v7(),
-- Stückpreis aus dem Stammpreis, Bereichssperre über den ganzen Bereich einer offenen Inventur.
CREATE OR REPLACE FUNCTION pdh_reservation_return() RETURNS trigger AS $$
DECLARE
    back NUMERIC;
    cur  NUMERIC;
    uid  UUID;
    ref  UUID;
    refcol TEXT;
    f UUID; t UUID; a UUID; m UUID; i UUID;
    place TEXT; sid UUID; num TEXT; price NUMERIC;
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF NOT OLD.reserved THEN RETURN OLD; END IF;
        back := OLD.qty;
    ELSE
        IF NOT OLD.reserved OR NOT NEW.reserved OR NEW.qty >= OLD.qty THEN RETURN NEW; END IF;
        back := OLD.qty - NEW.qty;
    END IF;
    IF OLD.storage_node_id IS NULL THEN
        IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
        RETURN NEW;
    END IF;

    -- Reihenfolge wie bei jeder Buchung: Inventursperre geteilt, Teil, Lagerplatz
    PERFORM pg_advisory_xact_lock_shared(hashtext('inventory_stocktake'));
    sid := pdh_open_stocktake_for(OLD.storage_node_id);
    IF sid IS NOT NULL THEN
        SELECT n.name INTO place FROM storage_nodes n WHERE n.id = OLD.storage_node_id;
        SELECT s.number INTO num FROM inventory_sessions s WHERE s.id = sid;
        RAISE EXCEPTION 'Am Lagerort „%“ läuft die Inventur % – die Rückbuchung geht erst danach.', place, num USING ERRCODE = 'P0001';
    END IF;
    PERFORM 1 FROM spare_parts WHERE id = OLD.part_id FOR UPDATE;

    refcol := CASE TG_TABLE_NAME WHEN 'fault_pending_parts' THEN 'fault_id'
                                 WHEN 'ticket_pending_parts' THEN 'ticket_id'
                                 WHEN 'infrastructure_pending_parts' THEN 'infrastructure_id'
                                 ELSE 'task_id' END;
    ref := (to_jsonb(OLD) ->> refcol)::uuid;
    CASE TG_TABLE_NAME
        WHEN 'fault_pending_parts' THEN IF EXISTS (SELECT 1 FROM faults WHERE id = ref) THEN f := ref; END IF;
        WHEN 'ticket_pending_parts' THEN IF EXISTS (SELECT 1 FROM tickets WHERE id = ref) THEN t := ref; END IF;
        WHEN 'task_pending_parts' THEN IF EXISTS (SELECT 1 FROM tasks WHERE id = ref) THEN a := ref; END IF;
        WHEN 'infrastructure_pending_parts' THEN IF EXISTS (SELECT 1 FROM infrastructure WHERE id = ref) THEN i := ref; END IF;
        ELSE IF EXISTS (SELECT 1 FROM maintenance_tasks WHERE id = ref) THEN m := ref; END IF;
    END CASE;

    uid := COALESCE(NULLIF(current_setting('pdh.user_id', true), '')::uuid, OLD.created_by);

    SELECT qty INTO cur FROM spare_part_stock
     WHERE part_id = OLD.part_id AND storage_node_id = OLD.storage_node_id FOR UPDATE;
    cur := COALESCE(cur, 0);
    INSERT INTO spare_part_stock (part_id, storage_node_id, qty, updated_at)
    VALUES (OLD.part_id, OLD.storage_node_id, cur + back, NOW())
    ON CONFLICT (part_id, storage_node_id) DO UPDATE SET qty = EXCLUDED.qty, updated_at = NOW();

    SELECT sp.price INTO price FROM spare_parts sp WHERE sp.id = OLD.part_id;

    INSERT INTO stock_movements (id, part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes,
                                 created_by, fault_id, ticket_id, task_id, maintenance_task_id, infrastructure_id, reservation_id,
                                 unit_price, price_source)
    VALUES (pdh_uuid_v7(), OLD.part_id, 'unreserve', back, cur, cur + back, OLD.storage_node_id,
            'Rückbuchung Reservierung',
            CASE WHEN COALESCE(f, t, a, m, i) IS NULL THEN 'Vorgang gelöscht' ELSE '' END,
            uid, f, t, a, m, i, OLD.id,
            CASE WHEN COALESCE(price, 0) > 0 THEN price END,
            CASE WHEN COALESCE(price, 0) > 0 THEN 'master' ELSE 'none' END);

    UPDATE spare_parts SET stock_qty = COALESCE((SELECT SUM(qty) FROM spare_part_stock WHERE part_id = OLD.part_id), 0),
                           updated_at = NOW()
     WHERE id = OLD.part_id;

    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

------------------------------------------------------------------------------------------
-- 9. Ur-Siegel: alles vor dem heutigen Ortstag in einem Wert (vor den Auslösern, damit der
--    Verlauf der Migration selbst nicht an einem Siegel scheitert). Der Nachlauf versiegelt
--    ab dem Tag des Updates.
------------------------------------------------------------------------------------------
INSERT INTO ledger_seals (day, kind, algo_version, rows, hash, prev_hash, note)
SELECT pdh_local_day(now()) - 1, 'base', 1, h.row_count, h.hash, NULL,
       'Altbestand vor Einführung der Festschreibung, nachträglich versiegelt'
  FROM pdh_ledger_hash('-infinity'::timestamptz, pdh_local_day_start(pdh_local_day(now())), NULL) h
 WHERE NOT EXISTS (SELECT 1 FROM ledger_seals WHERE kind = 'base')
ON CONFLICT (day) DO NOTHING;

INSERT INTO ledger_seal_events (kind, message)
SELECT 'base_seal', 'Altbestand vor Einführung der Festschreibung nachträglich versiegelt'
 WHERE NOT EXISTS (SELECT 1 FROM ledger_seal_events WHERE kind = 'base_seal');

------------------------------------------------------------------------------------------
-- 10. Auslöser einschalten (zuletzt; bestehende bleiben, auch abgeschaltete)
------------------------------------------------------------------------------------------
-- Nummer und Verlauf einer Inventur
SELECT pdh_ensure_trigger('trg_pdh_session_number', 'inventory_sessions', 'BEFORE INSERT', 'pdh_inventory_session_number()');
SELECT pdh_ensure_trigger('trg_pdh_session_events', 'inventory_sessions', 'AFTER INSERT OR UPDATE', 'pdh_inventory_session_events()');

-- Regeln für neue Bewegungen und Sperren
SELECT pdh_ensure_trigger('trg_pdh_stock_rules',     'stock_movements', 'BEFORE INSERT', 'pdh_stock_movement_rules()');
SELECT pdh_ensure_trigger('trg_pdh_stock_area_lock', 'stock_movements', 'BEFORE INSERT', 'pdh_stock_area_lock()');
SELECT pdh_ensure_trigger('trg_pdh_storage_area_lock', 'storage_nodes', 'BEFORE INSERT OR UPDATE OF parent_id', 'pdh_storage_area_lock()');

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_pdh_storno_pair' AND tgrelid = 'stock_movements'::regclass) THEN
        CREATE CONSTRAINT TRIGGER trg_pdh_storno_pair AFTER INSERT ON stock_movements
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.cancels_id IS NOT NULL)
            EXECUTE FUNCTION pdh_storno_transfer_pair();
    END IF;
END $$;

-- Festschreibung: Namen beginnen mit trg_pdh_frozen_ (die Wiederherstellung schaltet sie gesondert)
SELECT pdh_ensure_trigger('trg_pdh_frozen_stock_movements', 'stock_movements', 'BEFORE UPDATE OR DELETE', 'pdh_frozen_stock_movements()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_inventory_sessions', 'inventory_sessions', 'BEFORE UPDATE OR DELETE', 'pdh_frozen_inventory_sessions()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_inventory_items', 'inventory_session_items', 'BEFORE INSERT OR UPDATE OR DELETE', 'pdh_frozen_inventory_items()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_attachments', 'attachments', 'BEFORE UPDATE OR DELETE', 'pdh_frozen_attachments()');

SELECT pdh_ensure_trigger('trg_pdh_frozen_append_count_entries',  'inventory_count_entries',  'BEFORE UPDATE OR DELETE', 'pdh_append_only()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_append_confirmations',  'inventory_confirmations',  'BEFORE UPDATE OR DELETE', 'pdh_append_only()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_append_session_nodes',  'inventory_session_nodes',  'BEFORE UPDATE OR DELETE', 'pdh_append_only()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_append_session_events', 'inventory_session_events', 'BEFORE UPDATE OR DELETE', 'pdh_append_only()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_append_relinks',        'stock_movement_relinks',   'BEFORE UPDATE OR DELETE', 'pdh_append_only()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_append_ledger_seals',   'ledger_seals',             'BEFORE UPDATE OR DELETE', 'pdh_append_only()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_append_seal_events',    'ledger_seal_events',       'BEFORE UPDATE OR DELETE', 'pdh_append_only()');

SELECT pdh_ensure_trigger('trg_pdh_frozen_open_count_entries', 'inventory_count_entries', 'BEFORE INSERT', 'pdh_frozen_session_insert()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_open_confirmations', 'inventory_confirmations', 'BEFORE INSERT', 'pdh_frozen_session_insert()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_open_session_nodes', 'inventory_session_nodes', 'BEFORE INSERT', 'pdh_frozen_session_insert()');

SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_movements',     'stock_movements',          'BEFORE INSERT', 'pdh_frozen_sealed_day(''created_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_count_entries', 'inventory_count_entries',  'BEFORE INSERT', 'pdh_frozen_sealed_day(''counted_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_confirmations', 'inventory_confirmations',  'BEFORE INSERT', 'pdh_frozen_sealed_day(''confirmed_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_events',        'inventory_session_events', 'BEFORE INSERT', 'pdh_frozen_sealed_day(''created_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_attachments',   'attachments',              'BEFORE INSERT', 'pdh_frozen_sealed_day(''created_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_bm_issues',            'bm_issues', 'BEFORE UPDATE OR DELETE', 'pdh_frozen_bm_issues()');
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_bm_issues',     'bm_issues', 'BEFORE INSERT', 'pdh_frozen_sealed_day(''recorded_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_bm_superseded', 'bm_issues', 'BEFORE UPDATE OF superseded_at', 'pdh_frozen_sealed_day(''superseded_at'')');
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_bm_issues',   'bm_issues', 'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_sealed_relinks',       'stock_movement_relinks',   'BEFORE INSERT', 'pdh_frozen_sealed_day(''created_at'')');

-- TRUNCATE (FE-7)
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_attachments',     'attachments',              'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_stock_movements',  'stock_movements',          'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_sessions',         'inventory_sessions',       'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_items',            'inventory_session_items',  'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_count_entries',    'inventory_count_entries',  'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_confirmations',    'inventory_confirmations',  'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_session_nodes',    'inventory_session_nodes',  'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_session_events',   'inventory_session_events', 'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_relinks',          'stock_movement_relinks',   'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_ledger_seals',     'ledger_seals',             'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);
SELECT pdh_ensure_trigger('trg_pdh_frozen_truncate_seal_events',      'ledger_seal_events',       'BEFORE TRUNCATE', 'pdh_frozen_truncate()', false);

DROP FUNCTION pdh_ensure_trigger(text, regclass, text, text, boolean);
