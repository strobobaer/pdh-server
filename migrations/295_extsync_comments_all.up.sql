-- 295_extsync_comments_all.up.sql (0.82.174)
--
-- Kommentare aus dem Fremdsystem kommen jetzt bei jedem Lauf zu ALLEN verknüpften
-- Vorgängen herein, auch wenn die Meldung unverändert ist. Der erste Lauf holt
-- dabei die bisher fehlenden älteren Kommentare nach – still: Schon einmal
-- scharfe Profile bekommen als Stichtag der Kommentare den Zeitpunkt des Updates
-- (wie Migration 247).
UPDATE sync_profiles SET comments_from = now() WHERE notify_from IS NOT NULL;

-- Schon übernommene Kommentare und Maßnahmen als „aus dem Fremdsystem“ kennzeichnen
-- (Spalte origin seit Migration 272).
UPDATE ticket_comments SET origin = 'sync' WHERE origin IS NULL AND id IN
    (SELECT comment_id FROM sync_comment_imports WHERE comment_id IS NOT NULL AND target = 'comment');
UPDATE fault_comments SET origin = 'sync' WHERE origin IS NULL AND id IN
    (SELECT comment_id FROM sync_comment_imports WHERE comment_id IS NOT NULL AND target = 'comment');
UPDATE ticket_actions SET origin = 'sync' WHERE origin IS NULL AND id IN
    (SELECT comment_id FROM sync_comment_imports WHERE comment_id IS NOT NULL AND target = 'action');
UPDATE fault_actions SET origin = 'sync' WHERE origin IS NULL AND id IN
    (SELECT comment_id FROM sync_comment_imports WHERE comment_id IS NOT NULL AND target = 'action');
