-- Zugang für Cloudflare-Geräte (warp.go): eigenes Recht zum Ein- und Ausschalten und zum Zulassen von Personen, ab Werk nur für
-- die Rolle Administrator. Ansehen darf die Seite, wer „Netzwerk“ hat. Wiederholbar: Vergeben wird nur beim ersten Anlegen, ein
-- erneuter Lauf gibt Entzogenes nicht zurück.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM permissions WHERE key = 'system.warp') THEN
        RETURN;
    END IF;

    INSERT INTO permissions (key, label, category)
    VALUES ('system.warp', 'Cloudflare-Geräte: Zugang für Handys und PCs schalten, Personen zulassen',
            COALESCE((SELECT category FROM permissions WHERE key = 'system.ssh'), 'System'));

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
     WHERE r.key = 'admin' AND p.key = 'system.warp'
    ON CONFLICT DO NOTHING;
END $$;
