-- Rechtskataster (Entwurf 28.12.2026, Etappe 1 und 2): Vorschriften mit Gruppe, „Gilt für uns“, Kurzfassung und
-- Gültigkeit; Pflichten je Vorschrift; Verknüpfung der Prüfpflichten an Anlagen. Wiederholbar: Rückfüllung und
-- Rechte laufen nur beim ersten Mal, Entzogenes bleibt entzogen.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
                WHERE table_schema = current_schema() AND table_name = 'legal_sources' AND column_name = 'grp') THEN
        RETURN;
    END IF;

    ALTER TABLE legal_sources
        ADD COLUMN grp            TEXT NOT NULL DEFAULT 'praxis'
            CHECK (grp IN ('eu', 'gesetz', 'verordnung', 'dguv', 'regel', 'norm', 'praxis', 'eigen')),
        ADD COLUMN applies        TEXT NOT NULL DEFAULT 'open' CHECK (applies IN ('open', 'yes', 'no')), -- gilt für uns
        ADD COLUMN applies_reason TEXT NOT NULL DEFAULT '',
        ADD COLUMN applies_by     UUID REFERENCES users(id) ON DELETE SET NULL,
        ADD COLUMN applies_at     TIMESTAMPTZ,
        ADD COLUMN summary        TEXT NOT NULL DEFAULT '',   -- Kurzfassung in eigenen Worten
        ADD COLUMN valid_from     DATE,
        ADD COLUMN valid_to       DATE;

    UPDATE legal_sources SET grp = CASE
        WHEN key IN ('bm-masch-vo', 'bm-masch-rl')                                  THEN 'eu'
        WHEN key LIKE 'bm-betrsichv%' OR key IN ('bm-awsv', 'bm-stvzo-29', 'bm-spruefv') THEN 'verordnung'
        WHEN key LIKE 'bm-dguv-%'                                                   THEN 'dguv'
        WHEN key LIKE 'bm-asr-%' OR key LIKE 'bm-trbs-%'                            THEN 'regel'
        WHEN key LIKE 'bm-en-%'                                                     THEN 'norm'
        WHEN kind = 'gesetz'                                                        THEN 'gesetz'
        ELSE 'praxis' END,
        valid_from = CASE WHEN key = 'bm-masch-vo' THEN DATE '2027-01-20' END; -- VO (EU) 2023/1230 Art. 54

    -- Bearbeiten darf auch, wer Prüfpflichten überall pflegt (Festlegung 14.12.2026). Die Terminal-Rolle bleibt schmal.
    -- Zuerst Personen, deren Prüfpflichten-Recht persönlich entzogen oder begrenzt ist: Sie behalten den bisherigen
    -- Umfang von legal.edit, auch wenn ihre Rolle es gleich überall bekommt.
    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT u.id, le.id, had.department_id IS NOT NULL, had.department_id
      FROM users u
      JOIN roles r ON r.key = u.role::text AND r.key <> 'terminal'
     CROSS JOIN (SELECT id FROM permissions WHERE key = 'legal.edit') le
      LEFT JOIN LATERAL (
            SELECT x.department_id FROM (
                SELECT rp.department_id, p.key FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
                 WHERE rp.role_id = r.id AND p.key IN ('legal.edit', 'legal.admin')
                UNION ALL
                SELECT up.department_id, p.key FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
                 WHERE up.user_id = u.id AND up.granted AND p.key = 'legal.admin') x
             ORDER BY x.department_id NULLS FIRST, x.key DESC LIMIT 1) had ON TRUE
     WHERE EXISTS (SELECT 1 FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
                    WHERE rp.role_id = r.id AND rp.department_id IS NULL AND p.key IN ('infrastructure.obligations', 'infrastructure.admin'))
       AND EXISTS (SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
                    WHERE up.user_id = u.id AND p.key = 'infrastructure.obligations' AND (NOT up.granted OR up.department_id IS NOT NULL))
       -- wer legal.edit schon überall hat, behält es
       AND NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
                        WHERE rp.role_id = r.id AND rp.department_id IS NULL AND p.key IN ('legal.edit', 'legal.admin'))
       AND NOT EXISTS (SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
                        WHERE up.user_id = u.id AND up.granted AND up.department_id IS NULL AND p.key = 'legal.admin')
    ON CONFLICT (user_id, permission_id) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT DISTINCT rp.role_id, le.id, NULL::uuid
      FROM role_permissions rp
      JOIN permissions p ON p.id = rp.permission_id AND p.key IN ('infrastructure.obligations', 'infrastructure.admin')
      JOIN roles r ON r.id = rp.role_id AND r.key <> 'terminal'
     CROSS JOIN (SELECT id FROM permissions WHERE key = 'legal.edit') le
     WHERE rp.department_id IS NULL
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT up.user_id, le.id, TRUE, NULL::uuid
      FROM user_permissions up
      JOIN permissions p ON p.id = up.permission_id AND p.key = 'infrastructure.obligations'
      JOIN users u ON u.id = up.user_id AND u.role::text <> 'terminal'
     CROSS JOIN (SELECT id FROM permissions WHERE key = 'legal.edit') le
     WHERE up.granted AND up.department_id IS NULL
    ON CONFLICT (user_id, permission_id) DO UPDATE SET department_id = NULL WHERE user_permissions.granted;

    UPDATE permissions SET label = 'Rechtskataster: ansehen' WHERE key = 'legal.view' AND label = 'Rechtsquellen: ansehen';
    UPDATE permissions SET label = 'Rechtskataster: anlegen und bearbeiten' WHERE key = 'legal.edit' AND label = 'Rechtsquellen: anlegen und bearbeiten';
    UPDATE permissions SET label = 'Rechtskataster: Bereichsadministrator (alle Rechte, endgültig löschen)'
     WHERE key = 'legal.admin' AND label = 'Rechtsquellen: Bereichsadministrator (alle Rechte, endgültig löschen)';
END $$;

-- Pflichten: Was verlangt die Vorschrift von uns?
CREATE TABLE IF NOT EXISTS legal_duties (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    source_id       UUID NOT NULL REFERENCES legal_sources(id) ON DELETE CASCADE,
    key             TEXT UNIQUE,                          -- Schlüssel des mitgelieferten Vorschlags, sonst NULL
    title           TEXT NOT NULL,
    paragraph       TEXT NOT NULL DEFAULT '',
    link            TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    binding         TEXT NOT NULL CHECK (binding IN ('required', 'guide')), -- vorgeschrieben oder Richtwert
    kind            TEXT NOT NULL CHECK (kind IN ('inspection', 'replacement', 'risk_assessment', 'acceptance')),
    interval_months INT CHECK (interval_months BETWEEN 0 AND 240),          -- NULL: Frist legt der Betrieb fest
    remind_days     INT NOT NULL DEFAULT 30 CHECK (remind_days BETWEEN 0 AND 365),
    month_end       BOOLEAN NOT NULL DEFAULT FALSE,
    inspector       TEXT NOT NULL DEFAULT '',             -- wer prüfen darf
    proof           TEXT NOT NULL DEFAULT '',             -- Art des Nachweises
    responsible_id  UUID REFERENCES users(id) ON DELETE SET NULL,           -- Vorgabe beim Anwenden
    confirmed_state TEXT NOT NULL DEFAULT '',             -- Stand der Vorschrift, für den die Pflicht bestätigt ist
    confirmed_by    UUID REFERENCES users(id) ON DELETE SET NULL,
    confirmed_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS legal_duties_source ON legal_duties (source_id);

-- Entschiedene Vorschläge: Übernommenes, Verworfenes und danach Gelöschtes wird nicht noch einmal angeboten.
CREATE TABLE IF NOT EXISTS legal_duty_shipped (
    key        TEXT PRIMARY KEY,
    status     TEXT NOT NULL CHECK (status IN ('accepted', 'rejected')),
    decided_by UUID REFERENCES users(id) ON DELETE SET NULL,
    decided_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Prüfpflicht an der Anlage, freiwillig verknüpft: Löschen der Pflicht löst nur die Verknüpfung.
ALTER TABLE infra_obligations ADD COLUMN IF NOT EXISTS legal_duty_id UUID REFERENCES legal_duties(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS infra_obligations_legal_duty ON infra_obligations (legal_duty_id) WHERE legal_duty_id IS NOT NULL;
