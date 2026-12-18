-- Sicherheitspaket 4: Seite „Security“ (Verwaltung > Server).
-- Neues Recht system.security (nur überall), dazu die Sammelstelle für Meldungen der Content-Security-Policy.
-- Wiederholbar: ON CONFLICT DO NOTHING.

INSERT INTO permissions (key, label, category) VALUES
    ('system.security', 'Sicherheitseinstellungen verwalten (CSRF, Kopfzeilen, CORS, Einbettung)', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

-- Rolle admin und alle Rollen, die die Server-Einstellungen überall verwalten, behalten damit ihren Zugang.
INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'system.security' AND (
    r.key = 'admin' OR EXISTS (
        SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
         WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'system.server_config'))
ON CONFLICT DO NOTHING;

-- Einzelrechte: wer system.server_config überall erlaubt hat, bekommt system.security überall erlaubt.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, p.id, true, NULL::uuid
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'system.server_config'
  CROSS JOIN permissions p
 WHERE p.key = 'system.security' AND up.granted AND up.department_id IS NULL
ON CONFLICT DO NOTHING;

-- Meldungen der Content-Security-Policy, je Tag, verletzter Regel und blockierter Quelle zusammengezählt
-- (nie die volle Adresse, nie Seiteninhalt).
CREATE TABLE IF NOT EXISTS security_csp_reports (
    day        date    NOT NULL,
    directive  text    NOT NULL,
    blocked    text    NOT NULL,
    hits       integer NOT NULL DEFAULT 1,
    PRIMARY KEY (day, directive, blocked)
);
