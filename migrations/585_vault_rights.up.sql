-- 585_vault_rights.up.sql
-- Kennwort-Tresor: Rechte. „vault.use“ hat ab Werk niemand (neue Funktion, wird bewusst vergeben);
-- Ansehen, Verwalten und Bereichsadministrator bekommt nur die Rolle Administrator. Wiederholbar: Vergeben wird nur
-- beim ersten Anlegen, ein erneuter Lauf gibt Entzogenes nicht zurück.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM permissions WHERE key = 'vault.admin') THEN
        RETURN;
    END IF;

    INSERT INTO permissions (key, label, category) VALUES
        ('vault.use',    'Kennwort-Tresor: eigenen Zugang nutzen', 'Dienste'),
        ('vault.view',   'Kennwort-Tresor: Zustand ansehen', 'Dienste'),
        ('vault.manage', 'Kennwort-Tresor: Zugänge der Personen verwalten', 'Dienste'),
        ('vault.admin',  'Kennwort-Tresor: Bereichsadministrator (einrichten, aktualisieren, sichern, abschalten)', 'Dienste')
    ON CONFLICT (key) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
     WHERE r.key = 'admin' AND p.key IN ('vault.view', 'vault.manage', 'vault.admin')
    ON CONFLICT DO NOTHING;
END $$;
