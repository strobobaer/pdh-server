-- 429_extra_role.up.sql
-- Zusatzrolle (0.82.306): neben der normalen Rolle eine zweite Auswahl am Benutzer – „Keyuser“ (Bereichsadministrator seiner
-- Abteilung) oder „Administrator“ (alle Rechte, aber immer mit Stammabteilung und Kennwortabfrage außerhalb davon).
--
-- 1. Spalten am Benutzer: Art der Zusatzrolle, die Abteilung, für die sie vergeben wurde, die gewählten Bereiche (nur Keyuser),
--    wer sie wann vergeben hat. Die Zusatzrolle gilt nur, solange users.department_id noch die Abteilung der Vergabe ist.
-- 2. Ein Abteilungswechsel (auch das Löschen der Abteilung), das Stilllegen des Kontos und die Rolle „admin“ entziehen die
--    Zusatzrolle sofort – in der Datenbank, nicht erst im Programm (die Spalten werden geleert: sie lebt nie still wieder auf).
-- 3. Neue Rechte: Zusatzrolle „Administrator“ ernennen/entziehen (users.extra_role_admin) und Zusatzrolle „Keyuser“
--    ernennen/entziehen (users.extra_role_keyuser). Beide nur überall, nur Rolle admin (neue Funktion: niemand verliert etwas).
--    Die Vorgesetzten einer Abteilung ernennen Keyuser ihrer Abteilung auch ohne das Recht (Prüfung im Programm).
-- Wiederholbar.

ALTER TABLE users ADD COLUMN IF NOT EXISTS extra_role text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS extra_role_dept_id uuid;
ALTER TABLE users ADD COLUMN IF NOT EXISTS extra_role_areas text[] NOT NULL DEFAULT '{}';
ALTER TABLE users ADD COLUMN IF NOT EXISTS extra_role_by uuid;
ALTER TABLE users ADD COLUMN IF NOT EXISTS extra_role_at timestamptz;

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'users_extra_role_check') THEN
        ALTER TABLE users ADD CONSTRAINT users_extra_role_check CHECK (extra_role IS NULL OR extra_role IN ('keyuser', 'admin'));
    END IF;
END $$;

CREATE OR REPLACE FUNCTION users_extra_role_dept_guard() RETURNS trigger AS $$
BEGIN
    IF OLD.extra_role IS NOT NULL AND NEW.extra_role IS NOT DISTINCT FROM OLD.extra_role
       AND (NEW.department_id IS DISTINCT FROM OLD.department_id OR NEW.active IS NOT TRUE OR NEW.role::text = 'admin') THEN
        INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message)
        VALUES ('user', OLD.id, 'update', 'Zusatzrolle', OLD.extra_role, '',
                CASE WHEN NEW.department_id IS DISTINCT FROM OLD.department_id THEN 'Zusatzrolle automatisch entzogen (Abteilungswechsel)'
                     WHEN NEW.role::text = 'admin' THEN 'Zusatzrolle automatisch entzogen (Rolle Administrator)'
                     ELSE 'Zusatzrolle automatisch entzogen (Konto stillgelegt)' END);
        NEW.extra_role := NULL;
        NEW.extra_role_dept_id := NULL;
        NEW.extra_role_areas := '{}';
        NEW.extra_role_by := NULL;
        NEW.extra_role_at := NULL;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;

-- Nicht „UPDATE OF department_id“: das Programm setzt meist nur den Abteilungsnamen (users.department), die Kennung zieht
-- erst die Auslösung trg_pdh_users_department_sync nach. Diese hier heißt später im Alphabet und sieht damit das Endergebnis.
DROP TRIGGER IF EXISTS users_extra_role_dept ON users;
CREATE TRIGGER users_extra_role_dept BEFORE UPDATE ON users
    FOR EACH ROW WHEN (OLD.extra_role IS NOT NULL AND (OLD.department_id IS DISTINCT FROM NEW.department_id
                       OR NEW.active IS NOT TRUE OR NEW.role::text = 'admin'))
    EXECUTE FUNCTION users_extra_role_dept_guard();

INSERT INTO permissions (key, label, category) VALUES
    ('users.extra_role_admin', 'Zusatzrolle „Administrator“ ernennen und entziehen', 'System & Sicherheit'),
    ('users.extra_role_keyuser', 'Zusatzrolle „Keyuser“ ernennen und entziehen', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin' AND p.key IN ('users.extra_role_admin', 'users.extra_role_keyuser')
ON CONFLICT (role_id, permission_id) DO NOTHING;
