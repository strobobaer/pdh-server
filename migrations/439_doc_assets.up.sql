-- 439_doc_assets.up.sql
-- Bild-Assets der Dokumente (Gemeinsamer Designer, Paket 0, 0.82.333): Bilder, die in Folien, Etiketten, Formularen und
-- Protokollen stehen, liegen mit dem Dokument in der Datenbank (offline am Terminal, mit der Folie geliefert). Besitz
-- hat das Dokument: wer das Dokument sehen darf, sieht das Bild (Auslieferung nur über die geprüfte Route). Löscht
-- man das Dokument, entfallen seine Bilder. Ein Objekt, das entfällt, lässt das Bild bis zum Aufräumen stehen
-- (Revisionen verweisen darauf). Der Server prüft Typ (PNG, JPEG, GIF, WebP) und Größe; die Beschränkung hier ist
-- nur ein zweiter Riegel. Nur hinzufügend und wiederholbar.
CREATE TABLE IF NOT EXISTS doc_assets (
    id          uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    document_id uuid        NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    name        text        NOT NULL DEFAULT '' CHECK (char_length(name) <= 200),
    mime        text        NOT NULL CHECK (mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp')),
    size_bytes  integer     NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 10485760),
    sha256      text        NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    data        bytea       NOT NULL,
    created_by  uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (document_id, sha256)
);
CREATE INDEX IF NOT EXISTS doc_assets_document ON doc_assets(document_id);
