-- 463_planned_offhours.up.sql
-- Kennzeichen „geplant in produktionsfreier Zeit“ an Störung, Ticket und Aufgabe (0.82.400, Entwurf
-- 2026-12-24-produktionszeit-design.md, Abschnitt 4). Ein gekennzeichneter Vorgang zählt in den Auswertungen
-- nicht als Störung, sondern getrennt als „geplant“. Stillstände bleiben unverändert. Der Abgleich mit
-- Fremdsystemen schreibt die Spalte nie. Wiederholbar.
ALTER TABLE faults  ADD COLUMN IF NOT EXISTS planned_offhours boolean NOT NULL DEFAULT false;
ALTER TABLE tickets ADD COLUMN IF NOT EXISTS planned_offhours boolean NOT NULL DEFAULT false;
ALTER TABLE tasks   ADD COLUMN IF NOT EXISTS planned_offhours boolean NOT NULL DEFAULT false;

-- Rechte: je Bereich eines (Abteilungsebene). Wer die Art bisher bearbeiten durfte (Recht zum Bearbeiten oder
-- Bereichsadministrator), bekommt es in derselben Abteilung – an Rollen und als Einzelrecht (auch Verbote). Die
-- Systemrollen „terminal“ und „bildschirmschoner“ bekommen es nicht (wie Migration 459).
INSERT INTO permissions (key, label, category) VALUES
    ('faults.planned',  'Störungen: als „geplant in produktionsfreier Zeit“ kennzeichnen', 'Störungen'),
    ('tickets.planned', 'Tickets: als „geplant in produktionsfreier Zeit“ kennzeichnen', 'Tickets'),
    ('tasks.planned',   'Aufgaben: als „geplant in produktionsfreier Zeit“ kennzeichnen', 'Aufgaben & Projekte')
ON CONFLICT (key) DO NOTHING;

-- Je Rolle und Recht gibt es nur eine Zeile: gilt eines der Quellrechte überall, gilt auch das neue überall.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (rp.role_id, n.id) rp.role_id, n.id, rp.department_id
  FROM role_permissions rp
  JOIN roles r ON r.id = rp.role_id AND r.key NOT IN ('terminal', 'bildschirmschoner')
  JOIN permissions o ON o.id = rp.permission_id
  JOIN permissions n ON n.key = split_part(o.key, '.', 1) || '.planned'
 WHERE o.key IN ('faults.edit', 'faults.admin', 'tickets.edit', 'tickets.admin', 'tasks.edit', 'tasks.admin')
 ORDER BY rp.role_id, n.id, (rp.department_id IS NOT NULL), o.key DESC
ON CONFLICT (role_id, permission_id) DO NOTHING;

-- Einzelrechte: erlaubt, wenn eines der Quellrechte erlaubt ist; ein Verbot des Bearbeiten-Rechts verbietet auch das Kennzeichnen.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (up.user_id, n.id) up.user_id, n.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN users u ON u.id = up.user_id AND u.role::text NOT IN ('terminal', 'bildschirmschoner')
  JOIN permissions o ON o.id = up.permission_id
  JOIN permissions n ON n.key = split_part(o.key, '.', 1) || '.planned'
 WHERE o.key IN ('faults.edit', 'faults.admin', 'tickets.edit', 'tickets.admin', 'tasks.edit', 'tasks.admin')
   AND (up.granted OR o.key LIKE '%.edit')
 ORDER BY up.user_id, n.id, up.granted DESC, (up.department_id IS NOT NULL), o.key DESC
ON CONFLICT (user_id, permission_id) DO NOTHING;
