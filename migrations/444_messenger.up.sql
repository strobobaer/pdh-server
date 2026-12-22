-- 444_messenger.up.sql
-- Messenger-Anbindung (Telegram, 0.82.346/0.82.347, Entwurf docs/superpowers/specs/2026-12-22-messenger-telegram-whatsapp-design.md).
--
-- messenger_channels  ein Eintrag je Anbieter: Schalter, verschlüsseltes Bot-Token, Zustand, Offset des Abrufs.
-- messenger_links     Kopplung Person <-> Chat. Die Chat-Adresse steht nur verschlüsselt (address_enc) und als Fingerabdruck
--                     (address_hash, eindeutig: ein Chat gehört einer Person). Gesperrt = Adresse gelöscht, Zeile bleibt.
-- messenger_codes     Einmal-Codes zum Koppeln (nur Hash, 10 Minuten).
-- messenger_prefs     je Person, Anbieter und Ereignisart: eingeschaltet. Vorgabe ist aus (keine Zeile = aus).
-- messenger_outbox    Ausgang mit Wiederholung; (link_id, dedupe_key) ist eindeutig – ein Ereignis, eine Nachricht.
-- messenger_inbox     Eingang nur zum Duplikatschutz (Anbieter-Zähler), kein Nachrichtentext.
-- messenger_log       Protokoll ohne Adressen und ohne Nachrichteninhalte.
--
-- Rechte: messenger.use (eigene Kanäle koppeln; alle Rollen), messenger.view, messenger.block, messenger.setup, messenger.admin
-- (nur die Rolle admin). Neu hinzugekommen, bisher durfte niemand etwas – daher kein Verlust für bestehende Rollen.

CREATE TABLE IF NOT EXISTS messenger_channels (
    kind          text        PRIMARY KEY CHECK (kind ~ '^[a-z]{3,20}$'),
    enabled       boolean     NOT NULL DEFAULT false,
    token_enc     text        NOT NULL DEFAULT '',
    bot_username  text        NOT NULL DEFAULT '',
    show_titles   boolean     NOT NULL DEFAULT false,
    poll_offset   bigint      NOT NULL DEFAULT 0,
    state         text        NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'checked', 'active', 'error')),
    last_check_at timestamptz,
    last_poll_at  timestamptz,
    last_error    text        NOT NULL DEFAULT '',
    updated_at    timestamptz NOT NULL DEFAULT now()
);
INSERT INTO messenger_channels (kind) VALUES ('telegram') ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS messenger_links (
    id           uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id      uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel      text        NOT NULL REFERENCES messenger_channels(kind) ON DELETE CASCADE,
    state        text        NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'blocked')),
    address_enc  text        NOT NULL DEFAULT '',
    address_hash text,
    locked_by    uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz,
    UNIQUE (user_id, channel),
    CHECK ((state = 'active') = (address_hash IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS messenger_links_addr ON messenger_links (channel, address_hash) WHERE address_hash IS NOT NULL;

CREATE TABLE IF NOT EXISTS messenger_codes (
    id              uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id         uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel         text        NOT NULL REFERENCES messenger_channels(kind) ON DELETE CASCADE,
    code_hash       text        NOT NULL UNIQUE,
    enable_assigned boolean     NOT NULL DEFAULT false,
    expires_at      timestamptz NOT NULL,
    used_at         timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS messenger_codes_user ON messenger_codes (user_id, channel);

CREATE TABLE IF NOT EXISTS messenger_prefs (
    user_id    uuid    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel    text    NOT NULL REFERENCES messenger_channels(kind) ON DELETE CASCADE,
    event_kind text    NOT NULL CHECK (event_kind IN ('assigned', 'alarm', 'due', 'reply')),
    enabled    boolean NOT NULL DEFAULT false,
    PRIMARY KEY (user_id, channel, event_kind)
);

CREATE TABLE IF NOT EXISTS messenger_outbox (
    id          uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    link_id     uuid        NOT NULL REFERENCES messenger_links(id) ON DELETE CASCADE,
    event_kind  text        NOT NULL,
    ref_type    text        NOT NULL DEFAULT '',
    ref_id      uuid,
    state       text        NOT NULL DEFAULT 'new' CHECK (state IN ('new', 'sent', 'gave_up', 'dropped')),
    attempts    int         NOT NULL DEFAULT 0,
    next_try_at timestamptz NOT NULL DEFAULT now(),
    ext_id      text        NOT NULL DEFAULT '',
    dedupe_key  text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    sent_at     timestamptz,
    last_error  text        NOT NULL DEFAULT '',
    UNIQUE (link_id, dedupe_key)
);
CREATE INDEX IF NOT EXISTS messenger_outbox_due ON messenger_outbox (next_try_at) WHERE state = 'new';
CREATE INDEX IF NOT EXISTS messenger_outbox_link ON messenger_outbox (link_id, created_at);

CREATE TABLE IF NOT EXISTS messenger_inbox (
    id         uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    channel    text        NOT NULL REFERENCES messenger_channels(kind) ON DELETE CASCADE,
    ext_id     text        NOT NULL,
    link_id    uuid        REFERENCES messenger_links(id) ON DELETE SET NULL,
    kind       text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (channel, ext_id)
);

CREATE TABLE IF NOT EXISTS messenger_log (
    id       bigserial   PRIMARY KEY,
    at       timestamptz NOT NULL DEFAULT now(),
    channel  text        NOT NULL DEFAULT '',
    event    text        NOT NULL,
    user_id  uuid        REFERENCES users(id) ON DELETE SET NULL,
    actor_id uuid        REFERENCES users(id) ON DELETE SET NULL,
    note     text        NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS messenger_log_at ON messenger_log (at);

INSERT INTO permissions (key, label, category) VALUES
    ('messenger.use',   'Messenger: eigene Kanäle koppeln und einstellen („Meine Kanäle“)',      'Messenger'),
    ('messenger.view',  'Messenger: Kopplungen, Protokoll und Zähler ansehen',                    'Messenger'),
    ('messenger.block', 'Messenger: Kopplungen sperren und freigeben',                            'Messenger'),
    ('messenger.setup', 'Messenger: Anbieter einrichten (Bot-Token, ein-/ausschalten)',           'Messenger'),
    ('messenger.admin', 'Messenger: Bereichsadministrator',                                       'Messenger')
ON CONFLICT (key) DO NOTHING;

-- „Meine Kanäle“ dürfen alle Rollen (auch Zeitarbeitskräfte), sonst könnten sie nicht koppeln.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE p.key = 'messenger.use'
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;

-- Die Rolle admin bekommt den ganzen Bereich (überall; die Stammabteilung gilt zur Laufzeit).
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key IN ('messenger.view', 'messenger.block', 'messenger.setup', 'messenger.admin')
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;
