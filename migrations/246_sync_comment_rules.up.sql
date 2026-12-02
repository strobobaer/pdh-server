-- Kommentare aus dem Fremdsystem als Kommentar, Maßnahme oder Ursache (0.82.101,
-- Entwurf Abschnitt 7, Festlegung 11). Kein neues Recht (einrichten: sync.edit).
--
-- sync_profiles.comment_rules: Regel-Liste auf Spalten der Kommentartabelle, je
-- Regel ein Ziel (comment | action | cause); passt keine, gilt „Kommentar“.
--
-- sync_comment_imports merkt sich je übernommenem Kommentar zusätzlich, wohin er
-- ging (target), einen Prüfwert seines Inhalts (text_hash: geänderter Text wird
-- erkannt), Text, Verfasser und Zeit (body, author, commented_at). Aus den Zeilen
-- mit target = 'cause' setzt der Abgleich das Feld „Ursache“ zusammen; bei
-- Ursachen bleibt comment_id leer (sie haben keinen eigenen Eintrag).
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS comment_rules jsonb;
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS target text NOT NULL DEFAULT 'comment'
  CHECK (target IN ('comment','action','cause'));
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS text_hash text NOT NULL DEFAULT '';
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS body text NOT NULL DEFAULT '';
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS author text NOT NULL DEFAULT '';
ALTER TABLE sync_comment_imports ADD COLUMN IF NOT EXISTS commented_at timestamptz;

CREATE INDEX IF NOT EXISTS idx_sync_comment_imports_cause ON sync_comment_imports (link_id) WHERE target = 'cause';

-- Ticket-Kommentare stellt der Auslöser in die Benachrichtigungen
-- (record_change_queue). Beim rückwirkenden Anwenden (pdh.sync_silent = '1') soll
-- dort nichts entstehen – wie bei pdh_queue_record_created/_update seit 158.
-- Rumpf sonst wörtlich aus 072_backup_cleanup_notify_categories.up.sql.
CREATE OR REPLACE FUNCTION pdh_queue_ticket_comment() RETURNS trigger AS $$
BEGIN
    IF current_setting('pdh.sync_silent', true) = '1' THEN
        RETURN NULL;
    END IF;
    INSERT INTO record_change_queue (module, record_id, kind, note)
    VALUES ('ticket', NEW.ticket_id, 'comment', left(NEW.text, 200));
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
