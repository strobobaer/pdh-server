-- Bereich „Betriebsmittel“ (0.82.457): Anzeigerecht des Bereichs, Ansehen der Seiten und
-- Bereichsadministrator. Niemand verliert etwas: Die neuen Rechte bekommt, wer heute das
-- jeweilige Vorbild hat – Rollen und Einzelrechte, je in derselben Abteilung; ein Einzelverbot
-- am Vorbild gilt auch für das neue Recht.
--   bereich.anlagen      -> bereich.betriebsmittel
--   infrastructure.view  -> equipment.view
--   infrastructure.admin -> equipment.admin
-- Vergeben wird nur beim ersten Anlegen: ein erneuter Lauf gibt Entzogenes nicht zurück.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM permissions WHERE key = 'equipment.view') THEN
        RETURN;
    END IF;

    INSERT INTO permissions (key, label, category) VALUES
        ('bereich.betriebsmittel', 'Bereich Betriebsmittel anzeigen', 'Bereiche (nur Anzeige)'),
        ('equipment.view',  'Betriebsmittel ansehen (Geräte, Fahrzeuge, Prüffristen)', 'Infrastruktur & Anlagen'),
        ('equipment.admin', 'Betriebsmittel: Administrator', 'Infrastruktur & Anlagen')
    ON CONFLICT (key) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT rp.role_id, neu.id, rp.department_id
      FROM (VALUES ('bereich.anlagen', 'bereich.betriebsmittel'),
                   ('infrastructure.view', 'equipment.view'),
                   ('infrastructure.admin', 'equipment.admin')) AS m(old_key, new_key)
      JOIN permissions alt ON alt.key = m.old_key
      JOIN permissions neu ON neu.key = m.new_key
      JOIN role_permissions rp ON rp.permission_id = alt.id
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT up.user_id, neu.id, up.granted, up.department_id
      FROM (VALUES ('bereich.anlagen', 'bereich.betriebsmittel'),
                   ('infrastructure.view', 'equipment.view'),
                   ('infrastructure.admin', 'equipment.admin')) AS m(old_key, new_key)
      JOIN permissions alt ON alt.key = m.old_key
      JOIN permissions neu ON neu.key = m.new_key
      JOIN user_permissions up ON up.permission_id = alt.id
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;
