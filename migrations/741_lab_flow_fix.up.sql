-- 741_lab_flow_fix.up.sql
-- Labor Teil 2, Nachtrag aus der Prüfung (0.82.537): Nachrichten gehen bei einem Abbruch nicht verloren, derselbe
-- Messwert einer Verbindung zählt nicht still zweimal, eine reine Zeitkorrektur löst nicht noch einmal aus, und eine
-- erledigte Warnung lebt durch Löschen nicht wieder auf. Nur hinzufügend, beliebig oft ausführbar.

-- Nachrichten, die noch hinausgehen: in der Transaktion des Schritts vermerkt, danach verschickt und gelöscht.
-- started_at: ein Versand hat begonnen; bricht er ab, macht der Lauf bei den übrigen Empfängern weiter.
CREATE TABLE IF NOT EXISTS lab_notices (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    order_id   UUID NOT NULL REFERENCES lab_orders(id) ON DELETE CASCADE,
    kind       VARCHAR(10) NOT NULL CHECK (kind IN ('applied', 'accepted', 'declined', 'ask', 'delivered', 'nok')),
    actor_id   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_lab_notices_order ON lab_notices (order_id);
-- Wer sie schon bekommen hat (vor dem Senden eingetragen: höchstens einmal je Person).
CREATE TABLE IF NOT EXISTS lab_notice_sent (
    notice_id UUID NOT NULL REFERENCES lab_notices(id) ON DELETE CASCADE,
    user_id   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (notice_id, user_id)
);

-- Übernommene Messwerte je Gerätewert (Verbindung und Quelle, nicht Zuordnung).
CREATE TABLE IF NOT EXISTS lab_source_takes (
    id            UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    connection_id UUID NOT NULL REFERENCES import_export_connections(id) ON DELETE CASCADE,
    source_ref    TEXT NOT NULL,
    value         TEXT NOT NULL,
    source_at     TIMESTAMPTZ NOT NULL,
    order_id      UUID REFERENCES lab_orders(id) ON DELETE SET NULL,
    feature_id    UUID REFERENCES lab_order_features(id) ON DELETE SET NULL,
    piece         INTEGER NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_lab_source_takes_value ON lab_source_takes (connection_id, md5(source_ref), value);
CREATE INDEX IF NOT EXISTS idx_lab_source_takes_order ON lab_source_takes (order_id);
CREATE INDEX IF NOT EXISTS idx_lab_source_takes_feature ON lab_source_takes (feature_id);

-- Erledigt bleibt erledigt: gesetzt, wenn der Auftrag gelöscht wird, der die Warnung beendet hat.
ALTER TABLE lab_orders ADD COLUMN IF NOT EXISTS warn_settled BOOLEAN NOT NULL DEFAULT false;

-- Anlässe: Ein Vorgang löst je Ende einmal aus. Nur ein Wiederöffnen gibt ihn für das nächste Ende frei.
ALTER TABLE lab_trigger_runs ADD COLUMN IF NOT EXISTS reopened_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_lab_trigger_runs_source ON lab_trigger_runs (source_id);
CREATE OR REPLACE FUNCTION pdh_lab_trigger_reopened() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE lab_trigger_runs SET reopened_at = NOW()
     WHERE source_id = NEW.id AND source_kind = TG_ARGV[0] AND reopened_at IS NULL;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS trg_pdh_lab_reopened ON setup_times;
CREATE TRIGGER trg_pdh_lab_reopened AFTER UPDATE ON setup_times FOR EACH ROW
    WHEN (OLD.ended_at IS NOT NULL AND NEW.ended_at IS NULL) EXECUTE FUNCTION pdh_lab_trigger_reopened('setup');
DROP TRIGGER IF EXISTS trg_pdh_lab_reopened ON downtimes;
CREATE TRIGGER trg_pdh_lab_reopened AFTER UPDATE ON downtimes FOR EACH ROW
    WHEN (OLD.ended_at IS NOT NULL AND NEW.ended_at IS NULL) EXECUTE FUNCTION pdh_lab_trigger_reopened('start');
DROP TRIGGER IF EXISTS trg_pdh_lab_reopened ON maintenance_tasks;
CREATE TRIGGER trg_pdh_lab_reopened AFTER UPDATE ON maintenance_tasks FOR EACH ROW
    WHEN (OLD.status::text = 'done' AND NEW.status::text <> 'done') EXECUTE FUNCTION pdh_lab_trigger_reopened('maint');
DROP TRIGGER IF EXISTS trg_pdh_lab_reopened ON faults;
CREATE TRIGGER trg_pdh_lab_reopened AFTER UPDATE ON faults FOR EACH ROW
    WHEN (OLD.status::text IN ('resolved', 'closed') AND NEW.status::text NOT IN ('resolved', 'closed')) EXECUTE FUNCTION pdh_lab_trigger_reopened('fault');

SELECT pdh_master_follow_install();
