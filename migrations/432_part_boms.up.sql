-- 432_part_boms.up.sql
-- Stücklisten bei den Ersatzteilen (0.82.312, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md).
--
-- Eine Stückliste ist eine benannte, wiederverwendbare Liste von Ersatzteilen mit Menge (z. B. „Wartungssatz Pumpe P-12“).
-- Sie ist reine Planung: Sie bucht nichts und ändert weder Bestand noch Reservierungen.
--
-- 1. part_boms: Kopf mit Name, Beschreibung, Abteilung (steuert Sicht und Recht wie bei Teilen) und aktiv/inaktiv.
--    Endgültig gelöscht wird nur vom Bereichsadministrator Lager (inventory.admin); sonst „inaktiv setzen“.
-- 2. part_bom_items: Positionen. Entweder ein angelegtes Teil (part_id) oder ein Freitext-Teil (free_number/free_name,
--    „nicht im Lager“). Nummer und Name werden immer mitgespeichert; wird das Teil gelöscht (ON DELETE SET NULL),
--    bleibt die Position als Freitext stehen.
-- 3. Recht inventory.bom (Kategorie „Lager“, mit Abteilungsebene): Stücklisten anlegen und pflegen. Wer bisher Ersatzteile
--    bearbeiten durfte (inventory.edit), bekommt es mit derselben Abteilungsebene – niemand wird ausgesperrt, niemand
--    bekommt mehr als bisher; das gilt auch für Einzelrechte je Person und persönliche Sperren.
-- Nur hinzufügend; ältere Server ignorieren die Tabellen.

CREATE TABLE IF NOT EXISTS part_boms (
    id            UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name          VARCHAR(200) NOT NULL CHECK (btrim(name) <> ''),
    description   TEXT NOT NULL DEFAULT '',
    active        BOOLEAN NOT NULL DEFAULT true,
    department_id UUID REFERENCES departments(id) ON DELETE SET NULL,
    created_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- Ein Name je Abteilung (ohne Abteilung: ein Name für alle)
CREATE UNIQUE INDEX IF NOT EXISTS part_boms_name_uq
    ON part_boms (lower(name), COALESCE(department_id, '00000000-0000-0000-0000-000000000000'::uuid));

CREATE TABLE IF NOT EXISTS part_bom_items (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    bom_id      UUID NOT NULL REFERENCES part_boms(id) ON DELETE CASCADE,
    pos         INTEGER NOT NULL DEFAULT 0,
    part_id     UUID REFERENCES spare_parts(id) ON DELETE SET NULL,
    free_number VARCHAR(120) NOT NULL DEFAULT '',
    free_name   VARCHAR(200) NOT NULL DEFAULT '' CHECK (btrim(free_name) <> ''),
    qty         NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    unit        VARCHAR(30) NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS part_bom_items_bom ON part_bom_items (bom_id, pos);
CREATE INDEX IF NOT EXISTS part_bom_items_part ON part_bom_items (part_id) WHERE part_id IS NOT NULL;

INSERT INTO permissions (key, label, category) VALUES
    ('inventory.bom', 'Lager: Stücklisten anlegen und pflegen', 'Lager')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.edit'
  CROSS JOIN permissions p
 WHERE p.key = 'inventory.bom'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
  WHERE EXCLUDED.department_id IS NULL;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id AND o.key = 'inventory.edit'
  CROSS JOIN permissions p
 WHERE p.key = 'inventory.bom'
ON CONFLICT DO NOTHING;
