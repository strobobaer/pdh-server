-- Dokumenten-Designer: Nachbesserungen nach der unabhängigen Prüfung.
-- 1) Alle Bearbeiter einer Revision werden festgehalten (Vier-Augen-Prinzip: wer irgendwann mitgeschrieben hat,
--    gibt nicht allein frei).
-- 2) Härtung der Auslöser: ein Dokument zeigt nur auf eine freigegebene Revision desselben Dokuments, und eine
--    Revision wird nur als Übernahme (Revision 1 ohne Vorgänger) schon freigegeben angelegt.
-- Wiederholbar.

ALTER TABLE document_revisions ADD COLUMN IF NOT EXISTS editors uuid[] NOT NULL DEFAULT '{}';

UPDATE document_revisions r SET editors = ARRAY(
    SELECT DISTINCT x FROM unnest(ARRAY[r.created_by, r.edited_by, r.submitted_by]) AS x WHERE x IS NOT NULL)
 WHERE r.state IN ('draft', 'review') AND r.editors = '{}';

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
    IF NEW.current_revision_id IS DISTINCT FROM OLD.current_revision_id AND NEW.current_revision_id IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM document_revisions r WHERE r.id = NEW.current_revision_id
                          AND r.document_id = NEW.id AND r.state = 'released') THEN
        RAISE EXCEPTION 'Aktuell kann nur eine freigegebene Revision dieses Dokuments sein.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION pdh_document_revision_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = 'released' AND (NEW.rev <> 1 OR EXISTS (SELECT 1 FROM document_revisions r WHERE r.document_id = NEW.document_id)) THEN
        RAISE EXCEPTION 'Eine Revision wird als Entwurf angelegt und erst dann geprüft und freigegeben.' USING ERRCODE = 'P0001';
    END IF;
    IF NEW.state NOT IN ('draft', 'released') THEN
        RAISE EXCEPTION 'Eine neue Revision ist ein Entwurf.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS document_revisions_insert ON document_revisions;
CREATE TRIGGER document_revisions_insert BEFORE INSERT ON document_revisions
    FOR EACH ROW EXECUTE FUNCTION pdh_document_revision_insert();
