-- 248_archive_reopen.up.sql
-- Archiv nach Tagen und Zurückholen (0.82.102).
--
-- Erledigte Vorgänge werden künftig nicht mehr sofort archiviert, sondern erst
-- nach einer je Art einstellbaren Zahl von Tagen (app_settings archive_days_<art>,
-- Vorgabe 10 im Programm, 0 = nie). Archiviert heißt schreibgeschützt; wer das
-- neue Recht der Art hat, holt einen Vorgang aus dem Archiv zurück.
--
-- Rechte: je Art „aus dem Archiv zurückholen“ mit Abteilungsebene, für die
-- Rollen Administrator und Manager (Entscheidung des Anwenders vom 02.12.2026).
-- Der Bereichsadministrator der Art darf es ohnehin. Niemand verliert etwas –
-- nur hinzufügend.
--
-- Spalten:
--   unarchived_at          Zeitpunkt des letzten Zurückholens; die Frist bis zum
--                          erneuten Archivieren zählt ab dann neu.
--   maintenance_tasks.reopened
--                          Auftrag wurde nach dem Abschluss wieder geöffnet – ein
--                          erneuter Abschluss rechnet die Folgeplanung nicht neu.
--   downtimes.archived_by, tasks.archived_by
--                          wer archiviert hat (die übrigen Arten haben die Spalte
--                          schon, Migrationen 042 und 159).
--
-- Bestand: Was schon archiviert ist, bleibt archiviert.

INSERT INTO permissions (key, label, category) VALUES
    ('tickets.reopen',     'Tickets: aus dem Archiv zurückholen', 'Tickets'),
    ('faults.reopen',      'Störungen: aus dem Archiv zurückholen', 'Störungen'),
    ('tasks.reopen',       'Aufgaben: aus dem Archiv zurückholen', 'Aufgaben & Projekte'),
    ('maintenance.reopen', 'Wartung: Aufträge aus dem Archiv zurückholen', 'Wartung'),
    ('setup.reopen',       'Rüstzeiten: aus dem Archiv zurückholen', 'Infrastruktur & Anlagen'),
    ('downtime.reopen',    'Stillstände: aus dem Archiv zurückholen', 'Infrastruktur & Anlagen')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key IN ('admin', 'manager')
  AND p.key IN ('tickets.reopen', 'faults.reopen', 'tasks.reopen', 'maintenance.reopen', 'setup.reopen', 'downtime.reopen')
ON CONFLICT DO NOTHING;

ALTER TABLE tickets           ADD COLUMN IF NOT EXISTS unarchived_at timestamptz;
ALTER TABLE faults            ADD COLUMN IF NOT EXISTS unarchived_at timestamptz;
ALTER TABLE tasks             ADD COLUMN IF NOT EXISTS unarchived_at timestamptz;
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS unarchived_at timestamptz;
ALTER TABLE setup_times       ADD COLUMN IF NOT EXISTS unarchived_at timestamptz;
ALTER TABLE downtimes         ADD COLUMN IF NOT EXISTS unarchived_at timestamptz;

ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS reopened boolean NOT NULL DEFAULT false;

ALTER TABLE downtimes ADD COLUMN IF NOT EXISTS archived_by uuid REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE tasks     ADD COLUMN IF NOT EXISTS archived_by uuid REFERENCES users(id) ON DELETE SET NULL;
