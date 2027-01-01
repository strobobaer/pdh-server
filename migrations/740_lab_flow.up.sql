-- 740_lab_flow.up.sql
-- Labor Teil 2 (0.82.537, Entwurf 2026-12-09-labor-design): Antrag und Probenanforderung, Auslöser der
-- Prüfpläne (Intervall, Rüsten, Wartung, Störung, Anlauf), Werte aus Verbindungen und Folgen bei n.i.O.
-- Die Spalten trig_* und on_nok_* am Plan gibt es seit Migration 273. Nur hinzufügend, beliebig oft
-- ausführbar. Keine neuen Rechte: lab.request, lab.test, lab.release und lab.edit tragen alles.

-- Plan: wer die Probe bringt, Umfang eines automatischen Auftrags, Beginn und Stand der Auslöser.
ALTER TABLE lab_plans ADD COLUMN IF NOT EXISTS sample_group_id UUID REFERENCES user_groups(id) ON DELETE SET NULL;
ALTER TABLE lab_plans ADD COLUMN IF NOT EXISTS sample_department_id UUID REFERENCES departments(id) ON DELETE SET NULL;
ALTER TABLE lab_plans ADD COLUMN IF NOT EXISTS auto_pieces INTEGER NOT NULL DEFAULT 1 CHECK (auto_pieces >= 1 AND auto_pieces <= 100);
-- trig_from: erster Tag des Intervalls (Anker für wöchentlich, monatlich und „alle N Tage“).
-- trig_since: erst Anlässe nach diesem Zeitpunkt zählen (gesetzt, wenn jemand die Auslöser ändert).
-- trig_slot: letzter erledigter Zeitpunkt des Intervalls.
ALTER TABLE lab_plans ADD COLUMN IF NOT EXISTS trig_from DATE;
ALTER TABLE lab_plans ADD COLUMN IF NOT EXISTS trig_since TIMESTAMPTZ;
ALTER TABLE lab_plans ADD COLUMN IF NOT EXISTS trig_slot TIMESTAMPTZ;

-- Merkmale: Verbindungswert, aus dem der Messwert übernommen werden kann.
ALTER TABLE lab_plan_features ADD COLUMN IF NOT EXISTS source_mapping_id UUID REFERENCES import_mappings(id) ON DELETE SET NULL;
ALTER TABLE lab_order_features ADD COLUMN IF NOT EXISTS source_mapping_id UUID REFERENCES import_mappings(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_lab_plan_features_source ON lab_plan_features (source_mapping_id) WHERE source_mapping_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_lab_order_features_source ON lab_order_features (source_mapping_id) WHERE source_mapping_id IS NOT NULL;

-- Auftrag: Anlass, Empfänger der Anforderung und feste Kopie der Folgen bei n.i.O.
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS trig VARCHAR(10) NOT NULL DEFAULT 'manual'
    CHECK (trig IN ('manual', 'request', 'interval', 'setup', 'maint', 'fault', 'start', 'recheck'));
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS trig_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS sample_group_id UUID REFERENCES user_groups(id) ON DELETE SET NULL;
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS sample_department_id UUID REFERENCES departments(id) ON DELETE SET NULL;
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS lab_group_id UUID REFERENCES user_groups(id) ON DELETE SET NULL;
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS applied_by UUID REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS delivered_by UUID REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_lab_orders_origin ON lab_orders (origin_order_id) WHERE origin_order_id IS NOT NULL;

-- Folgen bei n.i.O.: offene Aufträge bekommen die Einstellung ihres Plans; schon bewertete bleiben ohne
-- Folgen, damit durch das Update keine alten Warnhinweise auftauchen. Der Block läuft nur beim ersten Mal.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                    WHERE table_schema = current_schema() AND table_name = 'lab_orders' AND column_name = 'on_nok_warn') THEN
        ALTER TABLE lab_orders
            ADD COLUMN on_nok_ticket  BOOLEAN NOT NULL DEFAULT false,
            ADD COLUMN on_nok_warn    BOOLEAN NOT NULL DEFAULT false,
            ADD COLUMN on_nok_recheck BOOLEAN NOT NULL DEFAULT false,
            ADD COLUMN on_nok_notify  BOOLEAN NOT NULL DEFAULT false;
        UPDATE lab_orders o SET on_nok_ticket = p.on_nok_ticket, on_nok_warn = p.on_nok_warn,
               on_nok_recheck = p.on_nok_recheck, on_nok_notify = p.on_nok_notify, lab_group_id = p.lab_group_id
          FROM lab_plans p WHERE p.id = o.plan_id AND o.status NOT IN ('done', 'rejected');
    END IF;
END $$;
-- Warnhinweise je Anlage (Schnellübersicht, Leitstand)
CREATE INDEX IF NOT EXISTS idx_lab_orders_nok ON lab_orders (infrastructure_id) WHERE status = 'done' AND result = 'nok' AND on_nok_warn;

-- Werte aus einer Verbindung: Quelle „conn“ und Zeitpunkt des Werts.
ALTER TABLE lab_values ADD COLUMN IF NOT EXISTS source_at TIMESTAMPTZ;
ALTER TABLE lab_values DROP CONSTRAINT IF EXISTS lab_values_source_check;
ALTER TABLE lab_values ADD CONSTRAINT lab_values_source_check CHECK (source IN ('manual', 'csv', 'excel', 'calc', 'conn'));

-- Welche Anlässe (Rüstzeit, Wartung, Störung, Stillstand) ein Plan schon verarbeitet hat.
-- source_id bewusst ohne Fremdschlüssel: Der Vermerk bleibt, auch wenn der Vorgang gelöscht wird.
CREATE TABLE IF NOT EXISTS lab_trigger_runs (
    plan_id     UUID NOT NULL REFERENCES lab_plans(id) ON DELETE CASCADE,
    source_kind VARCHAR(10) NOT NULL CHECK (source_kind IN ('setup', 'maint', 'fault', 'start')),
    source_id   UUID NOT NULL,
    finished_at TIMESTAMPTZ NOT NULL,
    order_id    UUID REFERENCES lab_orders(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (plan_id, source_kind, source_id, finished_at)
);

-- Fälligkeit nur an Arbeitstagen (internal/core/duedate)
DROP TRIGGER IF EXISTS trg_pdh_due_lab_orders ON lab_orders;
CREATE TRIGGER trg_pdh_due_lab_orders AFTER INSERT OR UPDATE OF due_on, status ON lab_orders
    FOR EACH ROW EXECUTE FUNCTION pdh_due_dirty_kinds('id', 'lab_order');

SELECT pdh_master_follow_install();
