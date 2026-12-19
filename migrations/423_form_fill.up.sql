-- Ausfüllformulare D9b: ausgefüllte Formulare (Instanzen) mit Antworten, Fotos und Unterschriften.
-- Eine Instanz ist an eine feste Revision des Dokuments gebunden (Fingerabdruck und Schnappschuss der wirksamen
-- Definition). Entwurf -> abgegeben (unveränderlich) -> storniert (nur mit Grund). Wiederholbar.

CREATE TABLE IF NOT EXISTS form_instances (
    id                uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    document_id       uuid        NOT NULL REFERENCES documents(id) ON DELETE RESTRICT,
    revision          int         NOT NULL CHECK (revision >= 1),
    doc_fingerprint   text        NOT NULL CHECK (doc_fingerprint ~ '^[0-9a-f]{64}$'),
    definition        jsonb       NOT NULL,
    state             text        NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'submitted', 'void')),
    version           int         NOT NULL DEFAULT 1,
    created_by        uuid        NOT NULL,
    created_name      text        NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    department_id     uuid        REFERENCES departments(id) ON DELETE RESTRICT,
    ref_kind          text        CHECK (ref_kind IS NULL OR ref_kind IN ('asset', 'gauge', 'person', 'storage', 'record')),
    ref_art           text,
    ref_id            uuid,
    ref_label         text        NOT NULL DEFAULT '',
    answers_fp        text        CHECK (answers_fp IS NULL OR answers_fp ~ '^[0-9a-f]{64}$'),
    submitted_at      timestamptz,
    submitted_by      uuid,
    submitted_name    text,
    pdf_attachment_id uuid,
    pdf_sha256        text,
    pdf_data          bytea,
    void_reason       text,
    void_by           uuid,
    void_name         text,
    void_at           timestamptz,
    CHECK (ref_kind IS NULL OR ref_id IS NOT NULL),
    CHECK (state = 'draft' OR (answers_fp IS NOT NULL AND submitted_at IS NOT NULL AND submitted_by IS NOT NULL)),
    CHECK (state <> 'void' OR (void_reason IS NOT NULL AND void_reason <> '' AND void_by IS NOT NULL AND void_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS form_instances_owner ON form_instances (created_by, state, updated_at DESC);
CREATE INDEX IF NOT EXISTS form_instances_state ON form_instances (state, submitted_at DESC);
CREATE INDEX IF NOT EXISTS form_instances_ref ON form_instances (ref_kind, ref_id);
CREATE INDEX IF NOT EXISTS form_instances_doc ON form_instances (document_id, revision);

CREATE TABLE IF NOT EXISTS form_answers (
    instance_id uuid        NOT NULL REFERENCES form_instances(id) ON DELETE CASCADE,
    key         text        NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{0,39}$'),
    value       jsonb       NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (instance_id, key)
);

CREATE TABLE IF NOT EXISTS form_attachments (
    id           uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    instance_id  uuid        NOT NULL REFERENCES form_instances(id) ON DELETE CASCADE,
    key          text        NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{0,39}$'),
    kind         text        NOT NULL CHECK (kind IN ('photo', 'sign')),
    filename     text        NOT NULL DEFAULT '',
    content_type text        NOT NULL CHECK (content_type IN ('image/jpeg', 'image/png')),
    size_bytes   int         NOT NULL CHECK (size_bytes > 0),
    sha256       text        NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    data         bytea       NOT NULL,
    position     int         NOT NULL DEFAULT 0,
    created_by   uuid,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS form_attachments_instance ON form_attachments (instance_id, key, position);

-- Die Unterschrift gehört nur zu dieser Abgabe: Person, Name und Zeit setzt der Server, das Bild liegt als Anhang.
CREATE TABLE IF NOT EXISTS form_signatures (
    id              uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    instance_id     uuid        NOT NULL REFERENCES form_instances(id) ON DELETE CASCADE,
    key             text        NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{0,39}$'),
    signer_user_id  uuid        NOT NULL,
    signer_name     text        NOT NULL CHECK (signer_name <> ''),
    signed_at       timestamptz NOT NULL DEFAULT now(),
    image_sha256    text        NOT NULL CHECK (image_sha256 ~ '^[0-9a-f]{64}$'),
    attachment_id   uuid        NOT NULL REFERENCES form_attachments(id) ON DELETE CASCADE,
    UNIQUE (instance_id, key)
);

-- Die Instanz: Bindung an Dokument, Revision, Schnappschuss und Ersteller ändert sich nie. Eine abgegebene Instanz
-- bleibt unverändert; erlaubt ist nur das Stornieren (mit Grund, Person und Zeit) und das einmalige Nachtragen der
-- PDF-Kopie. Storniertes bleibt, wie es ist. Gelöscht wird nur ein Entwurf.
CREATE OR REPLACE FUNCTION pdh_form_instance_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.state <> 'draft' THEN
            RAISE EXCEPTION 'Ein abgegebenes oder storniertes Formular wird nie gelöscht.' USING ERRCODE = 'P0001';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id <> OLD.id OR NEW.document_id <> OLD.document_id OR NEW.revision <> OLD.revision
       OR NEW.doc_fingerprint <> OLD.doc_fingerprint OR NEW.definition::text <> OLD.definition::text
       OR NEW.created_by <> OLD.created_by OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'Die Bindung eines Formulars an seine Fassung lässt sich nicht ändern.' USING ERRCODE = 'P0001';
    END IF;
    IF OLD.state = 'void' THEN
        RAISE EXCEPTION 'Ein storniertes Formular lässt sich nicht mehr ändern.' USING ERRCODE = 'P0001';
    END IF;
    IF OLD.state = 'submitted' THEN
        IF NEW.state = 'void' THEN
            IF NEW.void_reason IS NULL OR btrim(NEW.void_reason) = '' OR NEW.void_by IS NULL OR NEW.void_at IS NULL THEN
                RAISE EXCEPTION 'Zum Stornieren gehören Grund, Person und Zeit.' USING ERRCODE = 'P0001';
            END IF;
            IF NEW.answers_fp IS DISTINCT FROM OLD.answers_fp OR NEW.submitted_at IS DISTINCT FROM OLD.submitted_at
               OR NEW.submitted_by IS DISTINCT FROM OLD.submitted_by OR NEW.ref_id IS DISTINCT FROM OLD.ref_id
               OR NEW.department_id IS DISTINCT FROM OLD.department_id OR NEW.pdf_sha256 IS DISTINCT FROM OLD.pdf_sha256
               OR NEW.pdf_attachment_id IS DISTINCT FROM OLD.pdf_attachment_id THEN
                RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern.' USING ERRCODE = 'P0001';
            END IF;
            RETURN NEW;
        END IF;
        IF NEW.state = 'submitted' AND OLD.pdf_attachment_id IS NULL AND NEW.pdf_attachment_id IS NOT NULL
           AND NEW.answers_fp IS NOT DISTINCT FROM OLD.answers_fp AND NEW.submitted_at IS NOT DISTINCT FROM OLD.submitted_at
           AND NEW.submitted_by IS NOT DISTINCT FROM OLD.submitted_by AND NEW.ref_id IS NOT DISTINCT FROM OLD.ref_id
           AND NEW.department_id IS NOT DISTINCT FROM OLD.department_id AND NEW.pdf_sha256 IS NOT DISTINCT FROM OLD.pdf_sha256
           AND NEW.void_reason IS NULL THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern. Berichtigen geht nur durch Stornieren und neu Ausfüllen.' USING ERRCODE = 'P0001';
    END IF;
    -- Entwurf: normal bearbeiten oder abgeben (mit Fingerabdruck)
    IF NEW.state = 'void' THEN
        RAISE EXCEPTION 'Ein Entwurf wird verworfen, nicht storniert.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS form_instances_guard ON form_instances;
CREATE TRIGGER form_instances_guard BEFORE UPDATE OR DELETE ON form_instances
    FOR EACH ROW EXECUTE FUNCTION pdh_form_instance_guard();

-- Antworten, Fotos und Unterschriften ändern sich nur, solange die Instanz ein Entwurf ist (wird die Instanz gerade
-- gelöscht, fehlt sie schon: das Aufräumen läuft durch).
CREATE OR REPLACE FUNCTION pdh_form_child_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    iid uuid;
    st  text;
BEGIN
    IF TG_OP = 'DELETE' THEN iid := OLD.instance_id; ELSE iid := NEW.instance_id; END IF;
    SELECT state INTO st FROM form_instances WHERE id = iid;
    IF st IS NOT NULL AND st <> 'draft' THEN
        RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern.' USING ERRCODE = 'P0001';
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS form_answers_guard ON form_answers;
CREATE TRIGGER form_answers_guard BEFORE INSERT OR UPDATE OR DELETE ON form_answers
    FOR EACH ROW EXECUTE FUNCTION pdh_form_child_guard();
DROP TRIGGER IF EXISTS form_attachments_guard ON form_attachments;
CREATE TRIGGER form_attachments_guard BEFORE INSERT OR UPDATE OR DELETE ON form_attachments
    FOR EACH ROW EXECUTE FUNCTION pdh_form_child_guard();
DROP TRIGGER IF EXISTS form_signatures_guard ON form_signatures;
CREATE TRIGGER form_signatures_guard BEFORE INSERT OR UPDATE OR DELETE ON form_signatures
    FOR EACH ROW EXECUTE FUNCTION pdh_form_child_guard();
