-- Dokumenten-Designer D5: Etikettenvorlagen werden Dokumente (Arten label.part, label.asset, label.it,
-- label.kanban). Die Vorlagen selbst übernimmt das Programm beim Start (Revision 1 „Übernommen“);
-- die Tabelle label_templates bleibt als Rückfall stehen. Diese Migration legt an:
--  1) Spalten für Größe, Vorgabe je Größe und „ausgeblendet“ am Dokument,
--  2) die Ausnahme von der Löschsperre für Etikettenvorlagen (ein Etikett wird weiter gelöscht, solange es nie
--     gedruckt wurde; gedruckte werden ausgeblendet, weil Verwendungsvermerke bleiben),
--  3) die Abbildung des Rechts labels.design auf forms.create (Rolle und Einzelrecht, gleiche Abteilungsebene).
-- Wiederholbar (IF NOT EXISTS, CREATE OR REPLACE, ON CONFLICT).

ALTER TABLE documents ADD COLUMN IF NOT EXISTS size_key     text    NOT NULL DEFAULT '';
ALTER TABLE documents ADD COLUMN IF NOT EXISTS size_default boolean NOT NULL DEFAULT false;
ALTER TABLE documents ADD COLUMN IF NOT EXISTS archived_at  timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS documents_label_size_default ON documents (kind, size_key) WHERE size_default;

CREATE OR REPLACE FUNCTION pdh_document_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.kind NOT LIKE 'label.%'
           AND EXISTS (SELECT 1 FROM document_revisions WHERE document_id = OLD.id AND state <> 'draft') THEN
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

-- Eine Revision lässt sich nur löschen, solange sie ein Entwurf ist – außer mit dem ganzen Dokument
-- einer Etikettenvorlage (dann ist das Dokument beim Nachziehen der Revisionen schon weg).
CREATE OR REPLACE FUNCTION pdh_document_revision_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.state <> 'draft'
           AND EXISTS (SELECT 1 FROM documents d WHERE d.id = OLD.document_id) THEN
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
        IF NEW.definition IS DISTINCT FROM OLD.definition OR NEW.fingerprint IS DISTINCT FROM OLD.fingerprint OR NEW.overlay IS DISTINCT FROM OLD.overlay THEN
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

-- Recht: wer Etiketten gestalten durfte (labels.design), bekommt forms.create. Rolle: ein schon vorhandenes,
-- engeres forms.create (aus den Protokollrechten) wird auf „überall“ geweitet, weil labels.design immer überall galt.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id AND po.key = 'labels.design'
  JOIN permissions pn ON pn.key = 'forms.create'
  JOIN roles r ON r.id = rp.role_id AND r.key <> 'bildschirmschoner'
ON CONFLICT (role_id, permission_id) DO UPDATE
   SET department_id = NULL
 WHERE role_permissions.department_id IS NOT NULL AND EXCLUDED.department_id IS NULL;

-- Einzelrechte: Erlaubnis und Verbot mit derselben Abteilungsebene. Ein Verbot bleibt ein Verbot (es ersetzt
-- eine vorhandene Erlaubnis); eine Erlaubnis ersetzt nie eine vorhandene Entscheidung.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, pn.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id AND po.key = 'labels.design'
  JOIN permissions pn ON pn.key = 'forms.create'
ON CONFLICT (user_id, permission_id) DO UPDATE
   SET granted = false, department_id = NULL
 WHERE NOT EXCLUDED.granted AND user_permissions.granted;
