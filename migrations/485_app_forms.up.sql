-- 485_app_forms.up.sql
-- D9d Teil 2 (0.82.432): Ausfüllformulare in der PDH-App (/api/app/v1/forms).
--
-- Das Telefon vergibt für Entwürfe und Dateien eine eigene Kennung. Sie ist nie der Schlüssel des Servers und gilt nur
-- zusammen mit der Person (bzw. der Instanz): so trifft niemand über eine Kennung etwas Fremdes. Herkunft und Gerät
-- stehen am Formular. Bei Unterschriften gilt die Serverzeit; die Uhrzeit des Geräts steht zusätzlich dabei.

ALTER TABLE form_instances
    ADD COLUMN IF NOT EXISTS app_client_id    uuid,
    ADD COLUMN IF NOT EXISTS app_device_id    uuid,
    ADD COLUMN IF NOT EXISTS app_device_label text;
CREATE UNIQUE INDEX IF NOT EXISTS uq_form_instances_app_client ON form_instances (created_by, app_client_id) WHERE app_client_id IS NOT NULL;

-- client_sha256: Prüfsumme der Datei, wie das Telefon sie gesendet hat (gespeichert wird das neu kodierte Bild). Daran
-- erkennt der Server die Wiederholung nach einem Verbindungsabbruch.
ALTER TABLE form_attachments
    ADD COLUMN IF NOT EXISTS client_id     uuid,
    ADD COLUMN IF NOT EXISTS client_sha256 text;
CREATE UNIQUE INDEX IF NOT EXISTS uq_form_attachments_client ON form_attachments (instance_id, client_id) WHERE client_id IS NOT NULL;

-- Bei abgeleiteten Vorlagen: die Fassung der Firmenvorlage, auf der der Entwurf beruht. Bestehende Zeilen bleiben leer.
ALTER TABLE form_instances ADD COLUMN IF NOT EXISTS base_revision int;

ALTER TABLE form_signatures ADD COLUMN IF NOT EXISTS device_signed_at timestamptz;

-- Neues Recht. Es bekommt, wer heute die App nutzen (app.use oder app.admin) UND Formulare sehen darf (forms.view,
-- forms.create oder forms.admin) – in der Abteilung, in der beides gilt. Niemand bekommt mehr, als er schon hatte.
INSERT INTO permissions (key, label, category) VALUES
    ('app.forms', 'Formulare in der App ausfüllen', 'App')
ON CONFLICT (key) DO NOTHING;

WITH RECURSIVE anc(id, up) AS (
    SELECT id, id FROM departments
    UNION
    SELECT a.id, d.parent_id FROM anc a JOIN departments d ON d.id = a.up WHERE d.parent_id IS NOT NULL
),
u AS (SELECT rp.role_id, rp.department_id AS dept FROM role_permissions rp
        JOIN permissions p ON p.id = rp.permission_id AND p.key IN ('app.use', 'app.admin')),
v AS (SELECT rp.role_id, rp.department_id AS dept FROM role_permissions rp
        JOIN permissions p ON p.id = rp.permission_id AND p.key IN ('forms.view', 'forms.create', 'forms.admin')),
-- Schnitt je Paar: „überall“ (NULL) weicht der Abteilung; von zwei Abteilungen gilt die untergeordnete, getrennte: nichts
pair AS (
    SELECT u.role_id, COALESCE(u.dept, v.dept) AS dept FROM u JOIN v ON v.role_id = u.role_id WHERE u.dept IS NULL OR v.dept IS NULL
    UNION
    SELECT u.role_id, u.dept FROM u JOIN v ON v.role_id = u.role_id JOIN anc a ON a.id = u.dept AND a.up = v.dept
    UNION
    SELECT u.role_id, v.dept FROM u JOIN v ON v.role_id = u.role_id JOIN anc a ON a.id = v.dept AND a.up = u.dept
)
-- je Rolle eine Zeile: „überall“ zuerst, sonst die oberste Abteilung
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (pair.role_id) pair.role_id, pn.id, pair.dept
  FROM pair
  JOIN roles r ON r.id = pair.role_id AND r.key <> 'bildschirmschoner'
  JOIN permissions pn ON pn.key = 'app.forms'
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = pair.role_id AND x.permission_id = pn.id)
 ORDER BY pair.role_id, (pair.dept IS NOT NULL), (SELECT count(*) FROM anc a WHERE a.id = pair.dept), pair.dept
ON CONFLICT DO NOTHING;

-- Einzelrechte: nur Personen mit einer Ausnahme bei einem der beteiligten Rechte. Je Recht gilt die Ausnahme statt der
-- Rolle; ergibt das zusammen mehr, als die Rolle gibt, kommt eine Erlaubnis dazu. Verbote werden nicht angelegt: die App
-- prüft forms.view und app.use ohnehin mit.
WITH RECURSIVE anc(id, up) AS (
    SELECT id, id FROM departments
    UNION
    SELECT a.id, d.parent_id FROM anc a JOIN departments d ON d.id = a.up WHERE d.parent_id IS NOT NULL
),
keys AS (SELECT id, key FROM permissions WHERE key IN ('app.use', 'app.admin', 'forms.view', 'forms.create', 'forms.admin')),
who AS (SELECT DISTINCT up.user_id, us.role::text AS role FROM user_permissions up JOIN keys k ON k.id = up.permission_id
          JOIN users us ON us.id = up.user_id WHERE us.role::text <> 'bildschirmschoner'),
eff AS (
    SELECT w.user_id, k.key, up.department_id AS dept FROM who w CROSS JOIN keys k
      JOIN user_permissions up ON up.user_id = w.user_id AND up.permission_id = k.id AND up.granted
    UNION ALL
    SELECT w.user_id, k.key, rp.department_id FROM who w CROSS JOIN keys k
      JOIN roles r ON r.key = w.role
      JOIN role_permissions rp ON rp.role_id = r.id AND rp.permission_id = k.id
     WHERE NOT EXISTS (SELECT 1 FROM user_permissions x WHERE x.user_id = w.user_id AND x.permission_id = k.id)
),
u AS (SELECT user_id, dept FROM eff WHERE key IN ('app.use', 'app.admin')),
-- ein ausdrückliches Verbot von forms.view gilt vor dem Einschluss durch „Erstellen“
v AS (SELECT user_id, dept FROM eff e WHERE key IN ('forms.view', 'forms.admin') OR (key = 'forms.create' AND NOT EXISTS (
        SELECT 1 FROM user_permissions x JOIN keys k ON k.id = x.permission_id AND k.key = 'forms.view'
         WHERE x.user_id = e.user_id AND NOT x.granted))),
pair AS (
    SELECT u.user_id, COALESCE(u.dept, v.dept) AS dept FROM u JOIN v ON v.user_id = u.user_id WHERE u.dept IS NULL OR v.dept IS NULL
    UNION
    SELECT u.user_id, u.dept FROM u JOIN v ON v.user_id = u.user_id JOIN anc a ON a.id = u.dept AND a.up = v.dept
    UNION
    SELECT u.user_id, v.dept FROM u JOIN v ON v.user_id = u.user_id JOIN anc a ON a.id = v.dept AND a.up = u.dept
),
best AS (
    SELECT DISTINCT ON (user_id) user_id, dept FROM pair
     ORDER BY user_id, (dept IS NOT NULL), (SELECT count(*) FROM anc a WHERE a.id = pair.dept), dept
)
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT b.user_id, pn.id, true, b.dept
  FROM best b
  JOIN who w ON w.user_id = b.user_id
  JOIN permissions pn ON pn.key = 'app.forms'
 WHERE NOT EXISTS (SELECT 1 FROM user_permissions x WHERE x.user_id = b.user_id AND x.permission_id = pn.id)
   AND NOT EXISTS (SELECT 1 FROM roles r JOIN role_permissions rp ON rp.role_id = r.id AND rp.permission_id = pn.id
                    WHERE r.key = w.role AND (rp.department_id IS NULL
                          OR EXISTS (SELECT 1 FROM anc a WHERE a.id = b.dept AND a.up = rp.department_id)))
ON CONFLICT DO NOTHING;
