-- ESPPDH-Vorlagen, Etappe 4: eigene Vorlagen. Jede baut auf einer mitgelieferten auf (internal/modules/esppdh/own.go);
-- gespeichert ist nur, was sie ergänzt. Freigegebene Fassungen sind unveränderlich, ein Gerät behält seine Fassung.
CREATE TABLE IF NOT EXISTS esppdh_templates (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    key        TEXT NOT NULL UNIQUE CHECK (key ~ '^eigene-[0-9a-f]{12}$'),
    draft      JSONB,                            -- NULL = kein offener Entwurf
    rev        INT NOT NULL DEFAULT 1,           -- Stand; steigt mit jeder Änderung
    version    INT NOT NULL DEFAULT 0,           -- letzte freigegebene Fassung, 0 = noch keine
    retired_at TIMESTAMPTZ,                      -- zurückgezogen: steht nicht mehr im Assistenten
    by_copilot BOOLEAN NOT NULL DEFAULT FALSE,   -- der Entwurf stammt aus einem Vorschlag des Copiloten
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (draft IS NOT NULL OR version > 0)
);

CREATE TABLE IF NOT EXISTS esppdh_template_versions (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    template_id UUID NOT NULL REFERENCES esppdh_templates(id) ON DELETE RESTRICT,
    version     INT NOT NULL CHECK (version > 0),
    body        JSONB NOT NULL,
    released_by UUID REFERENCES users(id) ON DELETE SET NULL,
    released_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (template_id, version)
);

-- Geändert wird eine freigegebene Fassung nie; nur die Person darf entfallen, wenn ihr Konto gelöscht wird.
CREATE OR REPLACE FUNCTION esppdh_template_versions_frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.released_by IS NULL AND to_jsonb(NEW) - 'released_by' = to_jsonb(OLD) - 'released_by' THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'Freigegebene Vorlagen lassen sich nicht ändern – bitte eine neue Fassung freigeben.';
END $$;
DROP TRIGGER IF EXISTS esppdh_template_versions_frozen ON esppdh_template_versions;
CREATE TRIGGER esppdh_template_versions_frozen BEFORE UPDATE ON esppdh_template_versions
    FOR EACH ROW EXECUTE FUNCTION esppdh_template_versions_frozen();

INSERT INTO permissions (key, label, category) VALUES
    ('esppdh.templates', 'ESPPDH: Vorlagen anlegen und freigeben', 'Daten & Schnittstellen')
ON CONFLICT (key) DO NOTHING;

-- Zuerst die Bereichsadministratoren (esppdh.admin), in derselben Abteilung. Wo das Recht überall gilt, geht das vor.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (rp.role_id) rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'esppdh.admin'
  CROSS JOIN permissions p
 WHERE p.key = 'esppdh.templates'
 ORDER BY rp.role_id, rp.department_id NULLS FIRST
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
 WHERE EXCLUDED.department_id IS NULL;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (up.user_id) up.user_id, p.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'esppdh.admin'
  CROSS JOIN permissions p
 WHERE p.key = 'esppdh.templates' AND up.granted
 ORDER BY up.user_id, up.department_id NULLS FIRST
ON CONFLICT (user_id, permission_id) DO UPDATE SET department_id = NULL
 WHERE EXCLUDED.department_id IS NULL;

-- Wem esppdh.admin einzeln verboten ist, dem bleibt auch esppdh.templates verboten.
INSERT INTO user_permissions (user_id, permission_id, granted)
SELECT DISTINCT up.user_id, p.id, false
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'esppdh.admin'
  CROSS JOIN permissions p
 WHERE p.key = 'esppdh.templates' AND NOT up.granted
ON CONFLICT (user_id, permission_id) DO NOTHING;
