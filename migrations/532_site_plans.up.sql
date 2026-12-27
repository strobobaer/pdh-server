-- Lageplan-Auswahl (0.82.459): je Anlage höchstens ein Plan (Bild in der Datenbank, damit Sicherung und Spiegelung
-- ihn erfassen), dazu höchstens ein Geländeplan ohne Anlage; Flächen in Anteilen des Bildes (0–1).
-- rev kommt aus einer Folge und wiederholt sich nie, auch nicht nach Entfernen und Neuanlegen: Wer mit einem
-- alten Stand speichert, bekommt eine Meldung.

CREATE SEQUENCE IF NOT EXISTS infra_plans_rev;

CREATE TABLE IF NOT EXISTS infra_plans (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE CASCADE,
    image             BYTEA NOT NULL,
    mime              TEXT NOT NULL CHECK (mime IN ('image/png', 'image/jpeg', 'image/webp')),
    width             INTEGER NOT NULL CHECK (width > 0),
    height            INTEGER NOT NULL CHECK (height > 0),
    rev               INTEGER NOT NULL DEFAULT nextval('infra_plans_rev'),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by        UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS infra_plans_node ON infra_plans (infrastructure_id) WHERE infrastructure_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS infra_plans_site ON infra_plans ((TRUE)) WHERE infrastructure_id IS NULL;

CREATE TABLE IF NOT EXISTS infra_plan_areas (
    id        UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    plan_id   UUID NOT NULL REFERENCES infra_plans(id) ON DELETE CASCADE,
    target_id UUID NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    points    JSONB NOT NULL,
    position  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS infra_plan_areas_plan ON infra_plan_areas (plan_id, position);
CREATE INDEX IF NOT EXISTS infra_plan_areas_target ON infra_plan_areas (target_id);
