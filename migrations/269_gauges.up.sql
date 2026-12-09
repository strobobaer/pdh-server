-- 269_gauges.up.sql
-- Messmittel und Kalibrierung (0.82.135, Entwurf 2026-12-09-messmittel-design):
-- eigener Stamm wie das Material. Ein Messmittel hat Art, Hersteller, Seriennummer, Einsatzort
-- (Anlage), Aufbewahrungsort (Lagerort), Prüffrist und verantwortliche Person. Kalibrierungen
-- mit Ergebnis, Messwerten und Schein, Ausgabe an Personen und Versand an eine Kalibrierstelle
-- stehen als Verlauf in eigenen Tabellen. „Gesperrt“ ist kein gespeicherter Zustand: er gilt,
-- sobald die Frist (next_due) vorbei ist.
--
-- Rechte (Kategorie „Messmittel“, mit Abteilungsebene): gauges.view, gauges.edit, gauges.issue,
-- gauges.calibrate und gauges.admin (Bereichsadministrator, endgültig löschen). Wer bisher
-- Ersatzteile sehen (inventory.view) bzw. bearbeiten (inventory.edit) bzw. verwalten
-- (inventory.admin) durfte, bekommt die entsprechenden Messmittel-Rechte mit derselben
-- Abteilungsebene – niemand wird ausgesperrt, niemand bekommt mehr als bisher; das gilt auch für Einzelrechte und persönliche Sperren. Nur hinzufügend;
-- ältere Server ignorieren die Tabellen.

CREATE SEQUENCE IF NOT EXISTS gauge_number_seq START 1;

-- Nummer MM-00001 …: mindestens fünf Stellen, ab 100000 mehr (nie abschneiden).
CREATE OR REPLACE FUNCTION gauge_next_number() RETURNS TEXT AS $$
    SELECT 'MM-' || lpad(n::text, greatest(5, length(n::text)), '0') FROM (SELECT nextval('gauge_number_seq') AS n) s
$$ LANGUAGE sql;

CREATE TABLE IF NOT EXISTS gauge_kinds (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name       VARCHAR(80) NOT NULL,
    active     BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS gauge_kinds_name_uq ON gauge_kinds (lower(name));

INSERT INTO gauge_kinds (name) VALUES
    ('Messschieber'), ('Bügelmessschraube'), ('Drehmomentschlüssel'), ('Manometer'),
    ('Multimeter'), ('Thermometer'), ('Messuhr'), ('Lehre'), ('Waage'), ('Messlatte')
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS gauges (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    number            TEXT NOT NULL UNIQUE DEFAULT gauge_next_number(),
    name              VARCHAR(200) NOT NULL,
    kind_id           UUID REFERENCES gauge_kinds(id) ON DELETE SET NULL,
    manufacturer_id   UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    serial_no         VARCHAR(120) NOT NULL DEFAULT '',
    range_text        VARCHAR(200) NOT NULL DEFAULT '',
    resolution_text   VARCHAR(200) NOT NULL DEFAULT '',
    accuracy_text     VARCHAR(200) NOT NULL DEFAULT '',
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    storage_node_id   UUID REFERENCES storage_nodes(id) ON DELETE SET NULL,
    department_id     UUID REFERENCES departments(id) ON DELETE SET NULL,
    responsible_to    UUID REFERENCES users(id) ON DELETE SET NULL,
    interval_months   INTEGER NOT NULL DEFAULT 12 CHECK (interval_months > 0 AND interval_months <= 240),
    lead_days         INTEGER NOT NULL DEFAULT 30 CHECK (lead_days >= 0 AND lead_days <= 365),
    calib_partner_id  UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    status            VARCHAR(20) NOT NULL DEFAULT 'available' CHECK (status IN ('available', 'issued', 'external', 'retired')),
    issued_to         UUID REFERENCES users(id) ON DELETE SET NULL,
    issued_at         TIMESTAMPTZ,
    external_since    DATE,
    last_calibrated   DATE,
    next_due          DATE,
    calib_task_id     UUID REFERENCES tasks(id) ON DELETE SET NULL,
    notes             TEXT NOT NULL DEFAULT '',
    active            BOOLEAN NOT NULL DEFAULT true,
    hidden_at         TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by        UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_gauges_infra ON gauges (infrastructure_id);
CREATE INDEX IF NOT EXISTS idx_gauges_storage ON gauges (storage_node_id);
CREATE INDEX IF NOT EXISTS idx_gauges_due ON gauges (next_due) WHERE active AND hidden_at IS NULL AND status <> 'retired';
CREATE INDEX IF NOT EXISTS idx_gauges_issued ON gauges (issued_to) WHERE issued_to IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_gauges_task ON gauges (calib_task_id) WHERE calib_task_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS gauge_calibrations (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    gauge_id     UUID NOT NULL REFERENCES gauges(id) ON DELETE CASCADE,
    done_on      DATE NOT NULL,
    result       VARCHAR(30) NOT NULL CHECK (result IN ('ok', 'out_of_tolerance', 'not_calibratable')),
    performed_by TEXT NOT NULL DEFAULT '',
    partner_id   UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    "values"     JSONB NOT NULL DEFAULT '[]'::jsonb,
    note         TEXT NOT NULL DEFAULT '',
    task_id      UUID REFERENCES tasks(id) ON DELETE SET NULL,
    ticket_id    UUID REFERENCES tickets(id) ON DELETE SET NULL, -- Ticket „außerhalb der Toleranz“ (höchstens eines)
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_gauge_calib_gauge ON gauge_calibrations (gauge_id, done_on DESC);

CREATE TABLE IF NOT EXISTS gauge_moves (
    id         UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    gauge_id   UUID NOT NULL REFERENCES gauges(id) ON DELETE CASCADE,
    action     VARCHAR(20) NOT NULL CHECK (action IN ('issue', 'return', 'send', 'receive', 'retire')),
    person_id  UUID REFERENCES users(id) ON DELETE SET NULL,
    partner_id UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    note       TEXT NOT NULL DEFAULT '',
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_gauge_moves_gauge ON gauge_moves (gauge_id, created_at DESC);

-- Wirksame Abteilung(en) eines Messmittels: die eigene, sonst die des Einsatzorts (Anlage) und
-- des Aufbewahrungsorts (Lagerort). Ohne Abteilung sieht es jeder mit dem Recht irgendwo.
CREATE OR REPLACE VIEW gauge_department AS
SELECT g.id AS gauge_id, g.department_id
  FROM gauges g WHERE g.department_id IS NOT NULL
UNION
SELECT g.id, idp.department_id
  FROM gauges g JOIN infrastructure_department idp ON idp.infrastructure_id = g.infrastructure_id
 WHERE g.department_id IS NULL
UNION
SELECT g.id, sd.department_id
  FROM gauges g JOIN storage_department sd ON sd.storage_node_id = g.storage_node_id
 WHERE g.department_id IS NULL;

INSERT INTO permissions (key, label, category) VALUES
    ('gauges.view',      'Messmittel: ansehen', 'Messmittel'),
    ('gauges.edit',      'Messmittel: anlegen und pflegen', 'Messmittel'),
    ('gauges.issue',     'Messmittel: ausgeben, zurücknehmen, versenden', 'Messmittel'),
    ('gauges.calibrate', 'Messmittel: Kalibrierung erfassen', 'Messmittel'),
    ('gauges.admin',     'Messmittel: endgültig löschen (Bereichsadministrator)', 'Messmittel')
ON CONFLICT (key) DO NOTHING;

-- view von inventory.view, edit/issue/calibrate von inventory.edit, admin von inventory.admin –
-- mit der Abteilung der Quellrolle; gilt ein Quellrecht überall (NULL), gewinnt „überall“.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.view'
  CROSS JOIN permissions p
 WHERE p.key = 'gauges.view'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
  WHERE EXCLUDED.department_id IS NULL;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.edit'
  CROSS JOIN permissions p
 WHERE p.key IN ('gauges.edit', 'gauges.issue', 'gauges.calibrate')
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
  WHERE EXCLUDED.department_id IS NULL;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.admin'
  CROSS JOIN permissions p
 WHERE p.key = 'gauges.admin'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
  WHERE EXCLUDED.department_id IS NULL;

-- Einzelrechte je Person genauso: wer inventory.view/edit/admin als persönliches Recht hat (auch nur
-- in einer Abteilung), bekommt die Messmittel-Rechte mit derselben Abteilung; eine persönliche Sperre
-- (granted = false) wird mit übernommen.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'inventory.view'
  CROSS JOIN permissions p
 WHERE p.key = 'gauges.view'
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'inventory.edit'
  CROSS JOIN permissions p
 WHERE p.key IN ('gauges.edit', 'gauges.issue', 'gauges.calibrate')
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'inventory.admin'
  CROSS JOIN permissions p
 WHERE p.key = 'gauges.admin'
ON CONFLICT DO NOTHING;
