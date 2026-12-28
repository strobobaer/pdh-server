-- Bereich „Werkzeuge“ (0.82.484): Anzeigerecht des Bereichs und die Rechte des Werkzeugarchivs.
-- Niemand verliert etwas: Die neuen Rechte bekommt, wer heute das jeweilige Vorbild hat – Rollen und
-- Einzelrechte, je in derselben Abteilung; ein Einzelverbot am Vorbild gilt auch für das neue Recht.
--   bereich.anlagen      -> bereich.werkzeuge
--   infrastructure.view  -> tooling.view
--   infrastructure.edit  -> tooling.change, tooling.sharpen, tooling.retire, tooling.edit
--   infrastructure.admin -> tooling.admin
-- Vergeben wird nur beim ersten Anlegen: ein erneuter Lauf gibt Entzogenes nicht zurück.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM permissions WHERE key = 'tooling.view') THEN
        RETURN;
    END IF;

    INSERT INTO permissions (key, label, category) VALUES
        ('bereich.werkzeuge', 'Bereich Werkzeuge anzeigen', 'Bereiche (nur Anzeige)'),
        ('tooling.view',    'Werkzeuge: ansehen (Akten, Einsatzstellen)', 'Werkzeuge'),
        ('tooling.change',  'Werkzeuge: Wechsel buchen', 'Werkzeuge'),
        ('tooling.sharpen', 'Werkzeuge: Schärfen buchen', 'Werkzeuge'),
        ('tooling.retire',  'Werkzeuge: ausmustern', 'Werkzeuge'),
        ('tooling.edit',    'Werkzeuge: anlegen und pflegen (auch Arten, Gründe, Einsatzstellen)', 'Werkzeuge'),
        ('tooling.admin',   'Werkzeuge: Bereichsadministrator (Ausmusterung zurücknehmen, endgültig löschen)', 'Werkzeuge')
    ON CONFLICT (key) DO NOTHING;

    CREATE TEMP TABLE tooling_rights_map (old_key text, new_key text) ON COMMIT DROP;
    INSERT INTO tooling_rights_map VALUES
        ('bereich.anlagen', 'bereich.werkzeuge'), ('infrastructure.view', 'tooling.view'),
        ('infrastructure.edit', 'tooling.change'), ('infrastructure.edit', 'tooling.sharpen'),
        ('infrastructure.edit', 'tooling.retire'), ('infrastructure.edit', 'tooling.edit'),
        ('infrastructure.admin', 'tooling.admin');

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT rp.role_id, neu.id, rp.department_id
      FROM tooling_rights_map m
      JOIN permissions alt ON alt.key = m.old_key
      JOIN permissions neu ON neu.key = m.new_key
      JOIN role_permissions rp ON rp.permission_id = alt.id
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT up.user_id, neu.id, up.granted, up.department_id
      FROM tooling_rights_map m
      JOIN permissions alt ON alt.key = m.old_key
      JOIN permissions neu ON neu.key = m.new_key
      JOIN user_permissions up ON up.permission_id = alt.id
    ON CONFLICT (user_id, permission_id) DO NOTHING;

    DROP TABLE tooling_rights_map;
END $$;
