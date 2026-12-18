-- D4 Gemeinsames Auslöser-Modul: Zeitpläne, Trigger und Ereignisse der Protokollierung
-- werden zu Regeln für alle Dokumentarten. Die alten Tabellen werden umbenannt (Inhalt,
-- Schlüssel und Verhalten bleiben), dazu kommen Dokumentart, Ziele und Zeitfenster.

DO $$
BEGIN
    IF to_regclass('public.protocol_schedules') IS NOT NULL AND to_regclass('public.doc_schedules') IS NULL THEN
        ALTER TABLE protocol_schedules RENAME TO doc_schedules;
    END IF;
    IF to_regclass('public.protocol_triggers') IS NOT NULL AND to_regclass('public.doc_triggers') IS NULL THEN
        ALTER TABLE protocol_triggers RENAME TO doc_triggers;
    END IF;
    IF to_regclass('public.protocol_events') IS NOT NULL AND to_regclass('public.doc_events') IS NULL THEN
        ALTER TABLE protocol_events RENAME TO doc_events;
    END IF;
    IF to_regclass('public.protocol_event_runs') IS NOT NULL AND to_regclass('public.doc_event_runs') IS NULL THEN
        ALTER TABLE protocol_event_runs RENAME TO doc_event_runs;
    END IF;
END $$;

DO $$
BEGIN
    IF to_regclass('public.protocol_events_open') IS NOT NULL AND to_regclass('public.doc_events_open') IS NULL THEN
        ALTER INDEX protocol_events_open RENAME TO doc_events_open;
    END IF;
END $$;

-- Dokumentart der Regel („protocol“ = Wartungs- und Zeitprotokolle) und ggf. ein bestimmtes Dokument.
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS document_kind text NOT NULL DEFAULT 'protocol';
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS document_id uuid REFERENCES documents(id) ON DELETE SET NULL;
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS action text NOT NULL DEFAULT 'generate';
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS valid_from date;
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS valid_to date;
-- Wochentage 1 = Montag … 7 = Sonntag; leer = alle
ALTER TABLE doc_schedules ADD COLUMN IF NOT EXISTS weekdays int[] NOT NULL DEFAULT '{}';

ALTER TABLE doc_triggers ADD COLUMN IF NOT EXISTS document_kind text NOT NULL DEFAULT 'protocol';
ALTER TABLE doc_triggers ADD COLUMN IF NOT EXISTS document_id uuid REFERENCES documents(id) ON DELETE SET NULL;
-- Ziele (Anhang, Netzlaufwerk, Mail, Druck) als JSON-Liste, siehe internal/modules/docdelivery
ALTER TABLE doc_triggers ADD COLUMN IF NOT EXISTS targets jsonb NOT NULL DEFAULT '[]';
ALTER TABLE doc_triggers ADD COLUMN IF NOT EXISTS valid_from date;
ALTER TABLE doc_triggers ADD COLUMN IF NOT EXISTS valid_to date;
ALTER TABLE doc_triggers ADD COLUMN IF NOT EXISTS weekdays int[] NOT NULL DEFAULT '{}';

ALTER TABLE doc_events ADD COLUMN IF NOT EXISTS document_kind text NOT NULL DEFAULT 'protocol';
-- Offenes Ereignis, das auf eine Wiederholung wartet: erst ab diesem Zeitpunkt wieder aufgreifen,
-- damit wartende Ereignisse neue nicht aus der Auswahl verdrängen.
ALTER TABLE doc_events ADD COLUMN IF NOT EXISTS retry_at timestamptz;

-- Zustellungen: eine je Bericht, Regel und Ziel. „sending“ steht vor dem Versuch;
-- „sending“ und „unclear“ werden nie von selbst wiederholt.
CREATE TABLE IF NOT EXISTS report_deliveries (
    id          uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    report_kind text        NOT NULL DEFAULT 'protocol',
    report_id   uuid        NOT NULL,
    rule_id     uuid        NOT NULL,
    target_key  text        NOT NULL,
    target      jsonb       NOT NULL,
    state       text        NOT NULL DEFAULT 'sending' CHECK (state IN ('sending', 'sent', 'error', 'unclear', 'skipped')),
    attempts    int         NOT NULL DEFAULT 1,
    error       text        NOT NULL DEFAULT '',
    next_try_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (report_kind, report_id, rule_id, target_key)
);
CREATE INDEX IF NOT EXISTS report_deliveries_retry ON report_deliveries (next_try_at) WHERE state = 'error';
CREATE INDEX IF NOT EXISTS report_deliveries_rule ON report_deliveries (rule_id);
