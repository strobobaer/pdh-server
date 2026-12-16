-- 351_asset_readings.up.sql
-- Anlagenwerte in der Wartung. Entwurf docs/superpowers/specs/2026-12-16-anlagenwerte-wartung-design.md.
-- Nur hinzufügend und wiederholbar; ältere Server ignorieren die neuen Tabellen und Spalten.

-- Messangaben am Feld (Vorgabe für alle Anlagen).
CREATE TABLE IF NOT EXISTS field_measures (
    field_id         uuid PRIMARY KEY REFERENCES field_defs(id) ON DELETE CASCADE,
    active           boolean NOT NULL DEFAULT true,
    kind             text NOT NULL DEFAULT 'measure' CHECK (kind IN ('counter', 'measure', 'state', 'consumption', 'text')),
    min_value        double precision,
    max_value        double precision,
    bad_values       text NOT NULL DEFAULT '',   -- auffällige Werte, eine Zeile je Wert
    max_rise_per_day double precision CHECK (max_rise_per_day > 0),
    cycle_type       text NOT NULL DEFAULT 'each' CHECK (cycle_type IN ('each', 'time', 'counter')),
    cycle_unit       text NOT NULL DEFAULT 'month' CHECK (cycle_unit IN ('day', 'week', 'month', 'year')),
    cycle_count      double precision NOT NULL DEFAULT 1 CHECK (cycle_count > 0),
    cycle_field_id   uuid REFERENCES field_defs(id) ON DELETE SET NULL, -- Zähler beim Zyklus „counter“
    required         boolean NOT NULL DEFAULT false,
    ticket           boolean NOT NULL DEFAULT false,
    ticket_group_id  uuid REFERENCES user_groups(id) ON DELETE SET NULL,
    auto_task        boolean NOT NULL DEFAULT false, -- fällige Messung löst allein einen Auftrag aus
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- Abweichungen je Anlage (NULL = Vorgabe des Feldes).
CREATE TABLE IF NOT EXISTS infra_measures (
    infrastructure_id uuid NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    field_id          uuid NOT NULL REFERENCES field_defs(id) ON DELETE CASCADE,
    active            boolean NOT NULL DEFAULT true,
    min_value         double precision,
    max_value         double precision,
    cycle_type        text CHECK (cycle_type IN ('each', 'time', 'counter')),
    cycle_unit        text CHECK (cycle_unit IN ('day', 'week', 'month', 'year')),
    cycle_count       double precision CHECK (cycle_count > 0),
    cycle_field_id    uuid REFERENCES field_defs(id) ON DELETE SET NULL,
    required          boolean,
    ticket            boolean,
    ticket_group_id   uuid REFERENCES user_groups(id) ON DELETE SET NULL,
    auto_task         boolean,
    updated_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (infrastructure_id, field_id)
);

-- Verlauf. Nichts wird gelöscht: falsche Einträge werden ungültig gesetzt.
CREATE TABLE IF NOT EXISTS asset_readings (
    id                uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    infrastructure_id uuid NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    field_id          uuid NOT NULL REFERENCES field_defs(id) ON DELETE RESTRICT,
    value             text NOT NULL,
    value_num         double precision,
    unit              text NOT NULL DEFAULT '',
    measured_at       timestamptz NOT NULL DEFAULT now(),
    entered_at        timestamptz NOT NULL DEFAULT now(),
    entered_by        uuid REFERENCES users(id) ON DELETE SET NULL,
    source            text NOT NULL DEFAULT 'manual' CHECK (source IN ('initial', 'maintenance', 'manual', 'import')),
    task_id           uuid REFERENCES maintenance_tasks(id) ON DELETE SET NULL,
    step_id           uuid,
    in_range          boolean,
    meter_reset       boolean NOT NULL DEFAULT false,
    note              text NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    voided_at         timestamptz,
    voided_by         uuid REFERENCES users(id) ON DELETE SET NULL,
    void_reason       text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_asset_readings_series ON asset_readings (infrastructure_id, field_id, measured_at DESC, entered_at DESC)
    WHERE voided_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_asset_readings_step ON asset_readings (step_id) WHERE step_id IS NOT NULL AND voided_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_asset_readings_task ON asset_readings (task_id) WHERE task_id IS NOT NULL;

-- Was ein Eintrag an den Ausgangswerten der Zählerpläne geändert hat (zum Zurücknehmen beim Storno).
CREATE TABLE IF NOT EXISTS asset_reading_shifts (
    reading_id uuid NOT NULL REFERENCES asset_readings(id) ON DELETE CASCADE,
    plan_id    uuid NOT NULL REFERENCES maintenance_plans(id) ON DELETE CASCADE,
    old_base   double precision,
    new_base   double precision,
    shift      double precision NOT NULL DEFAULT 0,
    PRIMARY KEY (reading_id, plan_id)
);

-- Automatische Tickets bei Grenzverletzung: höchstens ein offenes je Anlage und Messgröße.
CREATE TABLE IF NOT EXISTS asset_reading_tickets (
    ticket_id         uuid PRIMARY KEY REFERENCES tickets(id) ON DELETE CASCADE,
    infrastructure_id uuid NOT NULL REFERENCES infrastructure(id) ON DELETE CASCADE,
    field_id          uuid NOT NULL REFERENCES field_defs(id) ON DELETE CASCADE,
    reading_id        uuid
);
CREATE INDEX IF NOT EXISTS idx_asset_reading_tickets_target ON asset_reading_tickets (infrastructure_id, field_id);

ALTER TABLE maintenance_task_steps ADD COLUMN IF NOT EXISTS measure_field_id uuid REFERENCES field_defs(id) ON DELETE SET NULL;
ALTER TABLE maintenance_task_steps ADD COLUMN IF NOT EXISTS measure_infra_id uuid REFERENCES infrastructure(id) ON DELETE SET NULL;
-- Automatisch angehängte Punkte (ohne Vorlage): je Auftrag, Anlage und Messgröße einer.
CREATE UNIQUE INDEX IF NOT EXISTS idx_mts_measure ON maintenance_task_steps (task_id, measure_infra_id, measure_field_id)
    WHERE template_id IS NULL AND measure_field_id IS NOT NULL;
ALTER TABLE maintenance_checklist_template_items ADD COLUMN IF NOT EXISTS measure_field_id uuid REFERENCES field_defs(id) ON DELETE SET NULL;

-- Aufträge, die allein wegen fälliger Messungen entstanden sind: die auslösenden Messgrößen (NULL = sonstige).
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS measure_auto uuid[];
CREATE INDEX IF NOT EXISTS idx_mtask_measure_auto ON maintenance_tasks (infrastructure_id) WHERE measure_auto IS NOT NULL;

-- Zählerbasierte Wartungspläne. counter_mode: every = alle N seit dem Ausgangswert, reach = ab Wert N.
ALTER TABLE maintenance_plans ADD COLUMN IF NOT EXISTS counter_field_id uuid REFERENCES field_defs(id) ON DELETE SET NULL;
ALTER TABLE maintenance_plans ADD COLUMN IF NOT EXISTS counter_mode text NOT NULL DEFAULT 'every' CHECK (counter_mode IN ('every', 'reach'));
ALTER TABLE maintenance_plans ADD COLUMN IF NOT EXISTS counter_every double precision CHECK (counter_every > 0);
ALTER TABLE maintenance_plans ADD COLUMN IF NOT EXISTS counter_base double precision;

-- Recht „Anlagenwerte von Hand eintragen“: zunächst wer Anlagen oder Wartung bearbeiten bzw. abschließen darf.
DO $$
DECLARE pid uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('infrastructure.readings', 'Anlagenwerte eintragen und Zähler zurücksetzen', 'Infrastruktur & Anlagen')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT DISTINCT ON (rp.role_id) rp.role_id, pid, rp.department_id
      FROM role_permissions rp
      JOIN permissions o ON o.id = rp.permission_id AND o.key IN ('infrastructure.edit', 'maintenance.edit', 'maintenance.complete')
     ORDER BY rp.role_id, rp.department_id NULLS FIRST
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, pid FROM roles r WHERE r.key = 'admin'
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT DISTINCT ON (up.user_id) up.user_id, pid, true, up.department_id
      FROM user_permissions up
      JOIN permissions o ON o.id = up.permission_id AND o.key IN ('infrastructure.edit', 'maintenance.edit', 'maintenance.complete')
     WHERE up.granted
     ORDER BY up.user_id, up.department_id NULLS FIRST
    ON CONFLICT (user_id, permission_id) DO NOTHING;
END $$;
