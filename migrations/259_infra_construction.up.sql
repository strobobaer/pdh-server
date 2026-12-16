-- 259_infra_construction.up.sql
--
-- Projektmodus B1 (vorläufig 0.82.117, Entwurf 2026-12-05-projektmodus-pflichtenhefte,
-- Abschnitt 4.1 und 4.2; Plan 2026-12-05-projektmodus-b1): Anlagen im Bau.
--
-- Eine Anlage kann ein Projekt als Kennzeichen tragen („im Bau“). Alles unter ihr
-- gilt ebenfalls als im Bau; Zugang haben dann nur die Mitglieder des Projekts
-- (und wer das Sonderrecht hat). Diese Migration legt nur Datenmodell und Rechte an;
-- die Wirkung kommt mit den folgenden Aufgaben von B1.
--
-- Entscheidungen des Entwurfs (4.3):
--   1  Der oberste Knoten im Bau bleibt als Hinweis im Baum sichtbar (ausgegraut),
--      alles darunter ist für Nicht-Mitglieder verborgen.
--   2  Das Kennzeichen sitzt an der Anlage, nicht an Vorgängen; ein Projekt darf
--      mehrere Anlagen im Bau haben.
--   3  Verschachtelte Anlagen im Bau gibt es nicht (Auslöser unten): so ist der
--      „oberste Knoten“ eindeutig.
-- Antworten des Anwenders vom 05.12.2026: Projektmitglieder sofort mit B1 sichtbar;
-- IT-Geräte und Messstellen „sichtbar mit Fachrecht“; Mitglied entfernt – Zuweisung
-- bleibt, Hinweis an die Projektleitung; Prüfung am Testverbund mit Vorschau-Schalter.
-- Der Schalter zum Einschalten bleibt bis B2 verborgen (PDH_CONSTRUCTION_PREVIEW=1).
--
-- Nur hinzufügend: ohne Kennzeichen verhält sich alles wie bisher; ältere Server
-- ignorieren Spalten, Tabelle und Sichten. Niemand verliert ein Recht.

-- 1. Kennzeichen an der Anlage
ALTER TABLE infrastructure ADD COLUMN IF NOT EXISTS construction_project_id UUID REFERENCES projects(id) ON DELETE RESTRICT;
ALTER TABLE infrastructure ADD COLUMN IF NOT EXISTS construction_since TIMESTAMPTZ;
ALTER TABLE infrastructure ADD COLUMN IF NOT EXISTS construction_by UUID REFERENCES users(id) ON DELETE SET NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'infrastructure_construction_pair') THEN
        ALTER TABLE infrastructure ADD CONSTRAINT infrastructure_construction_pair
            CHECK ((construction_project_id IS NULL) = (construction_since IS NULL));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_infrastructure_construction
    ON infrastructure (construction_project_id) WHERE construction_project_id IS NOT NULL;

-- 2. Projektmitglieder
CREATE TABLE IF NOT EXISTS project_members (
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    added_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    added_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_project_members_user ON project_members (user_id);

-- Personen eines Projekts: Mitgliederliste, verantwortlich, zugewiesen, angelegt und
-- Mitglieder der zugewiesenen Gruppe – jede Person genau einmal
CREATE OR REPLACE VIEW project_people AS
SELECT project_id, user_id FROM project_members
UNION
SELECT id, responsible_to FROM projects WHERE responsible_to IS NOT NULL
UNION
SELECT id, assigned_to FROM projects WHERE assigned_to IS NOT NULL
UNION
SELECT id, created_by FROM projects WHERE created_by IS NOT NULL
UNION
SELECT p.id, gm.user_id
  FROM projects p
  JOIN user_group_members gm ON gm.group_id = p.assigned_group_id;

-- 3. Wirksames Kennzeichen je Anlage: der nächste Knoten (selbst oder darüber) mit Projekt.
-- root_id ist dieser Knoten (der oberste Knoten im Bau).
CREATE OR REPLACE VIEW infrastructure_construction AS
WITH RECURSIVE chain AS (
    SELECT i.id, i.id AS node_id, i.construction_project_id, i.parent_id, 0 AS depth
      FROM infrastructure i
    UNION ALL
    SELECT c.id, p.id, p.construction_project_id, p.parent_id, c.depth + 1
      FROM chain c JOIN infrastructure p ON p.id = c.parent_id
     WHERE c.construction_project_id IS NULL AND c.depth < 50
)
SELECT DISTINCT ON (id) id AS infrastructure_id, construction_project_id AS project_id, node_id AS root_id
  FROM chain
 WHERE construction_project_id IS NOT NULL
 ORDER BY id, depth;

-- 4. Keine verschachtelten Anlagen im Bau (auch nicht desselben Projekts)
CREATE OR REPLACE FUNCTION pdh_infra_construction_check() RETURNS trigger AS $$
DECLARE
    marked_here boolean;
BEGIN
    -- Gibt es im Teilbaum unter dieser Anlage ein Kennzeichen?
    marked_here := EXISTS (
        WITH RECURSIVE sub AS (
            SELECT c.id, c.construction_project_id, 1 AS depth FROM infrastructure c WHERE c.parent_id = NEW.id
            UNION ALL
            SELECT c.id, c.construction_project_id, s.depth + 1
              FROM sub s JOIN infrastructure c ON c.parent_id = s.id WHERE s.depth < 50
        )
        SELECT 1 FROM sub WHERE construction_project_id IS NOT NULL
    );
    -- Mit eigenem Kennzeichen darf darunter keines sein
    IF NEW.construction_project_id IS NOT NULL AND marked_here THEN
        RAISE EXCEPTION 'Anlage im Bau: Darüber oder darunter ist schon eine Anlage im Bau.';
    END IF;
    -- Mit eigenem Kennzeichen oder Kennzeichen darunter darf darüber keines sein
    IF (NEW.construction_project_id IS NOT NULL OR marked_here) AND NEW.parent_id IS NOT NULL THEN
        IF EXISTS (
            WITH RECURSIVE up AS (
                SELECT a.id, a.construction_project_id, a.parent_id, 1 AS depth FROM infrastructure a WHERE a.id = NEW.parent_id
                UNION ALL
                SELECT a.id, a.construction_project_id, a.parent_id, u.depth + 1
                  FROM up u JOIN infrastructure a ON a.id = u.parent_id WHERE u.depth < 50
            )
            SELECT 1 FROM up WHERE construction_project_id IS NOT NULL
        ) THEN
            RAISE EXCEPTION 'Anlage im Bau: Darüber oder darunter ist schon eine Anlage im Bau.';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_infra_construction_check ON infrastructure;
CREATE TRIGGER trg_infra_construction_check
    BEFORE INSERT OR UPDATE OF construction_project_id, parent_id ON infrastructure
    FOR EACH ROW EXECUTE FUNCTION pdh_infra_construction_check();

-- 5. Rechte (Vergabe zunächst nur an die Rolle admin, überall)
INSERT INTO permissions (key, label, category) VALUES
    ('infrastructure.construction', 'Anlagen im Bau – Sonderrecht (ohne Mitgliedschaft ansehen und bearbeiten, Projektmodus schalten, Mitglieder pflegen)', 'Infrastruktur & Anlagen'),
    ('infrastructure.invest',       'Investitionen: Anlagen im Bau als Mitglied abteilungsübergreifend bearbeiten', 'Infrastruktur & Anlagen')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin'
   AND p.key IN ('infrastructure.construction', 'infrastructure.invest')
ON CONFLICT (role_id, permission_id) DO NOTHING;
