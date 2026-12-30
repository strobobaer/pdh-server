-- 660_vault_people.up.sql
-- Kennwort-Tresor, Etappe 3: wer welches Konto im Tresor hat. Keine Kennwörter und keine Schlüssel. Wiederholbar.
-- person_id bleibt die Kennung der Person, auch wenn ihr PDH-Konto gelöscht ist (user_id ist dann leer): Das Konto im
-- Tresor muss dann noch gesperrt werden.

CREATE TABLE IF NOT EXISTS vault_people (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    person_id   UUID NOT NULL UNIQUE,
    user_id     UUID UNIQUE REFERENCES users(id) ON DELETE SET NULL,
    name        TEXT NOT NULL DEFAULT '',
    consent_at  TIMESTAMPTZ,                 -- Aufklärung bestätigt …
    consent_rev TEXT NOT NULL DEFAULT '',    -- … in dieser Textfassung
    account_id  TEXT UNIQUE,                 -- Konto im Tresor
    origin      TEXT NOT NULL DEFAULT '' CHECK (origin IN ('', 'eingeladen', 'zugeordnet')),
    email       TEXT NOT NULL DEFAULT '',    -- Adresse im Tresor bzw. der Einladung
    invited_at  TIMESTAMPTZ,                 -- vor dem Senden gemerkt
    member_seen BOOLEAN NOT NULL DEFAULT false,
    revoked     TEXT NOT NULL DEFAULT '' CHECK (revoked IN ('', 'pdh', '2fa', 'hand')),
    lock_since  TIMESTAMPTZ,                 -- seit wann das Konto zu sperren ist
    locked_at   TIMESTAMPTZ,
    lock_reason TEXT NOT NULL DEFAULT '',
    task_open   BOOLEAN NOT NULL DEFAULT false, -- Aufgabe „Gemeinsame Kennwörter ändern“ steht noch aus
    reminded_at TIMESTAMPTZ,                 -- Erinnerung nach 90 Tagen
    dept_id     UUID REFERENCES departments(id) ON DELETE SET NULL, -- zuletzt abgeglichene Abteilung
    dept_name   TEXT NOT NULL DEFAULT '',
    notes       TEXT[] NOT NULL DEFAULT '{}',
    error       TEXT NOT NULL DEFAULT '',
    -- zuletzt gemessener Stand im Tresor
    enabled     BOOLEAN,
    registered  BOOLEAN,
    twofa       BOOLEAN,
    recovery    BOOLEAN,
    app         BOOLEAN,
    status      INTEGER,
    role        INTEGER,
    last_active TIMESTAMPTZ,
    seen_at     TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS vault_people_dept_idx ON vault_people (dept_id);
