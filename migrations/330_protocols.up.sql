-- Protokollierung Stufe 1: Protokoll als eigener Eintrag (Entwurf -> Freigegeben -> Versendet),
-- Zeitplan- und Trigger-Regeln, Vorlagen als Daten.

-- Vorlagen. Die mitgelieferten schreibt das Programm selbst hinein; Stufe 2 bearbeitet Kopien.
CREATE TABLE IF NOT EXISTS protocol_templates (
    id         uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    key        text        NOT NULL UNIQUE,
    kind       text        NOT NULL,
    name       text        NOT NULL,
    builtin    boolean     NOT NULL DEFAULT false,
    definition jsonb       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Nummernkreis je Art und Jahr.
CREATE TABLE IF NOT EXISTS protocol_numbers (
    kind text NOT NULL,
    year int  NOT NULL,
    last int  NOT NULL,
    PRIMARY KEY (kind, year)
);

CREATE TABLE IF NOT EXISTS protocols (
    id                  uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind                text        NOT NULL,
    number              text        NOT NULL,
    version             int         NOT NULL DEFAULT 1,
    state               text        NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'released', 'sent')),
    title               text        NOT NULL DEFAULT '',
    period_from         date,
    period_to           date,
    task_id             uuid        REFERENCES maintenance_tasks(id) ON DELETE SET NULL,
    infrastructure_id   uuid        REFERENCES infrastructure(id) ON DELETE SET NULL,
    subject_type        text        NOT NULL DEFAULT '',
    subject_id          uuid,
    template            jsonb       NOT NULL,
    data                jsonb       NOT NULL,
    partial             boolean     NOT NULL DEFAULT false,
    dept_groups         jsonb       NOT NULL DEFAULT '[]',
    own_work            uuid[]      NOT NULL DEFAULT '{}',
    origin              text        NOT NULL DEFAULT 'manual',
    rule_id             uuid,
    created_by          uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    generated_at        timestamptz NOT NULL DEFAULT now(),
    released_at         timestamptz,
    released_by         uuid,
    released_name       text        NOT NULL DEFAULT '',
    self_released       boolean     NOT NULL DEFAULT false,
    pdf                 bytea,
    pdf_name            text        NOT NULL DEFAULT '',
    task_attachment_id  uuid,
    infra_attachment_id uuid,
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (number, version),
    CHECK (state = 'draft' OR (pdf IS NOT NULL AND released_at IS NOT NULL))
);
-- Je Nummer und je Auftrag höchstens ein Entwurf.
CREATE UNIQUE INDEX IF NOT EXISTS protocols_one_draft ON protocols (number) WHERE state = 'draft';
CREATE UNIQUE INDEX IF NOT EXISTS protocols_one_task_draft ON protocols (task_id) WHERE state = 'draft' AND task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS protocols_task ON protocols (task_id);
CREATE INDEX IF NOT EXISTS protocols_list ON protocols (created_at DESC, id);

-- Die Buchungen eines Zeitprotokolls, damit die Sicht je Betrachter geprüft werden kann.
CREATE TABLE IF NOT EXISTS protocol_entries (
    protocol_id       uuid NOT NULL REFERENCES protocols(id) ON DELETE CASCADE,
    entry_id          uuid NOT NULL,
    user_id           uuid NOT NULL,
    infrastructure_id uuid,
    ref_type          text NOT NULL DEFAULT '',
    ref_id            uuid,
    PRIMARY KEY (protocol_id, entry_id)
);

CREATE TABLE IF NOT EXISTS protocol_persons (
    protocol_id uuid NOT NULL REFERENCES protocols(id) ON DELETE CASCADE,
    user_id     uuid NOT NULL,
    PRIMARY KEY (protocol_id, user_id)
);
CREATE INDEX IF NOT EXISTS protocol_persons_user ON protocol_persons (user_id);

-- Versandverlauf. 'sending' wird vor dem Versand gesetzt; 'sending' und 'unclear'
-- (Ergebnis unbekannt) wiederholt das Programm nie von selbst.
CREATE TABLE IF NOT EXISTS protocol_sends (
    id           uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    protocol_id  uuid        NOT NULL REFERENCES protocols(id) ON DELETE CASCADE,
    sent_by      uuid,
    sent_by_name text        NOT NULL DEFAULT '',
    recipients   text[]      NOT NULL DEFAULT '{}',
    origin       text        NOT NULL DEFAULT 'manual',
    state        text        NOT NULL DEFAULT 'sending' CHECK (state IN ('sending', 'sent', 'error', 'unclear')),
    error        text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS protocol_sends_protocol ON protocol_sends (protocol_id, created_at);

CREATE TABLE IF NOT EXISTS protocol_schedules (
    id           uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name         text        NOT NULL,
    active       boolean     NOT NULL DEFAULT true,
    kind         text        NOT NULL DEFAULT 'time',
    frequency    text        NOT NULL CHECK (frequency IN ('daily', 'weekly', 'monthly')),
    weekday      int         NOT NULL DEFAULT 1,
    monthday     int         NOT NULL DEFAULT 1,
    at_time      text        NOT NULL DEFAULT '06:00',
    period       text        NOT NULL,
    subject_type text        NOT NULL,
    subject_id   uuid        NOT NULL,
    created_by   uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_slot    timestamptz NOT NULL DEFAULT now(),
    last_run_at  timestamptz,
    last_result  text        NOT NULL DEFAULT '',
    last_error   text        NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS protocol_triggers (
    id                uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name              text        NOT NULL,
    active            boolean     NOT NULL DEFAULT true,
    event             text        NOT NULL,
    action            text        NOT NULL,
    kind              text        NOT NULL DEFAULT '',
    infrastructure_id uuid        REFERENCES infrastructure(id) ON DELETE CASCADE,
    department_id     uuid        REFERENCES departments(id) ON DELETE CASCADE,
    recipient_users   uuid[]      NOT NULL DEFAULT '{}',
    recipient_emails  text[]      NOT NULL DEFAULT '{}',
    created_by        uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    last_run_at       timestamptz,
    last_error        text        NOT NULL DEFAULT ''
);

-- Ereignisse für die Trigger: eines je Anlass (key), je Regel höchstens ein Lauf.
CREATE TABLE IF NOT EXISTS protocol_events (
    id          uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    key         text        NOT NULL UNIQUE,
    event       text        NOT NULL,
    protocol_id uuid        REFERENCES protocols(id) ON DELETE SET NULL,
    task_id     uuid        REFERENCES maintenance_tasks(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    done_at     timestamptz
);
CREATE INDEX IF NOT EXISTS protocol_events_open ON protocol_events (created_at) WHERE done_at IS NULL;

CREATE TABLE IF NOT EXISTS protocol_event_runs (
    event_id   uuid        NOT NULL REFERENCES protocol_events(id) ON DELETE CASCADE,
    trigger_id uuid        NOT NULL REFERENCES protocol_triggers(id) ON DELETE CASCADE,
    state      text        NOT NULL CHECK (state IN ('running', 'done', 'error', 'unclear')),
    attempts   int         NOT NULL DEFAULT 1,
    error      text        NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, trigger_id)
);

-- Wer den Wartungsauftrag abgeschlossen hat (für „selbst freigegeben“).
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS completed_by uuid REFERENCES users(id) ON DELETE SET NULL;

-- Freigegebene Protokolle sind unveränderlich und nicht löschbar.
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
           NEW.released_at, NEW.released_name, NEW.self_released, NEW.partial, NEW.period_from, NEW.period_to)
          IS DISTINCT FROM
          (OLD.kind, OLD.number, OLD.version, OLD.title, OLD.data, OLD.template, OLD.pdf, OLD.pdf_name,
           OLD.released_at, OLD.released_name, OLD.self_released, OLD.partial, OLD.period_from, OLD.period_to) THEN
        RAISE EXCEPTION 'Ein freigegebenes Protokoll ist unveränderlich.' USING ERRCODE = 'P0001';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS protocols_frozen ON protocols;
CREATE TRIGGER protocols_frozen BEFORE UPDATE OR DELETE ON protocols
    FOR EACH ROW EXECUTE FUNCTION pdh_protocol_frozen();
