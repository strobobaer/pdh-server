-- 320_label_templates.up.sql
-- Zentraler Etiketten-Designer (Entwurf 14.12.2026): Vorlagen für Lagerplatz-, Anlagen- und
-- IT-Etiketten sowie Kanban-Karten, das Recht labels.design und die Übernahme der bisher je
-- Etikettengröße gespeicherten Layouts. Die alten Einträge in app_settings bleiben als Rückfall
-- stehen. Wiederholbar: Übernahme und Rechtevergabe laufen nur, wenn die Tabelle neu entsteht.
DO $$
DECLARE
    r        RECORD;
    s        RECORD;
    elements JSONB;
BEGIN
    IF to_regclass('label_templates') IS NOT NULL THEN
        RETURN;
    END IF;

    CREATE TABLE label_templates (
        id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
        kind         TEXT NOT NULL CHECK (kind IN ('part', 'asset', 'it', 'kanban')),
        name         TEXT NOT NULL CHECK (name <> ''),
        size_key     TEXT NOT NULL DEFAULT '',            -- festes Format ('' = eigene Größe)
        width_mm     NUMERIC(6,1) NOT NULL CHECK (width_mm BETWEEN 20 AND 210),
        height_mm    NUMERIC(6,1) NOT NULL CHECK (height_mm BETWEEN 10 AND 297),
        elements     JSONB NOT NULL DEFAULT '[]'::jsonb,
        is_default   BOOLEAN NOT NULL DEFAULT FALSE,      -- Standardvorlage der Art
        size_default BOOLEAN NOT NULL DEFAULT FALSE,      -- Vorgabe der Art für diese Größe (Übernahme)
        created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
        updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
        updated_by   UUID REFERENCES users(id) ON DELETE SET NULL
    );
    CREATE UNIQUE INDEX label_templates_name ON label_templates (kind, lower(name));
    CREATE UNIQUE INDEX label_templates_default ON label_templates (kind) WHERE is_default;
    CREATE UNIQUE INDEX label_templates_size_default ON label_templates (kind, size_key) WHERE size_default;

    -- ── gespeicherte Lagerplatz-Layouts werden Vorlagen „Eigene <Größe>“ ──
    FOR s IN
        SELECT * FROM (VALUES
            ('62x29',     'Brother QL 62 × 29 mm',          62.0,  29.0),
            ('62x50',     'Brother QL 62 × 50 mm',          62.0,  50.0),
            ('54x25',     'Dymo 54 × 25 mm (11352)',        54.0,  25.0),
            ('57x32',     'Dymo 57 × 32 mm (11354)',        57.0,  32.0),
            ('89x36',     'Dymo 89 × 36 mm (99012)',        89.0,  36.0),
            ('100x50',    'Thermo 100 × 50 mm',            100.0,  50.0),
            ('a4-70x37',  'A4-Bogen 3 × 8 (70 × 37 mm)',    70.0,  37.0),
            ('a4-105x42', 'A4-Bogen 2 × 7 (105 × 42,3 mm)', 105.0, 42.3),
            ('a4-70x42',  'A4-Bogen 3 × 7 (70 × 42,3 mm)',  70.0,  42.3)
        ) AS v(key, label, w, h)
    LOOP
        FOR r IN SELECT value FROM app_settings WHERE key = 'label_layout:' || s.key AND value <> '' LOOP
            BEGIN
                elements := r.value::jsonb -> 'elements';
            EXCEPTION WHEN others THEN
                elements := NULL; -- unlesbar: wurde auch bisher nicht verwendet
            END;
            IF elements IS NOT NULL AND jsonb_typeof(elements) = 'array' THEN
                INSERT INTO label_templates (kind, name, size_key, width_mm, height_mm, elements, size_default)
                VALUES ('part', 'Eigene ' || s.label, s.key, s.w, s.h, elements, TRUE);
            END IF;
        END LOOP;
    END LOOP;

    -- ── Recht: wer bisher gestalten durfte (inventory.edit oder printers.manage), auch nur in einer
    -- Abteilung, bekommt labels.design; Vorlagen gelten für alle, darum ohne Abteilung ──
    INSERT INTO permissions (key, label, category)
    VALUES ('labels.design', 'Etiketten: Vorlagen gestalten', 'Drucker')
    ON CONFLICT (key) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT DISTINCT rp.role_id, n.id
      FROM role_permissions rp
      JOIN permissions o ON o.id = rp.permission_id AND o.key IN ('inventory.edit', 'inventory.admin', 'printers.manage')
     CROSS JOIN permissions n
     WHERE n.key = 'labels.design'
    ON CONFLICT DO NOTHING;

    -- Einzelrechte je Person: die bisherige Regel nachrechnen (Verbot vor Rolle; das
    -- Bereichsadministrator-Recht schließt inventory.edit ein, außer inventory.edit ist verboten)
    -- und nur dort eine Abweichung eintragen, wo die Rolle allein etwas anderes ergäbe.
    INSERT INTO user_permissions (user_id, permission_id, granted)
    WITH role_has AS (
        SELECT u.id AS user_id, p.key
          FROM users u
          JOIN roles ro ON ro.key = u.role
          JOIN role_permissions rp ON rp.role_id = ro.id
          JOIN permissions p ON p.id = rp.permission_id
         WHERE p.key IN ('inventory.edit', 'inventory.admin', 'printers.manage', 'labels.design')
    ), own AS (
        SELECT up.user_id, p.key, up.granted
          FROM user_permissions up
          JOIN permissions p ON p.id = up.permission_id
         WHERE p.key IN ('inventory.edit', 'inventory.admin', 'printers.manage')
    ), people AS (
        SELECT DISTINCT user_id FROM own
    ), eff AS (
        SELECT q.user_id,
               COALESCE((SELECT granted FROM own WHERE own.user_id = q.user_id AND own.key = 'inventory.edit'),
                        EXISTS (SELECT 1 FROM role_has h WHERE h.user_id = q.user_id AND h.key = 'inventory.edit')
                        OR COALESCE((SELECT granted FROM own WHERE own.user_id = q.user_id AND own.key = 'inventory.admin'),
                                    EXISTS (SELECT 1 FROM role_has h WHERE h.user_id = q.user_id AND h.key = 'inventory.admin')))
            OR COALESCE((SELECT granted FROM own WHERE own.user_id = q.user_id AND own.key = 'printers.manage'),
                        EXISTS (SELECT 1 FROM role_has h WHERE h.user_id = q.user_id AND h.key = 'printers.manage')) AS may,
               EXISTS (SELECT 1 FROM role_has h WHERE h.user_id = q.user_id AND h.key = 'labels.design') AS by_role
          FROM people q
    )
    SELECT eff.user_id, p.id, eff.may
      FROM eff
     CROSS JOIN permissions p
     WHERE p.key = 'labels.design' AND eff.may <> eff.by_role
    ON CONFLICT DO NOTHING;
END $$;
