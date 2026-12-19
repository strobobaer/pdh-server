-- Ausfüllformulare D9b, Härtung (0.82.287): Die Auslöser der Migration 423 werden hier ersetzt und verschärft
-- (Migration 423 selbst wird nie angefasst).
--  * Eine Instanz entsteht nur als Entwurf (INSERT); jeder Zustandswechsel darf genau die nötigen Spalten ändern, alle
--    anderen sind per Alt/Neu-Vergleich gesperrt. Die PDF-Kopie lässt sich nur einmal von „leer“ aus setzen, ihre
--    Prüfsumme muss zum Inhalt passen.
--  * Antworten, Fotos und Unterschriften: die Zuordnung zur Instanz ändert sich nie; die Statusprüfung sperrt die
--    Elternzeile (FOR SHARE), sodass sich Abgabe (FOR UPDATE) und Änderung an Kindzeilen gegenseitig abwarten.
--  * Eine Unterschrift zeigt auf einen Anhang derselben Instanz, desselben Feldes und der Art „sign“ mit demselben Bild.
-- Sperrreihenfolge: Alle Wege der Anwendung sperren zuerst die Instanz (SELECT … FOR UPDATE bzw. DELETE der Instanz) und
-- erst danach Kindzeilen. Der Kindauslöser fordert die Instanz mit FOR SHARE an: innerhalb derselben Transaktion
-- ist das ohne Wirkung, von außen wartet er auf eine laufende Abgabe. Direktes SQL an einer Kindzeile (kein unterstützter
-- Weg) kann dagegen, wenn es zeitgleich mit einem Formularvorgang dieselbe Kindzeile erreicht, von PostgreSQL mit einem
-- Deadlock-Abbruch beendet werden – die Daten bleiben dabei geschützt, nur eine der Transaktionen wird zurückgerollt.
-- Wiederholbar (CREATE OR REPLACE, DROP TRIGGER IF EXISTS, ADD COLUMN IF NOT EXISTS).

-- Die Unterschrift ist an den Inhaltsstand (sichtbare Antworten und Fotos) gebunden, den sie bestätigt.
ALTER TABLE form_signatures ADD COLUMN IF NOT EXISTS content_fp text;

CREATE OR REPLACE FUNCTION pdh_form_instance_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    allowed text[];
    n_rest  form_instances;
    o_rest  form_instances;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.state <> 'draft' OR NEW.answers_fp IS NOT NULL OR NEW.submitted_at IS NOT NULL OR NEW.submitted_by IS NOT NULL
           OR NEW.submitted_name IS NOT NULL OR NEW.pdf_attachment_id IS NOT NULL OR NEW.pdf_sha256 IS NOT NULL
           OR NEW.pdf_data IS NOT NULL OR NEW.void_reason IS NOT NULL OR NEW.void_by IS NOT NULL OR NEW.void_name IS NOT NULL
           OR NEW.void_at IS NOT NULL THEN
            RAISE EXCEPTION 'Ein Formular wird immer als Entwurf angelegt.' USING ERRCODE = 'P0001';
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' THEN
        IF OLD.state <> 'draft' THEN
            RAISE EXCEPTION 'Ein abgegebenes oder storniertes Formular wird nie gelöscht.' USING ERRCODE = 'P0001';
        END IF;
        RETURN OLD;
    END IF;

    IF OLD.state = 'void' THEN
        RAISE EXCEPTION 'Ein storniertes Formular lässt sich nicht mehr ändern.' USING ERRCODE = 'P0001';
    END IF;

    IF OLD.state = 'draft' THEN
        IF NEW.state = 'void' THEN
            RAISE EXCEPTION 'Ein Entwurf wird verworfen, nicht storniert.' USING ERRCODE = 'P0001';
        ELSIF NEW.state = 'draft' THEN
            allowed := ARRAY['version', 'updated_at'];
        ELSE
            -- Abgabe: Fingerabdruck, Person, Zeit und PDF-Kopie kommen hinzu
            IF NEW.answers_fp IS NULL OR NEW.submitted_at IS NULL OR NEW.submitted_by IS NULL OR NEW.submitted_name IS NULL
               OR NEW.pdf_data IS NULL OR NEW.pdf_sha256 IS NULL OR encode(sha256(NEW.pdf_data), 'hex') <> NEW.pdf_sha256
               OR NEW.void_reason IS NOT NULL OR NEW.void_by IS NOT NULL OR NEW.void_name IS NOT NULL OR NEW.void_at IS NOT NULL THEN
                RAISE EXCEPTION 'Zur Abgabe gehören Fingerabdruck, Person, Zeit und eine passende PDF-Kopie.' USING ERRCODE = 'P0001';
            END IF;
            allowed := ARRAY['version', 'updated_at', 'state', 'answers_fp', 'submitted_at', 'submitted_by', 'submitted_name',
                             'pdf_attachment_id', 'pdf_sha256', 'pdf_data'];
        END IF;
    ELSIF NEW.state = 'void' THEN
        IF NEW.void_reason IS NULL OR btrim(NEW.void_reason) = '' OR NEW.void_by IS NULL OR NEW.void_at IS NULL THEN
            RAISE EXCEPTION 'Zum Stornieren gehören Grund, Person und Zeit.' USING ERRCODE = 'P0001';
        END IF;
        allowed := ARRAY['version', 'updated_at', 'state', 'void_reason', 'void_by', 'void_name', 'void_at'];
    ELSIF NEW.state = 'submitted' THEN
        -- einmaliges Nachtragen der PDF-Kopie (Datei am Bezug und/oder Inhalt, nur von „leer“ aus, Prüfsumme passend)
        allowed := ARRAY['version', 'updated_at', 'pdf_attachment_id', 'pdf_sha256', 'pdf_data'];
        IF NEW.pdf_attachment_id IS DISTINCT FROM OLD.pdf_attachment_id AND OLD.pdf_attachment_id IS NOT NULL THEN
            RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern.' USING ERRCODE = 'P0001';
        END IF;
        IF NEW.pdf_data IS DISTINCT FROM OLD.pdf_data OR NEW.pdf_sha256 IS DISTINCT FROM OLD.pdf_sha256 THEN
            IF OLD.pdf_data IS NOT NULL OR NEW.pdf_data IS NULL OR NEW.pdf_sha256 IS NULL
               OR encode(sha256(NEW.pdf_data), 'hex') <> NEW.pdf_sha256 THEN
                RAISE EXCEPTION 'Die PDF-Kopie eines abgegebenen Formulars lässt sich nicht ändern.' USING ERRCODE = 'P0001';
            END IF;
        END IF;
    ELSE
        RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern. Berichtigen geht nur durch Stornieren und neu Ausfüllen.' USING ERRCODE = 'P0001';
    END IF;

    -- Die Kopie am Bezug gehört zu genau diesem Formular (Inhaltsbindung): PDF-Anhang am Bezug dieser Instanz (Art passend),
    -- dessen Größe der gespeicherten PDF-Kopie entspricht, mit der Bezeichnung und dem Dateinamen dieses Formulars
    -- (Dokumentnummer), von keinem anderen Formular verwendet (zusätzlich ein eindeutiger Index, soweit er sich anlegen lässt).
    IF NEW.pdf_attachment_id IS NOT NULL AND NEW.pdf_attachment_id IS DISTINCT FROM OLD.pdf_attachment_id THEN
        IF NEW.ref_id IS NULL OR NEW.pdf_data IS NULL OR NOT EXISTS (
               SELECT 1 FROM attachments a, documents dc
                WHERE dc.id = NEW.document_id AND a.id = NEW.pdf_attachment_id AND a.ref_id = NEW.ref_id
                  AND a.mimetype = 'application/pdf' AND a.size_bytes = octet_length(NEW.pdf_data)
                  AND a.caption = 'Ausgefülltes Formular ' || dc.doc_number
                  AND left(a.filename, length('Formular ' || dc.doc_number || ' ')) = 'Formular ' || dc.doc_number || ' '
                  AND a.ref_type = CASE NEW.ref_kind WHEN 'asset' THEN 'infrastructure' WHEN 'storage' THEN 'storage'
                                                     WHEN 'record' THEN NEW.ref_art ELSE NULL END)
           OR EXISTS (SELECT 1 FROM form_instances x WHERE x.pdf_attachment_id = NEW.pdf_attachment_id AND x.id <> NEW.id) THEN            RAISE EXCEPTION 'Die Kopie gehört nicht zu diesem Formular und seinem Bezug.' USING ERRCODE = 'P0001';
        END IF;
    END IF;

    -- alles außer den freigegebenen Spalten muss gleich bleiben (Bindung an Dokument, Fassung, Schnappschuss, Ersteller,
    -- Bezug, Abteilung, Abgabe, Storno)
    -- Die große Spalte pdf_data wird direkt verglichen (nicht in JSON umgewandelt)
    IF NOT ('pdf_data' = ANY(allowed)) AND NEW.pdf_data IS DISTINCT FROM OLD.pdf_data THEN
        RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern. Berichtigen geht nur durch Stornieren und neu Ausfüllen.' USING ERRCODE = 'P0001';
    END IF;
    n_rest := NEW; o_rest := OLD;
    n_rest.pdf_data := NULL; o_rest.pdf_data := NULL;
    IF (to_jsonb(n_rest) - allowed) IS DISTINCT FROM (to_jsonb(o_rest) - allowed) THEN
        IF OLD.state = 'draft' THEN
            RAISE EXCEPTION 'Die Bindung eines Formulars an seine Fassung und seinen Bezug lässt sich nicht ändern.' USING ERRCODE = 'P0001';
        END IF;
        RAISE EXCEPTION 'Ein abgegebenes Formular lässt sich nicht ändern. Berichtigen geht nur durch Stornieren und neu Ausfüllen.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS form_instances_guard ON form_instances;
CREATE TRIGGER form_instances_guard BEFORE INSERT OR UPDATE OR DELETE ON form_instances
    FOR EACH ROW EXECUTE FUNCTION pdh_form_instance_guard();

-- Kindzeilen: nur im Entwurf, nie in eine andere Instanz verschiebbar; die Elternzeile wird gesperrt (FOR SHARE), damit
-- eine gleichzeitige Abgabe (FOR UPDATE) wartet bzw. der Zustand wirklich der aktuelle ist.
CREATE OR REPLACE FUNCTION pdh_form_child_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    iid uuid;
    st  text;
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.instance_id IS DISTINCT FROM OLD.instance_id THEN
        RAISE EXCEPTION 'Eine Eintragung lässt sich nicht in ein anderes Formular verschieben.' USING ERRCODE = 'P0001';
    END IF;
    IF TG_OP = 'DELETE' THEN iid := OLD.instance_id; ELSE iid := NEW.instance_id; END IF;
    SELECT state INTO st FROM form_instances WHERE id = iid FOR SHARE;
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

-- Ein Anhang ändert nur seine Reihenfolge und seinen Dateinamen; Bild, Art, Feld und Prüfsumme bleiben.
CREATE OR REPLACE FUNCTION pdh_form_attach_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.key <> OLD.key OR NEW.kind <> OLD.kind OR NEW.sha256 <> OLD.sha256 OR NEW.content_type <> OLD.content_type
       OR NEW.size_bytes <> OLD.size_bytes OR NEW.data IS DISTINCT FROM OLD.data OR NEW.id <> OLD.id THEN
        RAISE EXCEPTION 'Ein Foto oder eine Unterschrift lässt sich nicht austauschen.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS form_attachments_immutable ON form_attachments;
CREATE TRIGGER form_attachments_immutable BEFORE UPDATE ON form_attachments
    FOR EACH ROW EXECUTE FUNCTION pdh_form_attach_immutable();

-- Die Unterschrift zeigt auf den Anhang derselben Instanz und desselben Feldes, Art „sign“, mit demselben Bild.
CREATE OR REPLACE FUNCTION pdh_form_sign_check() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    ok boolean;
BEGIN
    SELECT (a.instance_id = NEW.instance_id AND a.key = NEW.key AND a.kind = 'sign' AND a.sha256 = NEW.image_sha256)
      INTO ok FROM form_attachments a WHERE a.id = NEW.attachment_id;
    IF ok IS NOT TRUE THEN
        RAISE EXCEPTION 'Die Unterschrift gehört nicht zu diesem Formular und Feld oder zu einem anderen Bild.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS form_signatures_check ON form_signatures;
CREATE TRIGGER form_signatures_check BEFORE INSERT OR UPDATE ON form_signatures
    FOR EACH ROW EXECUTE FUNCTION pdh_form_sign_check();

-- Eine Kopie gehört höchstens einem Formular (auch bei gleichzeitigen Zuordnungen); Nachschlagen eines Unterschriftsbildes
-- (Wiederverwendungsprüfung) braucht einen Index.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM form_instances WHERE pdf_attachment_id IS NOT NULL GROUP BY pdf_attachment_id HAVING count(*) > 1) THEN
        -- Altdaten (unveränderlich): kein Index; der Auslöser prüft die Eindeutigkeit bei jeder neuen Zuordnung trotzdem
        RAISE WARNING 'form_instances.pdf_attachment_id: Doppelzuordnungen vorhanden, eindeutiger Index nicht angelegt';
    ELSE
        CREATE UNIQUE INDEX IF NOT EXISTS form_instances_pdf_attachment_uq ON form_instances (pdf_attachment_id) WHERE pdf_attachment_id IS NOT NULL;
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS form_signatures_image_sha ON form_signatures (image_sha256);