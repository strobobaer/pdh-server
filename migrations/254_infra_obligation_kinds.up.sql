-- 254_infra_obligation_kinds.up.sql
--
-- Pflichtenhefte und Cybersecurity je Anlage (Version 0.82.111, Entscheidung 6
-- vom 05.12.2026). Die Prüfpflichten je Anlage (Migration 109) bekommen zwei neue
-- Arten: 'cybersecurity' (Cybersecurity-Eintrag) und 'specification'
-- (Pflichtenheft mit Version, Status, Lieferant und Einzelheiten).
-- Rein hinzufügend: bestehende Zeilen bleiben unverändert (Status '' ).
--
-- Neues Recht infrastructure.cyber: Cybersecurity-Einträge ansehen und pflegen.
-- Es geht an alle Rollen mit infrastructure.edit und alle Rollen mit it.edit,
-- jeweils mit deren Abteilungsebene ("überall" gewinnt, Muster Migration 199).

ALTER TABLE infra_obligations
    ADD COLUMN IF NOT EXISTS status      VARCHAR(20) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS version     VARCHAR(40) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS partner_id  UUID REFERENCES business_partners(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS details     JSONB NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS released_by UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS released_at TIMESTAMPTZ;

DO $$
DECLARE c TEXT;
BEGIN
    -- Alten Art-Constraint (Name je nach Anlage) finden und entfernen.
    FOR c IN
        SELECT conname FROM pg_constraint
         WHERE conrelid = 'infra_obligations'::regclass AND contype = 'c'
           AND pg_get_constraintdef(oid) ILIKE '%kind%'
           AND pg_get_constraintdef(oid) NOT ILIKE '%status%'
    LOOP
        EXECUTE format('ALTER TABLE infra_obligations DROP CONSTRAINT %I', c);
    END LOOP;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                    WHERE conrelid = 'infra_obligations'::regclass AND conname = 'infra_obligations_status_check') THEN
        ALTER TABLE infra_obligations ADD CONSTRAINT infra_obligations_status_check
            CHECK (status IN ('', 'draft', 'released', 'accepted', 'superseded'));
    END IF;
    ALTER TABLE infra_obligations ADD CONSTRAINT infra_obligations_kind_check
        CHECK (kind IN ('inspection', 'risk_assessment', 'cybersecurity', 'specification'));
END $$;

ALTER TABLE infra_obligations    ALTER COLUMN id SET DEFAULT pdh_uuid_v7();
ALTER TABLE infra_obligation_log ALTER COLUMN id SET DEFAULT pdh_uuid_v7();

INSERT INTO permissions (key, label, category) VALUES
    ('infrastructure.cyber', 'Cybersecurity-Einträge ansehen und pflegen', 'Infrastruktur & Anlagen')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'infrastructure.edit'
  CROSS JOIN permissions p
 WHERE p.key = 'infrastructure.cyber'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
  WHERE EXCLUDED.department_id IS NULL;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'it.edit'
  CROSS JOIN permissions p
 WHERE p.key = 'infrastructure.cyber'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
  WHERE EXCLUDED.department_id IS NULL;

-- Rolle admin (Bereichsadministrator der Infrastruktur schließt es ohnehin ein).
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key = 'infrastructure.cyber' AND r.key = 'admin'
ON CONFLICT DO NOTHING;