-- Dokumenten-Designer D1a: Dokumente mit Nummer (FB-0001), Revisionen (Entwurf, In Prüfung,
-- Freigegeben, Ersetzt) mit Fingerabdruck, Verwendungsvermerke. Freigegebene Revisionen sind
-- unveränderlich (Auslöser). Protokolle merken sich Dokument, Revision und Prüfsumme des PDF.
-- Wiederholbar (IF NOT EXISTS, CREATE OR REPLACE).

CREATE TABLE IF NOT EXISTS documents (
    id                  uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind                text        NOT NULL CHECK (kind <> ''),
    name                text        NOT NULL CHECK (name <> ''),
    doc_number          text        NOT NULL UNIQUE,
    scope               text        NOT NULL CHECK (scope IN ('builtin', 'company', 'department', 'personal')),
    department_id       uuid        REFERENCES departments(id) ON DELETE RESTRICT,
    owner_id            uuid        REFERENCES users(id) ON DELETE SET NULL,
    base_document_id    uuid        REFERENCES documents(id) ON DELETE RESTRICT,
    binding             boolean     NOT NULL DEFAULT false,
    allow_override      boolean     NOT NULL DEFAULT false,
    is_default          boolean     NOT NULL DEFAULT false,
    current_revision_id uuid,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK (scope <> 'department' OR department_id IS NOT NULL),
    CHECK (scope <> 'personal' OR owner_id IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS documents_name ON documents
    (kind, scope, COALESCE(department_id, '00000000-0000-0000-0000-000000000000'::uuid),
     COALESCE(owner_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS documents_company_default ON documents (kind) WHERE scope = 'company' AND is_default;

CREATE TABLE IF NOT EXISTS document_revisions (
    id                uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    document_id       uuid        NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    rev               int         NOT NULL CHECK (rev >= 1),
    state             text        NOT NULL CHECK (state IN ('draft', 'review', 'released', 'superseded')),
    definition        jsonb       NOT NULL,
    overlay           jsonb,
    fingerprint       text        CHECK (fingerprint IS NULL OR fingerprint ~ '^[0-9a-f]{64}$'),
    change_note       text        NOT NULL DEFAULT '',
    return_note       text,
    created_by        uuid,
    created_name      text        NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    edited_by         uuid,
    edited_name       text,
    edited_at         timestamptz,
    submitted_by      uuid,
    submitted_name    text,
    submitted_at      timestamptz,
    reviewed_by       uuid,
    reviewed_name     text,
    reviewed_at       timestamptz,
    released_by       uuid,
    released_name     text,
    released_at       timestamptz,
    self_released     boolean     NOT NULL DEFAULT false,
    valid_from        date,
    superseded_at     timestamptz,
    superseded_by_rev int,
    UNIQUE (document_id, rev),
    CHECK (rev = 1 OR change_note <> ''),
    CHECK (state IN ('draft', 'review') OR (fingerprint IS NOT NULL AND released_at IS NOT NULL AND released_name IS NOT NULL)),
    CHECK (state <> 'review' OR fingerprint IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS document_revisions_one_released ON document_revisions (document_id) WHERE state = 'released';
CREATE UNIQUE INDEX IF NOT EXISTS document_revisions_one_open ON document_revisions (document_id) WHERE state IN ('draft', 'review');

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'documents_current_revision_fk') THEN
        ALTER TABLE documents ADD CONSTRAINT documents_current_revision_fk
            FOREIGN KEY (current_revision_id) REFERENCES document_revisions(id) DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS document_uses (
    id          uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    document_id uuid        NOT NULL REFERENCES documents(id) ON DELETE RESTRICT,
    revision    int         NOT NULL,
    output      text        NOT NULL CHECK (output IN ('pdf', 'zpl', 'dymo', 'screen', 'mail', 'print')),
    by_user     uuid,
    by_name     text        NOT NULL DEFAULT '',
    at          timestamptz NOT NULL DEFAULT now(),
    count       int         NOT NULL DEFAULT 1 CHECK (count > 0),
    ref_type    text,
    ref_id      uuid
);
CREATE INDEX IF NOT EXISTS document_uses_doc ON document_uses (document_id, at DESC);

CREATE TABLE IF NOT EXISTS doc_numbers (
    series text PRIMARY KEY,
    last   int  NOT NULL
);

ALTER TABLE protocols ADD COLUMN IF NOT EXISTS document_id       uuid REFERENCES documents(id) ON DELETE RESTRICT;
ALTER TABLE protocols ADD COLUMN IF NOT EXISTS document_revision int;
ALTER TABLE protocols ADD COLUMN IF NOT EXISTS pdf_sha256        text;

-- Nachtrag der Prüfsumme (der bisherige Auslöser kennt die Spalte noch nicht und lässt das zu).
UPDATE protocols SET pdf_sha256 = encode(sha256(pdf), 'hex') WHERE pdf IS NOT NULL AND pdf_sha256 IS NULL;

CREATE OR REPLACE FUNCTION pdh_protocol_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.state = 'draft' THEN
        IF TG_OP = 'DELETE' THEN
            RETURN OLD;
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'Freigegebene Protokolle können nicht gelöscht werden.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.state = 'draft'
       OR (NEW.kind, NEW.number, NEW.version, NEW.title, NEW.data, NEW.template, NEW.pdf, NEW.pdf_name,
           NEW.released_at, NEW.released_name, NEW.self_released, NEW.partial, NEW.period_from, NEW.period_to,
           NEW.document_id, NEW.document_revision)
          IS DISTINCT FROM
          (OLD.kind, OLD.number, OLD.version, OLD.title, OLD.data, OLD.template, OLD.pdf, OLD.pdf_name,
           OLD.released_at, OLD.released_name, OLD.self_released, OLD.partial, OLD.period_from, OLD.period_to,
           OLD.document_id, OLD.document_revision)
       OR (NEW.pdf_sha256 IS DISTINCT FROM OLD.pdf_sha256
           AND NOT (OLD.pdf_sha256 IS NULL AND NEW.pdf_sha256 = encode(sha256(NEW.pdf), 'hex'))) THEN
        RAISE EXCEPTION 'Ein freigegebenes Protokoll ist unveränderlich.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

-- Revisionen: Entwürfe frei, freigegebene nur noch „ersetzt“ werden, ersetzte gar nicht mehr.
CREATE OR REPLACE FUNCTION pdh_document_revision_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.state <> 'draft' THEN
            RAISE EXCEPTION 'Eine Revision, die geprüft oder freigegeben wurde, kann nicht gelöscht werden.' USING ERRCODE = 'P0001';
        END IF;
        RETURN OLD;
    END IF;
    IF OLD.state = 'superseded' THEN
        RAISE EXCEPTION 'Eine ersetzte Revision ist unveränderlich.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.document_id <> OLD.document_id OR NEW.rev <> OLD.rev THEN
        RAISE EXCEPTION 'Dokument und Revisionsnummer lassen sich nicht ändern.' USING ERRCODE = 'P0001';
    END IF;
    IF OLD.state = 'released' THEN
        IF NEW.state <> 'superseded' OR NEW.superseded_at IS NULL OR NEW.superseded_by_rev IS NULL
           OR (to_jsonb(NEW) - 'state' - 'superseded_at' - 'superseded_by_rev')
              IS DISTINCT FROM (to_jsonb(OLD) - 'state' - 'superseded_at' - 'superseded_by_rev') THEN
            RAISE EXCEPTION 'Eine freigegebene Revision ist unveränderlich.' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    IF OLD.state = 'review' THEN
        IF NEW.state = 'superseded' THEN
            RAISE EXCEPTION 'Eine Revision in Prüfung kann nicht ersetzt werden.' USING ERRCODE = 'P0001';
        END IF;
        IF NEW.state = 'draft' THEN
            IF coalesce(NEW.return_note, '') = '' THEN
                RAISE EXCEPTION 'Beim Zurückgeben ist ein Grund nötig.' USING ERRCODE = 'P0001';
            END IF;
            RETURN NEW;
        END IF;
        IF NEW.definition IS DISTINCT FROM OLD.definition OR NEW.fingerprint IS DISTINCT FROM OLD.fingerprint THEN
            RAISE EXCEPTION 'Eine Revision in Prüfung kann nicht mehr geändert werden.' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    -- Entwurf
    IF NEW.state NOT IN ('draft', 'review') THEN
        RAISE EXCEPTION 'Ein Entwurf wird erst geprüft und dann freigegeben.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS document_revisions_frozen ON document_revisions;
CREATE TRIGGER document_revisions_frozen BEFORE UPDATE OR DELETE ON document_revisions
    FOR EACH ROW EXECUTE FUNCTION pdh_document_revision_frozen();

CREATE OR REPLACE FUNCTION pdh_document_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF EXISTS (SELECT 1 FROM document_revisions WHERE document_id = OLD.id AND state <> 'draft') THEN
            RAISE EXCEPTION 'Ein Dokument mit geprüften oder freigegebenen Revisionen kann nicht gelöscht werden.' USING ERRCODE = 'P0001';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.kind <> OLD.kind OR NEW.doc_number <> OLD.doc_number THEN
        RAISE EXCEPTION 'Art und Nummer eines Dokuments lassen sich nicht ändern.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS documents_frozen ON documents;
CREATE TRIGGER documents_frozen BEFORE UPDATE OR DELETE ON documents
    FOR EACH ROW EXECUTE FUNCTION pdh_document_frozen();

CREATE OR REPLACE FUNCTION pdh_document_uses_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'Verwendungsvermerke sind unveränderlich.' USING ERRCODE = 'P0001';
END $$;

DROP TRIGGER IF EXISTS document_uses_append_only ON document_uses;
CREATE TRIGGER document_uses_append_only BEFORE UPDATE OR DELETE ON document_uses
    FOR EACH ROW EXECUTE FUNCTION pdh_document_uses_append_only();
