-- 230_sync_comment_imports.up.sql
-- Abgleich: Kommentare aus dem Fremdsystem einlesen (Entwurf 3.7).
--
-- Jeder Kommentar kommt genau einmal herein. Der Schlüssel kommt aus dem
-- Fremdsystem (Primärschlüssel der Kommentartabelle, sonst Prüfwert aus Text,
-- Verfasser und Zeit). Je Verknüpfung und Schlüssel gibt es höchstens eine
-- Zeile; sie wird VOR dem Eintrag ins PDH gesetzt und nach dem Eintrag um die
-- Kennung des PDH-Kommentars ergänzt. Schlägt der Eintrag fehl, wird die Zeile
-- wieder entfernt – dann holt der nächste Lauf den Kommentar nach.
--
-- Nur hinzufügend. Kein neues Recht.

CREATE TABLE IF NOT EXISTS sync_comment_imports (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id  UUID NOT NULL REFERENCES sync_profiles(id) ON DELETE CASCADE,
    link_id     UUID NOT NULL REFERENCES sync_links(id) ON DELETE CASCADE,
    -- comment_key ist der Schlüssel des Kommentars im Fremdsystem.
    comment_key TEXT NOT NULL,
    -- comment_id ist der eingetragene PDH-Kommentar (leer, solange der Eintrag läuft).
    comment_id  UUID,
    imported_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (link_id, comment_key)
);

CREATE INDEX IF NOT EXISTS idx_sync_comment_imports_profile ON sync_comment_imports (profile_id);
