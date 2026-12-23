-- 449_department_dashboards.up.sql
-- Dashboards der Abteilungen (0.82.364): Ein Dashboard gehört einer Abteilung und besteht aus Widgets wie die
-- Startseite (Widget-Raster, internal/web/dept_dashboards.go). Es lässt sich als Baustein „Dashboard“ in einen
-- Leitstand legen (leitstand_boards.go) und unter /dashboards/<Kennung> öffnen.
--
--   department_dashboards   Name, Abteilung, Widgets (JSON wie users.dashboard_widgets)
--
-- Rechte: keine neuen. Anlegen, ändern und löschen darf, wer „Leitstand verwalten“ (leitstand.manage) in der Abteilung
-- des Dashboards hat; sehen darf es, wer in der Abteilung (oder darunter) arbeitet oder dort „Leitstand verwalten“ hat.
-- Neu hinzugefügt – nichts ändert sich für bestehende Leitstände und Startseiten.

CREATE TABLE IF NOT EXISTS department_dashboards (
    id            uuid        PRIMARY KEY DEFAULT pdh_uuid_v7(),
    department_id uuid        NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
    name          text        NOT NULL CHECK (name <> '' AND char_length(name) <= 80),
    widgets       jsonb       NOT NULL DEFAULT '[]'::jsonb,
    created_by    uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (department_id, name)
);

CREATE INDEX IF NOT EXISTS department_dashboards_dept_idx ON department_dashboards (department_id);
