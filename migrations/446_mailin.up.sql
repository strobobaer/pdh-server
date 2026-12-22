-- 446_mailin.up.sql
-- E-Mail-Eingang (Pakete E0/E1, 0.82.348/349; Entwurf docs/superpowers/specs/2026-12-22-mail-eingang-design.md):
-- Eine Mail an ein Postfach des Betriebs wird zu einem Ticket oder einer Störung – oder landet zuerst in der Prüfliste.
--
--   users.broker_mail         Haken „Broker für E-Mail-Eingang“ (neben den vier Haken aus 070/092)
--   mailin_mailboxes          Postfach (Microsoft Graph), Takt, Vorgaben, Strenge, Grenzen (zunächst eines, mehrere möglich)
--   mailin_messages           jede abgeholte Mail (Prüfliste und Nachweis gegen Doppelte; verworfene ohne Text)
--   mailin_attachments        Anhänge mit Prüfstand (Virenprüfung)
--   mailin_blocked            gesperrte Absender (Paket E2 nutzt sie; die Abholung prüft sie schon)
--   tickets/faults.origin     neuer Wert „mail“
--   Rechte mailin.review, mailin.admin (Kategorie „Vorgänge“; der Bereich ist „Vorgänge“, ein eigenes bereich.*-Recht gibt es nicht)
--
-- Neu hinzugefügt, nichts davon wirkt ohne eingerichtetes und eingeschaltetes Postfach; niemand wird ausgesperrt.

ALTER TABLE users ADD COLUMN IF NOT EXISTS broker_mail boolean NOT NULL DEFAULT false;

-- Herkunft „mail“ an Tickets und Störungen (Migration 202)
ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_origin_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_origin_check
    CHECK (origin IN ('', 'web', 'easy', 'terminal', 'app', 'sync', 'alarm', 'system', 'mail'));
ALTER TABLE faults DROP CONSTRAINT IF EXISTS faults_origin_check;
ALTER TABLE faults ADD CONSTRAINT faults_origin_check
    CHECK (origin IN ('', 'web', 'easy', 'terminal', 'app', 'sync', 'alarm', 'system', 'mail'));

CREATE TABLE IF NOT EXISTS mailin_mailboxes (
    id                        uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name                      text        NOT NULL CHECK (name <> ''),
    address                   text        NOT NULL CHECK (address <> ''),
    enabled                   boolean     NOT NULL DEFAULT false,
    poll_minutes              int         NOT NULL DEFAULT 2 CHECK (poll_minutes BETWEEN 1 AND 30),
    default_kind              text        NOT NULL DEFAULT 'ticket' CHECK (default_kind IN ('ticket', 'fault')),
    fault_keyword             boolean     NOT NULL DEFAULT true,            -- „Störung“ im Betreff legt eine Störung an
    strict_sender             boolean     NOT NULL DEFAULT true,            -- bekannte Absender nur mit bestandener Absenderprüfung
    trusted_authserv          text        NOT NULL DEFAULT 'protection.outlook.com',
    max_attachment_mb         int         NOT NULL DEFAULT 10 CHECK (max_attachment_mb BETWEEN 1 AND 50),
    max_mail_mb               int         NOT NULL DEFAULT 25 CHECK (max_mail_mb BETWEEN 1 AND 100),
    per_sender_hour           int         NOT NULL DEFAULT 20 CHECK (per_sender_hour BETWEEN 1 AND 1000),
    clamd_addr                text        NOT NULL DEFAULT '',              -- „host:port“ oder „unix:/pfad“; leer = Anhänge bleiben gesperrt
    processed_folder          text        NOT NULL DEFAULT 'PDH verarbeitet',
    ack_enabled               boolean     NOT NULL DEFAULT true,            -- Eingangsbestätigung mit Bezugscode
    ack_text                  text        NOT NULL DEFAULT '',
    default_infrastructure_id uuid        REFERENCES infrastructure(id) ON DELETE SET NULL,
    last_poll_at              timestamptz,
    last_ok_at                timestamptz,
    last_error                text        NOT NULL DEFAULT '',
    created_at                timestamptz NOT NULL DEFAULT now(),
    updated_at                timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS mailin_mailboxes_address ON mailin_mailboxes (lower(address));

CREATE TABLE IF NOT EXISTS mailin_messages (
    id             uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    mailbox_id     uuid        NOT NULL REFERENCES mailin_mailboxes(id) ON DELETE CASCADE,
    internet_id    text        NOT NULL,                                    -- Nachrichten-ID (Schutz gegen Doppelte)
    graph_id       text        NOT NULL DEFAULT '',
    received_at    timestamptz NOT NULL,
    from_addr      text        NOT NULL DEFAULT '',
    from_name      text        NOT NULL DEFAULT '',
    subject        text        NOT NULL DEFAULT '',
    body           text        NOT NULL DEFAULT '',                         -- nur Text; bei verworfenen Mails leer
    auth_pass      boolean     NOT NULL DEFAULT false,
    auth_detail    text        NOT NULL DEFAULT '',
    status         text        NOT NULL CHECK (status IN ('review', 'created', 'discarded')),
    reason         text        NOT NULL DEFAULT '',                         -- Kennung der Regel (mailin.Reason…)
    kind           text        NOT NULL DEFAULT 'ticket' CHECK (kind IN ('ticket', 'fault')),
    sender_user_id uuid        REFERENCES users(id) ON DELETE SET NULL,
    ref_type       text        NOT NULL DEFAULT '',
    ref_id         uuid,
    ref_code       text,                                                    -- Bezugscode der Eingangsbestätigung
    decided_by     uuid        REFERENCES users(id) ON DELETE SET NULL,
    decided_at     timestamptz,
    ack_sent_at    timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (mailbox_id, internet_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS mailin_messages_ref_code ON mailin_messages (ref_code) WHERE ref_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS mailin_messages_status ON mailin_messages (status, received_at DESC);
CREATE INDEX IF NOT EXISTS mailin_messages_sender ON mailin_messages (lower(from_addr), created_at DESC);
CREATE INDEX IF NOT EXISTS mailin_messages_ref ON mailin_messages (ref_type, ref_id) WHERE ref_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS mailin_attachments (
    id            uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    message_id    uuid        NOT NULL REFERENCES mailin_messages(id) ON DELETE CASCADE,
    filename      text        NOT NULL,
    mimetype      text        NOT NULL DEFAULT '',
    size_bytes    bigint      NOT NULL DEFAULT 0,
    filepath      text        NOT NULL DEFAULT '',                          -- unter dem Upload-Ordner, nie über /uploads erreichbar
    status        text        NOT NULL CHECK (status IN ('clean', 'unscanned', 'infected', 'blocked_type', 'too_large', 'error')),
    detail        text        NOT NULL DEFAULT '',
    attachment_id uuid,                                                     -- Anhang am Vorgang, sobald übernommen
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS mailin_attachments_msg ON mailin_attachments (message_id);

CREATE TABLE IF NOT EXISTS mailin_blocked (
    address    text        PRIMARY KEY CHECK (address = lower(address)),
    reason     text        NOT NULL DEFAULT '',
    created_by uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Rechte (Abteilungsebene gilt wie überall; die Prüfliste hat keine Abteilung, deshalb verlangt der Code das Recht „überall“)
INSERT INTO permissions (key, label, category) VALUES
    ('mailin.review', 'E-Mail-Eingang: Prüfliste ansehen und entscheiden',            'Vorgänge'),
    ('mailin.admin',  'E-Mail-Eingang: Administrator (Postfach einrichten, löschen)', 'Vorgänge')
ON CONFLICT (key) DO NOTHING;

-- Rolle Administrator: beide, überall (sonst niemand – das Postfach ist neu und noch nicht eingerichtet)
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid
  FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key IN ('mailin.review', 'mailin.admin')
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;
