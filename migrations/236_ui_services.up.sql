-- 236_ui_services.up.sql
-- Dienste im Mittelrahmen (0.90.0 Entwurf 5.5/10.5, 0.82.90): Zusatzdienste wie Grafana
-- oder Nextcloud erscheinen im Bereich „Dienste“ im mittleren Feld des PDH-Rahmens.
-- Ein Dienst ist ein Eintrag mit Name, Adresse (https oder eigener Pfad „/…“), Symbol,
-- „einbetten“ (sonst nur in neuem Fenster) und optional den Rollen, die ihn sehen
-- (leer = alle mit services.view). Das PDH lädt die Adresse nur im Browser (iframe);
-- der Server ruft nie fremde Adressen ab.
--
-- Rechte: services.view (Bereich sehen) bekommen alle Rollen – den Nextcloud-Eintrag
-- sahen bisher alle; services.admin (Dienste anlegen, ändern, löschen;
-- Bereichsadministrator) die Rollen mit systemweiter Rollenverwaltung. Niemand verliert
-- einen Zugang. Nur hinzufügend.

CREATE TABLE IF NOT EXISTS ui_services (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name       varchar(80)   NOT NULL,
    url        varchar(2000) NOT NULL,
    icon       varchar(60)   NOT NULL DEFAULT 'ti-apps',
    embed      boolean       NOT NULL DEFAULT true,
    roles      text[]        NOT NULL DEFAULT '{}',
    sort       integer       NOT NULL DEFAULT 0,
    created_at timestamptz   NOT NULL DEFAULT now(),
    updated_at timestamptz   NOT NULL DEFAULT now()
);

INSERT INTO permissions (key, label, category) VALUES
    ('services.view', 'Dienste: Bereich Dienste sehen', 'Dienste'),
    ('services.admin', 'Dienste: anlegen, ändern, löschen (Bereichsadministrator)', 'Dienste')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p WHERE p.key = 'services.view'
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'services.admin' AND EXISTS (
    SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
    WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'system.manage_roles')
ON CONFLICT DO NOTHING;
