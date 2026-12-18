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

-- Löschen einer Folie nimmt ihr Dokument mit. Die Sperren gegen das Löschen freigegebener Revisionen
-- bleiben für alle anderen Dokumente bestehen; nur wer in derselben Transaktion pdh.slide_purge setzt
-- (das tut allein das Löschen einer Folie, nach Prüfung der Dokumentart), darf Revisionen mitlöschen.
-- Die Funktionen werden aus ihrem jetzigen Text abgeleitet, damit spätere Änderungen daran erhalten bleiben.
DO $$
DECLARE
    def text;
    patched text;
BEGIN
    def := pg_get_functiondef('pdh_document_revision_frozen()'::regprocedure);
    IF position('pdh.slide_purge' IN def) = 0 THEN
        patched := replace(def, 'IF OLD.state <> ''draft'' THEN',
            'IF OLD.state <> ''draft'' AND coalesce(current_setting(''pdh.slide_purge'', true), '''') <> ''on'' THEN');
        IF patched = def THEN
            RAISE EXCEPTION 'pdh_document_revision_frozen: Anpassung nicht möglich (Text hat sich geändert)';
        END IF;
        EXECUTE patched;
    END IF;
    def := pg_get_functiondef('pdh_document_frozen()'::regprocedure);
    IF position('pdh.slide_purge' IN def) = 0 THEN
        patched := replace(def, 'AND state <> ''draft'') THEN',
            'AND state <> ''draft'') AND coalesce(current_setting(''pdh.slide_purge'', true), '''') <> ''on'' THEN');
        IF patched = def THEN
            RAISE EXCEPTION 'pdh_document_frozen: Anpassung nicht möglich (Text hat sich geändert)';
        END IF;
        EXECUTE patched;
    END IF;
END $$;
