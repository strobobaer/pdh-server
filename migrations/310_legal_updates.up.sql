-- Aktualisierung der Vorschriften (Entwurf 14.12.2026): Stand, Prüfart und Prüfergebnis je
-- Rechtsquelle, Vorschläge zum Übernehmen oder Verwerfen und das Verzeichnis der mit
-- PDH-Updates angebotenen Vorschriften. Kein neues Recht. Wiederholbar.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = current_schema() AND table_name = 'legal_sources' AND column_name = 'check_mode') THEN
        RETURN;
    END IF;

    ALTER TABLE legal_sources
        ADD COLUMN edition         TEXT NOT NULL DEFAULT '',        -- Ausgabe bzw. Stand laut Quelle
        ADD COLUMN check_url       TEXT NOT NULL DEFAULT '',        -- Prüfadresse (leer = Link)
        ADD COLUMN check_mode      TEXT NOT NULL DEFAULT 'manual' CHECK (check_mode IN ('auto', 'manual')),
        ADD COLUMN interval_months INT  NOT NULL DEFAULT 12 CHECK (interval_months BETWEEN 1 AND 120),
        ADD COLUMN responsible_id  UUID REFERENCES users(id) ON DELETE SET NULL,
        ADD COLUMN checked_at      TIMESTAMPTZ,                     -- zuletzt erfolgreich geprüft
        ADD COLUMN tried_at        TIMESTAMPTZ,                     -- zuletzt versucht (automatisch)
        ADD COLUMN failed_since    TIMESTAMPTZ,                     -- seit wann nicht prüfbar
        ADD COLUMN seen_state      TEXT NOT NULL DEFAULT '',        -- zuletzt bestätigter Stand der amtlichen Quelle
        ADD COLUMN reminded_on     DATE,                            -- Fälligkeit, für die schon erinnert wurde
        ADD COLUMN hand_edited     BOOLEAN NOT NULL DEFAULT FALSE,  -- von Hand geändert: Updates überschreiben nichts
        ADD COLUMN replaced_by     UUID REFERENCES legal_sources(id) ON DELETE SET NULL;

    UPDATE legal_sources SET hand_edited = TRUE WHERE updated_by IS NOT NULL;

    -- Quellen bei gesetze-im-internet.de prüft das PDH monatlich selbst, alles andere bleibt von Hand.
    UPDATE legal_sources SET check_mode = 'auto', check_url = url, interval_months = 1
     WHERE url ~ '^https://www\.gesetze-im-internet\.de/[a-z0-9_-]+/';
END $$;

CREATE TABLE IF NOT EXISTS legal_proposals (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    source_id   UUID REFERENCES legal_sources(id) ON DELETE CASCADE, -- NULL bei neuer Vorschrift
    source_key  TEXT NOT NULL DEFAULT '',                            -- Schlüssel der mitgelieferten Vorschrift
    kind        TEXT NOT NULL CHECK (kind IN ('change', 'new', 'replaced')),
    origin      TEXT NOT NULL CHECK (origin IN ('check', 'update')), -- Prüfung der Quelle oder PDH-Update
    title       TEXT NOT NULL,
    old_state   TEXT NOT NULL DEFAULT '',
    new_state   TEXT NOT NULL DEFAULT '',
    link        TEXT NOT NULL DEFAULT '',
    data        JSONB NOT NULL DEFAULT '{}'::jsonb,
    found_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'accepted', 'rejected', 'superseded')),
    decided_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    decided_at  TIMESTAMPTZ,
    notified_at TIMESTAMPTZ
);

-- je Quelle und Herkunft höchstens ein offener Vorschlag
CREATE UNIQUE INDEX IF NOT EXISTS legal_proposals_open_source ON legal_proposals (source_id, origin)
    WHERE status = 'open' AND source_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS legal_proposals_open_key ON legal_proposals (source_key)
    WHERE status = 'open' AND source_id IS NULL;

-- Was mit PDH-Updates schon angeboten wurde: Verworfenes und Gelöschtes kommt nicht wieder.
CREATE TABLE IF NOT EXISTS legal_shipped (
    key        TEXT PRIMARY KEY,
    rev        INT NOT NULL,
    offered_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
