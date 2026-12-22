-- 447_vorgang_number.up.sql
-- Fortlaufende Nummer für alle Vorgänge (0.82.360): Störung ST-, Ticket TK-, Aufgabe AU-,
-- Wartungsauftrag WA-, Projekt PR-. Je Art ein eigener Zähler (Sequenz): Nummern werden nie
-- wiederverwendet, auch nicht nach Löschen oder Archivieren. Rüstvorgänge (setup_times.number, RZ-)
-- und KVP (kvp_ideas.number) haben schon eine und bleiben unverändert.
-- Die Benutzer-Trigger (z. B. updated_at, Protokoll) ruhen beim Nummerieren, damit keine Änderung vorgetäuscht wird.
-- Der Bestand wird nach Anlegedatum (created_at, dann id) nummeriert; die Spalte bekommt den Zähler
-- als Vorgabewert, deshalb vergibt jeder Anlegeweg (Web, API, App, Import, Mail, Telegram, Pläne) sie selbst.

-- Störung (ST-)
CREATE SEQUENCE IF NOT EXISTS fault_number_seq;
ALTER TABLE faults ADD COLUMN IF NOT EXISTS number integer;
ALTER TABLE faults DISABLE TRIGGER USER;
UPDATE faults v SET number = x.n FROM (SELECT id, (row_number() OVER (ORDER BY created_at, id) + (SELECT COALESCE(max(number), 0) FROM faults))::integer AS n FROM faults WHERE number IS NULL) x WHERE v.id = x.id;
ALTER TABLE faults ENABLE TRIGGER USER;
SELECT setval('fault_number_seq', GREATEST((SELECT COALESCE(max(number), 0) FROM faults), 1), (SELECT COALESCE(max(number), 0) > 0 FROM faults));
ALTER TABLE faults ALTER COLUMN number SET DEFAULT nextval('fault_number_seq');
ALTER TABLE faults ALTER COLUMN number SET NOT NULL;
ALTER SEQUENCE fault_number_seq OWNED BY faults.number;
CREATE UNIQUE INDEX IF NOT EXISTS idx_faults_number ON faults (number);

-- Ticket (TK-)
CREATE SEQUENCE IF NOT EXISTS ticket_number_seq;
ALTER TABLE tickets ADD COLUMN IF NOT EXISTS number integer;
ALTER TABLE tickets DISABLE TRIGGER USER;
UPDATE tickets v SET number = x.n FROM (SELECT id, (row_number() OVER (ORDER BY created_at, id) + (SELECT COALESCE(max(number), 0) FROM tickets))::integer AS n FROM tickets WHERE number IS NULL) x WHERE v.id = x.id;
ALTER TABLE tickets ENABLE TRIGGER USER;
SELECT setval('ticket_number_seq', GREATEST((SELECT COALESCE(max(number), 0) FROM tickets), 1), (SELECT COALESCE(max(number), 0) > 0 FROM tickets));
ALTER TABLE tickets ALTER COLUMN number SET DEFAULT nextval('ticket_number_seq');
ALTER TABLE tickets ALTER COLUMN number SET NOT NULL;
ALTER SEQUENCE ticket_number_seq OWNED BY tickets.number;
CREATE UNIQUE INDEX IF NOT EXISTS idx_tickets_number ON tickets (number);

-- Aufgabe (AU-)
CREATE SEQUENCE IF NOT EXISTS task_number_seq;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS number integer;
ALTER TABLE tasks DISABLE TRIGGER USER;
UPDATE tasks v SET number = x.n FROM (SELECT id, (row_number() OVER (ORDER BY created_at, id) + (SELECT COALESCE(max(number), 0) FROM tasks))::integer AS n FROM tasks WHERE number IS NULL) x WHERE v.id = x.id;
ALTER TABLE tasks ENABLE TRIGGER USER;
SELECT setval('task_number_seq', GREATEST((SELECT COALESCE(max(number), 0) FROM tasks), 1), (SELECT COALESCE(max(number), 0) > 0 FROM tasks));
ALTER TABLE tasks ALTER COLUMN number SET DEFAULT nextval('task_number_seq');
ALTER TABLE tasks ALTER COLUMN number SET NOT NULL;
ALTER SEQUENCE task_number_seq OWNED BY tasks.number;
CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_number ON tasks (number);

-- Wartungsauftrag (WA-)
CREATE SEQUENCE IF NOT EXISTS mtask_number_seq;
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS number integer;
ALTER TABLE maintenance_tasks DISABLE TRIGGER USER;
UPDATE maintenance_tasks v SET number = x.n FROM (SELECT id, (row_number() OVER (ORDER BY created_at, id) + (SELECT COALESCE(max(number), 0) FROM maintenance_tasks))::integer AS n FROM maintenance_tasks WHERE number IS NULL) x WHERE v.id = x.id;
ALTER TABLE maintenance_tasks ENABLE TRIGGER USER;
SELECT setval('mtask_number_seq', GREATEST((SELECT COALESCE(max(number), 0) FROM maintenance_tasks), 1), (SELECT COALESCE(max(number), 0) > 0 FROM maintenance_tasks));
ALTER TABLE maintenance_tasks ALTER COLUMN number SET DEFAULT nextval('mtask_number_seq');
ALTER TABLE maintenance_tasks ALTER COLUMN number SET NOT NULL;
ALTER SEQUENCE mtask_number_seq OWNED BY maintenance_tasks.number;
CREATE UNIQUE INDEX IF NOT EXISTS idx_maintenance_tasks_number ON maintenance_tasks (number);

-- Projekt (PR-)
CREATE SEQUENCE IF NOT EXISTS project_number_seq;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS number integer;
ALTER TABLE projects DISABLE TRIGGER USER;
UPDATE projects v SET number = x.n FROM (SELECT id, (row_number() OVER (ORDER BY created_at, id) + (SELECT COALESCE(max(number), 0) FROM projects))::integer AS n FROM projects WHERE number IS NULL) x WHERE v.id = x.id;
ALTER TABLE projects ENABLE TRIGGER USER;
SELECT setval('project_number_seq', GREATEST((SELECT COALESCE(max(number), 0) FROM projects), 1), (SELECT COALESCE(max(number), 0) > 0 FROM projects));
ALTER TABLE projects ALTER COLUMN number SET DEFAULT nextval('project_number_seq');
ALTER TABLE projects ALTER COLUMN number SET NOT NULL;
ALTER SEQUENCE project_number_seq OWNED BY projects.number;
CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_number ON projects (number);

