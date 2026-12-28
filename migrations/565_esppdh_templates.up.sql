-- ESPPDH-Vorlagen, Etappe 1: Geräte aus einer Vorlage, Grenzwerte mit Ampel und zuschaltbare Meldung.
-- Die Vorlagen selbst liegen als geprüfte Dateien im Programm (internal/modules/esppdh/templates).
ALTER TABLE esppdh_devices
    -- Vorlage und ihre Fassung beim Anlegen; leer = ohne Vorlage angelegt
    ADD COLUMN IF NOT EXISTS template_key     TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS template_version INT  NOT NULL DEFAULT 0,
    -- Angaben aus dem Schritt „Angaben“ (nie Kennwörter)
    ADD COLUMN IF NOT EXISTS template_params  JSONB NOT NULL DEFAULT '{}',
    -- Grenzen des Hauptwerts (Stückzahl: Stück je Stunde); leer = keine Grenze
    ADD COLUMN IF NOT EXISTS limit_min        DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS limit_max        DOUBLE PRECISION,
    -- „Meldung bei Grenzwert“: ab Werk aus; wer sie eingeschaltet hat
    ADD COLUMN IF NOT EXISTS limit_notify     BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS limit_notify_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    -- Merker der Meldung: '' = in Toleranz, 'out' = außerhalb, noch nicht gemeldet, 'sent' = gemeldet
    ADD COLUMN IF NOT EXISTS limit_state      TEXT NOT NULL DEFAULT '' CHECK (limit_state IN ('', 'out', 'sent')),
    ADD COLUMN IF NOT EXISTS limit_sent_at    TIMESTAMPTZ,
    -- Hinweis „Elektrische Gefahr“ bestätigt: wer und wann
    ADD COLUMN IF NOT EXISTS safety_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS safety_at        TIMESTAMPTZ,
    -- Inbetriebnahme: „Wert ist plausibel“ bestätigt
    ADD COLUMN IF NOT EXISTS checked_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS checked_at       TIMESTAMPTZ,
    -- einmalige Kennung des Assistenten: doppeltes Absenden legt kein zweites Gerät an
    ADD COLUMN IF NOT EXISTS create_token     UUID;
CREATE UNIQUE INDEX IF NOT EXISTS esppdh_devices_create_token_idx ON esppdh_devices (create_token) WHERE create_token IS NOT NULL;

-- Zuordnungen (auch berechnete Werte) und Messstellen, die eine Vorlage angelegt hat, verweisen auf ihr
-- Gerät. Wird das Gerät gelöscht, bleiben sie samt Verlauf stehen.
ALTER TABLE import_mappings ADD COLUMN IF NOT EXISTS esppdh_device_id UUID REFERENCES esppdh_devices(id) ON DELETE SET NULL;
ALTER TABLE energy_meters   ADD COLUMN IF NOT EXISTS esppdh_device_id UUID REFERENCES esppdh_devices(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS import_mappings_esppdh_idx ON import_mappings (esppdh_device_id) WHERE esppdh_device_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS energy_meters_esppdh_idx ON energy_meters (esppdh_device_id) WHERE esppdh_device_id IS NOT NULL;
