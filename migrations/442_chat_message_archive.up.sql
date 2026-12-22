-- 442_chat_message_archive.up.sql
--
-- Chat: Nachrichten je Person archivieren und nur aus dem Archiv endgueltig loeschen.
-- Eine Nachricht gehoert allen Mitgliedern der Unterhaltung; archiviert (ausgeblendet)
-- wird sie deshalb nur in der Sicht einer Person: Eine Zeile je Person und Nachricht.
--   archived_at gesetzt, purged_at leer  = im Archiv der Person, wiederherstellbar
--   purged_at gesetzt                    = fuer die Person endgueltig geloescht
-- Die Nachricht selbst (und ihre Dateien) wird erst entfernt, wenn alle aktuellen
-- Mitglieder sie endgueltig geloescht haben. Beitraege anderer werden nie fuer andere geloescht.

CREATE TABLE IF NOT EXISTS chat_message_hidden (
    message_id      UUID NOT NULL REFERENCES chat_messages(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    conversation_id UUID NOT NULL REFERENCES chat_conversations(id) ON DELETE CASCADE,
    archived_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    purged_at       TIMESTAMPTZ,
    PRIMARY KEY (message_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_chat_message_hidden_user_conv ON chat_message_hidden(user_id, conversation_id);
CREATE INDEX IF NOT EXISTS idx_chat_message_hidden_conv ON chat_message_hidden(conversation_id, message_id);