-- SSH-Zugang über Cloudflare (Server-Einstellungen → Cloudflare-Tunnel, Karte „SSH-Zugang über Cloudflare“):
-- Recht system.ssh. Es gilt nur überall (der Zugang betrifft den ganzen Server) und geht nur an die Rolle
-- admin – niemand hatte diese Funktion bisher, also verliert auch niemand etwas. Wiederholbar.

INSERT INTO permissions (key, label, category)
VALUES ('system.ssh', 'SSH-Zugang über Cloudflare freischalten und beenden', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'system.ssh' AND r.key = 'admin'
ON CONFLICT DO NOTHING;
