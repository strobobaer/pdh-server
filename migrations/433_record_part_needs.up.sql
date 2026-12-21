-- 433_record_part_needs.up.sql
-- Stücklisten im Vorgang (0.82.313, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md).
--
-- 1. record_part_needs: Bedarf am Vorgang (Störung, Ticket, Aufgabe, Wartungsauftrag). Hier landen Positionen einer
--    übernommenen Stückliste, die nicht (oder nicht ganz) reserviert werden konnten: Freitext-Teile („nicht im Lager“) und
--    fehlende Mengen. Ein Bedarf bucht nichts; ein Bedarf mit angelegtem Teil lässt sich später reservieren.
--    Nummer und Name stehen immer mit da; wird das Teil oder die Stückliste gelöscht (ON DELETE SET NULL), bleibt der
--    Bedarf als Freitext stehen.
-- 2. part_bom_uses: Verlauf „welche Stückliste wurde wann mit welchem Faktor übernommen“ (Hinweis bei erneutem Übernehmen).
-- 3. Beim Löschen des Vorgangs (Art/Referenz sind Text, kein Fremdschlüssel) werden Bedarf und Verlauf mit entfernt.
-- Nur hinzufügend; ältere Server ignorieren die Tabellen.

CREATE TABLE IF NOT EXISTS record_part_needs (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind        TEXT NOT NULL CHECK (kind IN ('fault', 'ticket', 'task', 'maintenance_task')),
    ref_id      UUID NOT NULL,
    bom_id      UUID REFERENCES part_boms(id) ON DELETE SET NULL,
    part_id     UUID REFERENCES spare_parts(id) ON DELETE SET NULL,
    free_number VARCHAR(100) NOT NULL DEFAULT '',
    free_name   VARCHAR(255) NOT NULL CHECK (btrim(free_name) <> ''),
    unit        VARCHAR(20) NOT NULL DEFAULT '',
    qty         NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS record_part_needs_ref_idx ON record_part_needs (kind, ref_id);
CREATE INDEX IF NOT EXISTS record_part_needs_part_idx ON record_part_needs (part_id) WHERE part_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS record_part_needs_bom_idx ON record_part_needs (bom_id) WHERE bom_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS record_part_needs_uq ON record_part_needs (
    kind, ref_id,
    (COALESCE(bom_id, '00000000-0000-0000-0000-000000000000'::uuid)),
    (COALESCE(part_id, '00000000-0000-0000-0000-000000000000'::uuid)),
    (lower(free_number)), (lower(free_name)));

CREATE TABLE IF NOT EXISTS part_bom_uses (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    bom_id     UUID REFERENCES part_boms(id) ON DELETE SET NULL,
    bom_name   VARCHAR(200) NOT NULL DEFAULT '',
    kind       TEXT NOT NULL CHECK (kind IN ('fault', 'ticket', 'task', 'maintenance_task')),
    ref_id     UUID NOT NULL,
    factor     NUMERIC(12,3) NOT NULL DEFAULT 1 CHECK (factor > 0),
    reserved   BOOLEAN NOT NULL DEFAULT false,
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS part_bom_uses_ref_idx ON part_bom_uses (kind, ref_id, created_at DESC);
CREATE INDEX IF NOT EXISTS part_bom_uses_bom_idx ON part_bom_uses (bom_id, kind, ref_id) WHERE bom_id IS NOT NULL;

CREATE OR REPLACE FUNCTION pdh_record_needs_cleanup() RETURNS trigger AS $$
BEGIN
    DELETE FROM record_part_needs WHERE kind = TG_ARGV[0] AND ref_id = OLD.id;
    DELETE FROM part_bom_uses WHERE kind = TG_ARGV[0] AND ref_id = OLD.id;
    RETURN OLD;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS faults_needs_cleanup ON faults;
CREATE TRIGGER faults_needs_cleanup AFTER DELETE ON faults
    FOR EACH ROW EXECUTE FUNCTION pdh_record_needs_cleanup('fault');
DROP TRIGGER IF EXISTS tickets_needs_cleanup ON tickets;
CREATE TRIGGER tickets_needs_cleanup AFTER DELETE ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_record_needs_cleanup('ticket');
DROP TRIGGER IF EXISTS tasks_needs_cleanup ON tasks;
CREATE TRIGGER tasks_needs_cleanup AFTER DELETE ON tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_record_needs_cleanup('task');
DROP TRIGGER IF EXISTS maintenance_tasks_needs_cleanup ON maintenance_tasks;
CREATE TRIGGER maintenance_tasks_needs_cleanup AFTER DELETE ON maintenance_tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_record_needs_cleanup('maintenance_task');
