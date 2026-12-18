-- Dokumenten-Designer D3: Firmenvorlagen und Vererbung. Eine Ableitung (Abteilung oder Person) verweist auf eine
-- Firmenvorlage (documents.base_document_id) und speichert nur ihre Abweichungen (document_revisions.overlay).
-- Gesperrte Teile kommen beim Erzeugen aus der aktuellen Basis. Ausnahmen sind befristet und stehen in
-- document_exceptions. Passt eine Ableitung nach einer neuen Basis nicht mehr, ist sie „zu prüfen“ und fällt
-- bis dahin auf die Basis zurück. Wiederholbar (IF NOT EXISTS, CREATE OR REPLACE).

ALTER TABLE documents ADD COLUMN IF NOT EXISTS base_review      boolean NOT NULL DEFAULT false;
ALTER TABLE documents ADD COLUMN IF NOT EXISTS base_review_note text    NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS documents_base ON documents (base_document_id) WHERE base_document_id IS NOT NULL;
-- Je Art gilt eine Standardvorlage je Abteilung und je Person (die Firma hat schon documents_company_default).
CREATE UNIQUE INDEX IF NOT EXISTS documents_department_default ON documents (kind, department_id) WHERE scope = 'department' AND is_default;
CREATE UNIQUE INDEX IF NOT EXISTS documents_personal_default ON documents (kind, owner_id) WHERE scope = 'personal' AND is_default;

CREATE OR REPLACE FUNCTION pdh_document_base_check() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    b_scope text;
    b_kind  text;
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.base_document_id IS DISTINCT FROM NEW.base_document_id THEN
        RAISE EXCEPTION 'Die Basis einer Ableitung lässt sich nicht ändern.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.base_document_id IS NULL THEN
        RETURN NEW;
    END IF;
    IF NEW.scope NOT IN ('department', 'personal') THEN
        RAISE EXCEPTION 'Nur Abteilungs- und persönliche Dokumente können von einer Firmenvorlage abgeleitet sein.' USING ERRCODE = 'P0001';
    END IF;
    SELECT scope, kind INTO b_scope, b_kind FROM documents WHERE id = NEW.base_document_id;
    IF b_scope IS DISTINCT FROM 'company' THEN
        RAISE EXCEPTION 'Die Basis einer Ableitung muss eine Firmenvorlage sein.' USING ERRCODE = 'P0001';
    END IF;
    IF b_kind IS DISTINCT FROM NEW.kind THEN
        RAISE EXCEPTION 'Die Basis einer Ableitung muss dieselbe Dokumentart haben.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS documents_base_check ON documents;
CREATE TRIGGER documents_base_check BEFORE INSERT OR UPDATE ON documents
    FOR EACH ROW EXECUTE FUNCTION pdh_document_base_check();

CREATE TABLE IF NOT EXISTS document_exceptions (
    id             uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    document_id    uuid        NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    tokens         text[]      NOT NULL CHECK (cardinality(tokens) > 0
                       AND tokens <@ ARRAY['format', 'outputs', 'doc_header', 'masters', 'pages', 'objects', 'standalone']::text[]),
    reason         text        NOT NULL CHECK (btrim(reason) <> '' AND length(reason) <= 500),
    state          text        NOT NULL CHECK (state IN ('requested', 'granted', 'denied', 'revoked')),
    requested_days int         NOT NULL DEFAULT 30 CHECK (requested_days BETWEEN 1 AND 365),
    requested_by   uuid        REFERENCES users(id) ON DELETE SET NULL,
    requested_name text        NOT NULL DEFAULT '',
    requested_at   timestamptz NOT NULL DEFAULT now(),
    decided_by     uuid        REFERENCES users(id) ON DELETE SET NULL,
    decided_name   text        NOT NULL DEFAULT '',
    decided_at     timestamptz,
    decision_note  text        NOT NULL DEFAULT '' CHECK (length(decision_note) <= 500),
    valid_until    date,
    CHECK (state <> 'granted' OR valid_until IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS document_exceptions_doc ON document_exceptions (document_id, requested_at DESC);
CREATE INDEX IF NOT EXISTS document_exceptions_open ON document_exceptions (state) WHERE state IN ('requested', 'granted');
