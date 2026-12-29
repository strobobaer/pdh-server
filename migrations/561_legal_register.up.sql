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

    -- Bearbeiten darf auch, wer Prüfpflichten überall pflegt (Festlegung 14.12.2026): mit infrastructure.obligations oder
    -- als Bereichsadministrator (infrastructure.admin), aus der Rolle oder als Einzelrecht. Gerechnet wird wie in
    -- rbac.Scope: Ein persönlicher Eintrag geht der Rolle vor, ein Verbot von infrastructure.obligations geht auch dem
    -- Bereichsadministrator vor. Ein persönlicher Eintrag zu legal.edit bleibt immer, wie er ist. Ohne Terminal-Rolle.
    CREATE TEMP TABLE legal_561_scope ON COMMIT DROP AS
    SELECT u.id AS user_id, r.id AS role_id, p.key,
           up.user_id IS NOT NULL AS own,
           COALESCE(up.granted, rp.role_id IS NOT NULL) AS has,
           CASE WHEN up.user_id IS NOT NULL THEN up.department_id ELSE rp.department_id END AS dept,
           rp.role_id IS NOT NULL AND rp.department_id IS NULL AS role_all
      FROM users u
      JOIN roles r ON r.key = u.role::text AND r.key <> 'terminal'
     CROSS JOIN permissions p
      LEFT JOIN user_permissions up ON up.user_id = u.id AND up.permission_id = p.id
      LEFT JOIN role_permissions rp ON rp.role_id = r.id AND rp.permission_id = p.id
     WHERE p.key IN ('infrastructure.obligations', 'infrastructure.admin', 'legal.edit', 'legal.admin');

    CREATE TEMP TABLE legal_561_person ON COMMIT DROP AS
    SELECT s.user_id,
           bool_or(s.role_all) FILTER (WHERE s.key LIKE 'infrastructure.%') AS role_wide,
           NOT bool_or(s.key = 'infrastructure.obligations' AND s.own AND NOT s.has)
             AND bool_or(s.key LIKE 'infrastructure.%' AND s.has AND s.dept IS NULL) AS wide,
           bool_or(s.key = 'legal.edit' AND s.own) AS own_edit,
           bool_or(s.key LIKE 'legal.%' AND s.has AND s.dept IS NULL) AS edit_all
      FROM legal_561_scope s GROUP BY s.user_id;

    -- 1. Die Rolle bekommt das Recht gleich, die Person hat die Prüfpflichten aber nicht überall: bisheriger Umfang bleibt
    --    (legal.edit, sonst legal.admin, sonst die Abteilung einer Zusatzrolle, sonst keins).
    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT x.user_id, le.id, had.dept IS NOT NULL, had.dept
      FROM legal_561_person x
     CROSS JOIN (SELECT id FROM permissions WHERE key = 'legal.edit') le
      LEFT JOIN LATERAL (
            SELECT y.dept FROM (
                SELECT s.dept, CASE s.key WHEN 'legal.edit' THEN 1 ELSE 2 END AS pos FROM legal_561_scope s
                 WHERE s.user_id = x.user_id AND s.key LIKE 'legal.%' AND s.has
                UNION ALL
                SELECT u.department_id, 3 FROM users u
                 WHERE u.id = x.user_id AND (u.extra_role = 'admin' OR (u.extra_role = 'keyuser' AND 'legal' = ANY(u.extra_role_areas)))) y
             WHERE y.dept IS NOT NULL ORDER BY y.pos LIMIT 1) had ON TRUE
     WHERE x.role_wide AND NOT x.wide AND NOT x.own_edit AND NOT x.edit_all;

    -- 2. Rollen
    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT DISTINCT rp.role_id, le.id, NULL::uuid
      FROM role_permissions rp
      JOIN permissions p ON p.id = rp.permission_id AND p.key IN ('infrastructure.obligations', 'infrastructure.admin')
      JOIN roles r ON r.id = rp.role_id AND r.key <> 'terminal'
     CROSS JOIN (SELECT id FROM permissions WHERE key = 'legal.edit') le
     WHERE rp.department_id IS NULL
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    -- 3. Einzelrechte an Personen, deren Rolle es nicht bekommt
    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT x.user_id, le.id, TRUE, NULL::uuid
      FROM legal_561_person x
     CROSS JOIN (SELECT id FROM permissions WHERE key = 'legal.edit') le
     WHERE x.wide AND NOT COALESCE(x.role_wide, FALSE) AND NOT x.own_edit AND NOT x.edit_all;

    DROP TABLE legal_561_person;
    DROP TABLE legal_561_scope;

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
    term_max        BOOLEAN NOT NULL DEFAULT FALSE,       -- Turnus ist eine Höchstfrist: „spätestens alle …“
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
