-- Zuständigkeit nach Kategorie (0.82.101, Entwurf Abschnitt 4, Festlegung 10).
-- Eine Kategorie kann eine zugewiesene Gruppe, eine zugewiesene Person und eine
-- Verantwortliche tragen; ebenso ein Eintrag der Zuordnungsliste „Kategorie“ eines
-- Abgleich-Profils (überschreibt dort die Vorgabe der Kategorie). Kein neues Recht
-- (Kategorien: categories.manage, Abgleich: sync.edit).
ALTER TABLE categories
    ADD COLUMN IF NOT EXISTS assign_group_id     uuid REFERENCES user_groups(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS assign_user_id      uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS responsible_user_id uuid REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE sync_map_entries
    ADD COLUMN IF NOT EXISTS assign_group_id     uuid REFERENCES user_groups(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS assign_user_id      uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS responsible_user_id uuid REFERENCES users(id) ON DELETE SET NULL;

-- Bekommt ein Ticket oder eine Störmeldung eine Kategorie (auf jedem Weg: Anlegen,
-- Chip an der Detailseite, App, Terminal, Schnittstelle), füllt der Auslöser die
-- noch LEEREN Felder Gruppe, Person und Verantwortliche mit den Angaben der
-- Kategorie. Überschrieben wird nie. Nur aktive Gruppen und Personen zählen.
-- Der Abgleich rechnet die Zuständigkeit schon vor dem Anlegen (Zuordnungsliste
-- vor Kategorie); der Auslöser findet die Felder dann gefüllt und ändert nichts.
-- Ist der Vorgang inzwischen weg, trifft das UPDATE keine Zeile – das Einfügen
-- der Kategorie scheitert daran nie. Die Hinweise (record_change_queue) folgen
-- dem UPDATE wie bei jeder Zuweisung, still unter pdh.sync_silent.
CREATE OR REPLACE FUNCTION pdh_category_assign() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    c_name  text;
    c_group uuid;
    c_user  uuid;
    c_resp  uuid;
    n       integer := 0;
BEGIN
    IF NEW.module NOT IN ('ticket', 'fault') THEN
        RETURN NULL;
    END IF;
    SELECT c.name,
           (SELECT g.id FROM user_groups g WHERE g.id = c.assign_group_id AND g.active),
           (SELECT u.id FROM users u WHERE u.id = c.assign_user_id AND u.active),
           (SELECT u.id FROM users u WHERE u.id = c.responsible_user_id AND u.active)
      INTO c_name, c_group, c_user, c_resp
      FROM categories c WHERE c.id = NEW.category_id;
    IF NOT FOUND OR (c_group IS NULL AND c_user IS NULL AND c_resp IS NULL) THEN
        RETURN NULL;
    END IF;
    IF NEW.module = 'ticket' THEN
        UPDATE tickets SET assigned_group_id = COALESCE(assigned_group_id, c_group),
                           assigned_to = COALESCE(assigned_to, c_user),
                           responsible_to = COALESCE(responsible_to, c_resp),
                           updated_at = now()
         WHERE id = NEW.record_id
           AND ((assigned_group_id IS NULL AND c_group IS NOT NULL)
             OR (assigned_to IS NULL AND c_user IS NOT NULL)
             OR (responsible_to IS NULL AND c_resp IS NOT NULL));
    ELSE
        UPDATE faults SET assigned_group_id = COALESCE(assigned_group_id, c_group),
                          assigned_to = COALESCE(assigned_to, c_user),
                          responsible_to = COALESCE(responsible_to, c_resp),
                          updated_at = now()
         WHERE id = NEW.record_id
           AND ((assigned_group_id IS NULL AND c_group IS NOT NULL)
             OR (assigned_to IS NULL AND c_user IS NOT NULL)
             OR (responsible_to IS NULL AND c_resp IS NOT NULL));
    END IF;
    GET DIAGNOSTICS n = ROW_COUNT;
    IF n > 0 THEN
        INSERT INTO record_history (ref_type, ref_id, action, field_name, message, created_by)
        VALUES (NEW.module, NEW.record_id, 'assign', 'category',
                'Zuständigkeit aus Kategorie „' || c_name || '“', NEW.created_by);
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS trg_record_categories_assign ON record_categories;
CREATE TRIGGER trg_record_categories_assign AFTER INSERT ON record_categories
    FOR EACH ROW EXECUTE FUNCTION pdh_category_assign();
