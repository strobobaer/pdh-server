-- Dokumenten-Designer D6: Folien des Infobildschirms werden Dokumente (Art „slide“, 16:9).
-- Jede Zeile von terminal_slides bekommt ein Dokument (das legt das Programm beim Start an,
-- weil dafür Nummern und Revisionen nötig sind); die Zeile bleibt der Platz in der Wiedergabeliste
-- (Reihenfolge, Dauer, aktiv, Freigabe für den Bildschirmschoner). Neu: Folienart „dokument“
-- (frei gestaltete Folie) und Anzeigezeiten je Folie (doc_show_rules).
-- Wiederholbar.

ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS document_id uuid REFERENCES documents(id) ON DELETE RESTRICT;
CREATE UNIQUE INDEX IF NOT EXISTS terminal_slides_document ON terminal_slides (document_id) WHERE document_id IS NOT NULL;

ALTER TABLE terminal_slides DROP CONSTRAINT IF EXISTS terminal_slides_kind_check;
ALTER TABLE terminal_slides ADD CONSTRAINT terminal_slides_kind_check
    CHECK (kind IN ('image', 'text', 'vorgaenge', 'stats_faults', 'stats_tickets', 'stats_setup', 'stats_downtime', 'grafana', 'website',
                    'plan_shifts', 'plan_absences', 'plan_duties', 'plan_maint', 'tasks', 'projects_year', 'dokument'));

-- Anzeigezeiten einer Folie (Zeitfenster-Regel des Auslöser-Moduls, Aktion „Anzeigen“): Hat eine Folie
-- aktive Regeln, erscheint sie nur, solange eine davon gilt; ohne Regel erscheint sie immer.
CREATE TABLE IF NOT EXISTS doc_show_rules (
    id          uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    document_id uuid        NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    name        text        NOT NULL DEFAULT '' CHECK (char_length(name) <= 100),
    active      boolean     NOT NULL DEFAULT true,
    valid_from  date,
    valid_to    date,
    weekdays    int[]       NOT NULL DEFAULT '{}',
    from_time   text        NOT NULL DEFAULT '' CHECK (from_time = '' OR from_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    to_time     text        NOT NULL DEFAULT '' CHECK (to_time = '' OR to_time ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    created_by  uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (valid_from IS NULL OR valid_to IS NULL OR valid_to >= valid_from)
);
CREATE INDEX IF NOT EXISTS doc_show_rules_doc ON doc_show_rules (document_id);

-- Löschen einer Folie nimmt ihr Dokument mit: Die Sperre gegen das Löschen eines Dokuments mit geprüften oder
-- freigegebenen Revisionen gilt für alle anderen Dokumente weiter; ausgenommen sind Folien (Art 'slide') und
-- Etikettenvorlagen (Art 'label.%', Migration 410 des Pakets D5). Die Revisionen eines Dokuments, das schon
-- gelöscht ist, dürfen mit ihm gehen (Kaskade). Die Anwendung löscht Folien-Dokumente nur nach Prüfung der
-- Art (PurgeSlideDocument); die Verwaltung der Formulare lehnt das Löschen von Folien ab.
--
-- ABSTIMMUNG MIT 410 (D5): Beide Migrationen ersetzen dieselben zwei Funktionen vollständig. Diese Fassung
-- ist die Vereinigung beider Ausnahmen (label.% und slide) auf dem Stand von 410. Beim Zusammenführen steht
-- die Nummer von D5 (410) VOR dieser (415), sodass 415 zuletzt läuft und die endgültige Fassung setzt;
-- ändert 410 die Funktionen später noch einmal, muss 415 mit angepasst werden (Test
-- TestSlideFreezeFunctionsKeepExceptions prüft beide Ausnahmen).
CREATE OR REPLACE FUNCTION pdh_document_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.kind NOT LIKE 'label.%' AND OLD.kind <> 'slide'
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
-- jedes bereits gelöschte Dokument (dann ist das Dokument beim Nachziehen der Revisionen schon weg).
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
