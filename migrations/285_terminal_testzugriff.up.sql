-- 285_terminal_testzugriff.up.sql
-- Terminal per Direktlink ausprobieren (Testansicht): Schalter je Terminal (Vorgabe aus) und das Recht,
-- ein Terminal zum Testen zu öffnen. Das Recht gilt nur überall; anfangs haben es alle Rollen außer der
-- internen Rolle „bildschirmschoner“, die nie ein Recht bekommt.
ALTER TABLE terminal_settings ADD COLUMN IF NOT EXISTS test_link BOOLEAN NOT NULL DEFAULT false;

INSERT INTO permissions (key, label, category) VALUES ('terminal.test', 'Terminal zum Testen öffnen', 'Infrastruktur & Anlagen') ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r CROSS JOIN permissions p WHERE p.key = 'terminal.test' AND r.key <> 'bildschirmschoner' ON CONFLICT DO NOTHING;
