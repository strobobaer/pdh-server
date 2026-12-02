-- Kommentare aus dem Fremdsystem: Stichtag für stille Kommentare (0.82.101,
-- Schlusskorrektur). Vor 0.82.101 kam kein Kommentar herein; der erste Lauf nach
-- dem Update bringt deshalb die ganze Geschichte. Kommentare vor diesem Stichtag
-- (bzw. vor dem Stichtag des Profils, notify_from – der spätere gilt) kommen
-- still herein, ohne Benachrichtigung. Gesetzt für schon scharf geschaltete
-- Profile auf den Zeitpunkt des Updates; Profile ohne notify_from behalten die
-- bisherige Regel (Tagesbeginn), Scharfschalten setzt comments_from nicht.
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS comments_from timestamptz;
UPDATE sync_profiles SET comments_from = now() WHERE notify_from IS NOT NULL AND comments_from IS NULL;

-- Rücklaufschutz: gesendete Kommentare je Verknüpfung (SentCommentTexts).
CREATE INDEX IF NOT EXISTS idx_sync_outbox_comment_sent ON sync_outbox (link_id)
    WHERE kind = 'comment' AND sending_at IS NOT NULL;
