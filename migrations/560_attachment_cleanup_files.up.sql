-- 560_attachment_cleanup_files.up.sql
-- Anhänge aufräumen (0.82.488): Dateien, deren Eintrag schon gelöscht ist. Die Zeile entsteht im selben Schritt wie das
-- Löschen des Eintrags und verschwindet erst, wenn die Datei weg ist; so bleibt eine nicht löschbare Datei auffindbar.
-- Wiederholbar.

CREATE TABLE IF NOT EXISTS attachment_cleanup_files (
    attachment_id UUID PRIMARY KEY,
    ref_type      TEXT NOT NULL,
    ref_id        UUID NOT NULL,
    filename      TEXT NOT NULL,
    filepath      TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
