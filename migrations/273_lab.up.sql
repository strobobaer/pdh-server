-- 273_lab.up.sql
-- Labor (0.82.139, Entwurf 2026-12-09-labor-design), Teil 1: Prüfpläne, Prüfaufträge (LA-00001 …),
-- Werte je Stück und Merkmal, Bewertung (auch mit Vier-Augen-Freigabe) und Protokoll.
-- Die Spalten für Teil 2 (Auslöser am Plan, Folgen bei n.i.O., Ticket, Bezug zum Ursprungsauftrag,
-- Status „angefordert/geliefert/beantragt“) liegen schon hier, damit Teil 2 ohne Umbau passt; ihre
-- Logik folgt später.
--
-- Rechte (Kategorie „Labor“, mit Abteilungsebene): lab.view, lab.request, lab.test, lab.release,
-- lab.edit, lab.admin (Bereichsadministrator, endgültig löschen). Admin alle; alle übrigen Rollen
-- außer Betrachter, Terminal und Bildschirmschoner nur lab.view und lab.request (vom Anwender
-- am 09.12.2026 bestätigt). Nur hinzufügend.

CREATE SEQUENCE IF NOT EXISTS lab_number_seq START 1;

-- Nummer LA-00001 …: mindestens fünf Stellen, ab 100000 mehr (nie abschneiden).
CREATE OR REPLACE FUNCTION lab_next_number() RETURNS TEXT AS $$
    SELECT 'LA-' || lpad(n::text, greatest(5, length(n::text)), '0') FROM (SELECT nextval('lab_number_seq') AS n) s
$$ LANGUAGE sql;

CREATE TABLE IF NOT EXISTS lab_plans (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name              VARCHAR(200) NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    department_id     UUID REFERENCES departments(id) ON DELETE SET NULL,
    -- Abteilungen zur Zeit des Speicherns (eigene Abteilung, sonst die der Anlage): die Sicht bleibt, auch wenn die Anlage gelöscht wird
    dept_ids          UUID[] NOT NULL DEFAULT '{}',
    -- Ablage der Protokolle: Netzlaufwerk und Unterordner
    drive_id          UUID REFERENCES network_drives(id) ON DELETE SET NULL,
    drive_subfolder   VARCHAR(200) NOT NULL DEFAULT '',
    -- gespeicherte Spaltenzuordnung des Imports ({"piece": "...", "gauge": "...", "features": {"<kürzel>": "<spalte>"}})
    import_map        JSONB NOT NULL DEFAULT '{}'::jsonb,
    four_eyes         BOOLEAN NOT NULL DEFAULT false,
    eval_mode         VARCHAR(10) NOT NULL DEFAULT 'each' CHECK (eval_mode IN ('each', 'mean', 'stats')),
    min_cpk           DOUBLE PRECISION NOT NULL DEFAULT 1.33 CHECK (min_cpk > 0 AND min_cpk <= 100),
    -- Teil 2: Auslöser (mehrere zugleich)
    trig_manual       BOOLEAN NOT NULL DEFAULT true,
    trig_request      BOOLEAN NOT NULL DEFAULT true,
    trig_interval     VARCHAR(10) NOT NULL DEFAULT '' CHECK (trig_interval IN ('', 'daily', 'shift', 'weekly', 'monthly', 'days')),
    trig_every_days   INTEGER NOT NULL DEFAULT 1 CHECK (trig_every_days >= 1 AND trig_every_days <= 365),
    trig_at           TIME,
    trig_ev_setup     BOOLEAN NOT NULL DEFAULT false,
    trig_ev_maint     BOOLEAN NOT NULL DEFAULT false,
    trig_ev_fault     BOOLEAN NOT NULL DEFAULT false,
    trig_ev_start     BOOLEAN NOT NULL DEFAULT false,
    -- Teil 2: Folgen bei n.i.O. (Vorgabe: alle an)
    on_nok_ticket     BOOLEAN NOT NULL DEFAULT true,
    on_nok_warn       BOOLEAN NOT NULL DEFAULT true,
    on_nok_recheck    BOOLEAN NOT NULL DEFAULT true,
    on_nok_notify     BOOLEAN NOT NULL DEFAULT true,
    lab_group_id      UUID REFERENCES user_groups(id) ON DELETE SET NULL,
    active            BOOLEAN NOT NULL DEFAULT true,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by        UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_lab_plans_infra ON lab_plans (infrastructure_id);

CREATE TABLE IF NOT EXISTS lab_plan_features (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    plan_id        UUID NOT NULL REFERENCES lab_plans(id) ON DELETE CASCADE,
    position       INTEGER NOT NULL DEFAULT 0,
    key            VARCHAR(40) NOT NULL,
    name           VARCHAR(120) NOT NULL,
    kind           VARCHAR(10) NOT NULL CHECK (kind IN ('measure', 'calc', 'passfail', 'text')),
    unit           VARCHAR(30) NOT NULL DEFAULT '',
    nominal        DOUBLE PRECISION,
    lower_limit    DOUBLE PRECISION,
    upper_limit    DOUBLE PRECISION,
    decimals       INTEGER NOT NULL DEFAULT 2 CHECK (decimals >= 0 AND decimals <= 8),
    formula        TEXT NOT NULL DEFAULT '',
    gauge_required BOOLEAN NOT NULL DEFAULT false,
    eval_mode      VARCHAR(10) NOT NULL DEFAULT '' CHECK (eval_mode IN ('', 'each', 'mean', 'stats')),
    UNIQUE (plan_id, key)
);

CREATE TABLE IF NOT EXISTS lab_orders (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    number            TEXT NOT NULL UNIQUE DEFAULT lab_next_number(),
    plan_id           UUID REFERENCES lab_plans(id) ON DELETE SET NULL,
    plan_name         VARCHAR(200) NOT NULL DEFAULT '',
    title             VARCHAR(200) NOT NULL,
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    -- Abteilungen der Anlage zur Zeit des Anlegens (Rückfall: die des Plans): Löschen der Anlage erweitert die Sicht nicht
    dept_ids          UUID[] NOT NULL DEFAULT '{}',
    pieces           INTEGER NOT NULL DEFAULT 1 CHECK (pieces >= 1 AND pieces <= 100),
    charge            VARCHAR(120) NOT NULL DEFAULT '',
    due_on            DATE,
    -- applied = beantragt, requested = Probe angefordert, delivered = Probe geliefert (Teil 2);
    -- in_test = in Prüfung, review = zur Freigabe (Vier-Augen), done = bewertet
    status            VARCHAR(12) NOT NULL DEFAULT 'in_test' CHECK (status IN ('applied', 'requested', 'delivered', 'in_test', 'review', 'done', 'rejected')),
    result            VARCHAR(4) CHECK (result IN ('ok', 'nok')),
    -- feste Kopie der Einstellungen des Plans zur Zeit des Anlegens
    four_eyes         BOOLEAN NOT NULL DEFAULT false,
    eval_mode         VARCHAR(10) NOT NULL DEFAULT 'each' CHECK (eval_mode IN ('each', 'mean', 'stats')),
    min_cpk           DOUBLE PRECISION NOT NULL DEFAULT 1.33,
    drive_id          UUID REFERENCES network_drives(id) ON DELETE SET NULL,
    drive_subfolder   VARCHAR(200) NOT NULL DEFAULT '',
    -- Vorschlag und Freigabe
    proposed_result   VARCHAR(4) CHECK (proposed_result IN ('ok', 'nok')),
    proposed_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    proposed_at       TIMESTAMPTZ,
    evaluated_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    evaluated_at      TIMESTAMPTZ,
    reject_reason     TEXT NOT NULL DEFAULT '',
    note              TEXT NOT NULL DEFAULT '',
    -- Teil 2
    ticket_id         UUID REFERENCES tickets(id) ON DELETE SET NULL,
    origin_order_id   UUID REFERENCES lab_orders(id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by        UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_lab_orders_infra ON lab_orders (infrastructure_id);
CREATE INDEX IF NOT EXISTS idx_lab_orders_plan ON lab_orders (plan_id);
CREATE INDEX IF NOT EXISTS idx_lab_orders_status ON lab_orders (status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_lab_orders_ticket ON lab_orders (ticket_id) WHERE ticket_id IS NOT NULL;

-- feste Kopie der Merkmale (spätere Planänderungen verändern alte Prüfungen nicht)
CREATE TABLE IF NOT EXISTS lab_order_features (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    order_id       UUID NOT NULL REFERENCES lab_orders(id) ON DELETE CASCADE,
    position       INTEGER NOT NULL DEFAULT 0,
    key            VARCHAR(40) NOT NULL,
    name           VARCHAR(120) NOT NULL,
    kind           VARCHAR(10) NOT NULL CHECK (kind IN ('measure', 'calc', 'passfail', 'text')),
    unit           VARCHAR(30) NOT NULL DEFAULT '',
    nominal        DOUBLE PRECISION,
    lower_limit    DOUBLE PRECISION,
    upper_limit    DOUBLE PRECISION,
    decimals       INTEGER NOT NULL DEFAULT 2,
    formula        TEXT NOT NULL DEFAULT '',
    gauge_required BOOLEAN NOT NULL DEFAULT false,
    eval_mode      VARCHAR(10) NOT NULL DEFAULT '' CHECK (eval_mode IN ('', 'each', 'mean', 'stats')),
    UNIQUE (order_id, key)
);

CREATE TABLE IF NOT EXISTS lab_values (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    order_id     UUID NOT NULL REFERENCES lab_orders(id) ON DELETE CASCADE,
    feature_id   UUID NOT NULL REFERENCES lab_order_features(id) ON DELETE CASCADE,
    piece        INTEGER NOT NULL CHECK (piece >= 1 AND piece <= 100),
    raw          TEXT NOT NULL DEFAULT '',
    num          DOUBLE PRECISION,
    ok           BOOLEAN,            -- i.O./n.i.O.-Merkmal
    within       BOOLEAN,            -- Messwert/berechnet: innerhalb der Grenzen
    error        TEXT NOT NULL DEFAULT '',
    gauge_id     UUID REFERENCES gauges(id) ON DELETE SET NULL,
    gauge_number TEXT NOT NULL DEFAULT '',
    source       VARCHAR(10) NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'csv', 'excel', 'calc')),
    updated_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (order_id, feature_id, piece)
);
CREATE INDEX IF NOT EXISTS idx_lab_values_gauge ON lab_values (gauge_id) WHERE gauge_id IS NOT NULL;
-- Abteilung ab dem Anlegen fest (auch gegenüber einer früheren Fassung dieser Migration):
-- Rechte, Listen und Sicht nutzen nur dept_ids, nie die spätere Abteilung der Anlage.
-- Spalte zuerst ohne NOT NULL: so bleiben Zeilen einer früheren Fassung (Spalte fehlte) als NULL erkennbar.
ALTER TABLE lab_plans  ADD COLUMN IF NOT EXISTS dept_ids UUID[];
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS dept_ids UUID[];

-- Beim Anlegen ohne ausdrückliche Abteilungen: Abteilung(en) der Anlage, beim Auftrag sonst die des Plans.
CREATE OR REPLACE FUNCTION lab_fill_order_depts() RETURNS trigger AS $$
BEGIN
    IF cardinality(NEW.dept_ids) = 0 THEN
        SELECT COALESCE(array_agg(d.department_id), '{}') INTO NEW.dept_ids
          FROM infrastructure_department d WHERE d.infrastructure_id = NEW.infrastructure_id;
    END IF;
    IF cardinality(NEW.dept_ids) = 0 AND NEW.plan_id IS NOT NULL THEN
        SELECT COALESCE(p.dept_ids, '{}') INTO NEW.dept_ids FROM lab_plans p WHERE p.id = NEW.plan_id;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_lab_orders_depts ON lab_orders;
CREATE TRIGGER trg_lab_orders_depts BEFORE INSERT ON lab_orders FOR EACH ROW EXECUTE FUNCTION lab_fill_order_depts();

CREATE OR REPLACE FUNCTION lab_fill_plan_depts() RETURNS trigger AS $$
BEGIN
    IF cardinality(NEW.dept_ids) = 0 THEN
        IF NEW.department_id IS NOT NULL THEN
            NEW.dept_ids := ARRAY[NEW.department_id];
        ELSE
            SELECT COALESCE(array_agg(d.department_id), '{}') INTO NEW.dept_ids
              FROM infrastructure_department d WHERE d.infrastructure_id = NEW.infrastructure_id;
        END IF;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_lab_plans_depts ON lab_plans;
CREATE TRIGGER trg_lab_plans_depts BEFORE INSERT ON lab_plans FOR EACH ROW EXECUTE FUNCTION lab_fill_plan_depts();

-- Nachtrag nur für Zeilen ohne Eintrag (NULL, aus einer früheren Fassung). „Ohne Abteilung“ steht danach immer als
-- leeres Feld '{}' – ein zweiter Lauf ordnet nichts mehr zu.
UPDATE lab_plans p SET dept_ids = CASE WHEN p.department_id IS NOT NULL THEN ARRAY[p.department_id]
        ELSE COALESCE((SELECT array_agg(d.department_id) FROM infrastructure_department d WHERE d.infrastructure_id = p.infrastructure_id), '{}') END
 WHERE p.dept_ids IS NULL;
UPDATE lab_orders o SET dept_ids = COALESCE(
        (SELECT array_agg(d.department_id) FROM infrastructure_department d WHERE d.infrastructure_id = o.infrastructure_id),
        (SELECT p.dept_ids FROM lab_plans p WHERE p.id = o.plan_id), '{}')
 WHERE o.dept_ids IS NULL;
ALTER TABLE lab_plans  ALTER COLUMN dept_ids SET DEFAULT '{}';
ALTER TABLE lab_plans  ALTER COLUMN dept_ids SET NOT NULL;
ALTER TABLE lab_orders ALTER COLUMN dept_ids SET DEFAULT '{}';
ALTER TABLE lab_orders ALTER COLUMN dept_ids SET NOT NULL;

INSERT INTO permissions (key, label, category) VALUES
    ('lab.view',   'Labor: ansehen', 'Labor'),
    ('lab.request', 'Labor: Prüfung beantragen', 'Labor'),
    ('lab.test',    'Labor: Prüfaufträge anlegen, Werte erfassen und Bewertung vorschlagen', 'Labor'),
    ('lab.release', 'Labor: bewerten, freigeben und Protokoll erzeugen', 'Labor'),
    ('lab.edit',    'Labor: Prüfpläne bearbeiten', 'Labor'),
    ('lab.admin',   'Labor: endgültig löschen (Bereichsadministrator)', 'Labor')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key LIKE 'lab.%'
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key NOT IN ('admin', 'viewer', 'terminal', 'bildschirmschoner')
   AND p.key IN ('lab.view', 'lab.request')
ON CONFLICT DO NOTHING;
