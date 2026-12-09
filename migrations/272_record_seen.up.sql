-- 272_record_seen.up.sql
-- „Neu“-Markierung auf Kacheln (0.82.138, Entwurf 2026-12-09-lesebereich-spalten, Abschnitt 7):
-- wann hat diese Person einen Vorgang zuletzt geöffnet (Lesebereich aufgeklappt oder Detailseite)?
-- Eine fremde Meldung oder ein neuer Vorgang nach diesem Zeitpunkt lässt die Kachel aufleuchten.
-- Es gab bisher keinen Speicher für „gesehen“ je Person und Vorgang (nur die gelesen-Marke der
-- Chats). Kein neues Recht: jede Person verwaltet nur ihre eigenen Zeilen.
--
-- ref_type ist die Art des Vorgangs (fault, ticket, task, maintenance_task). Fehlt die Zeile,
-- gilt für die Person: alles, was älter als 24 Stunden ist, ist gesehen (die Anwendung rechnet das).
CREATE TABLE IF NOT EXISTS record_seen (
    id        uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    user_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    ref_type  text NOT NULL,
    ref_id    uuid NOT NULL,
    seen_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, ref_type, ref_id)
);
CREATE INDEX IF NOT EXISTS record_seen_ref_idx ON record_seen (ref_type, ref_id);

-- Herkunft einer Meldung (0.82.138, Entwurf Abschnitt 5): 'guest_link' = Gast über den Link des
-- Leitstands, ohne Anmeldung. NULL = normal. Die Anzeige kennzeichnet sie und nennt den Autor „Gast“.
ALTER TABLE ticket_actions ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE fault_actions ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE task_actions ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE maintenance_task_actions ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE ticket_comments ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE fault_comments ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE task_comments ADD COLUMN IF NOT EXISTS origin text;
ALTER TABLE maintenance_task_comments ADD COLUMN IF NOT EXISTS origin text;

-- Benutzer "Gast" (wie 'pdh-system' aus Migration 072): inaktiv, ungueltiger Hash, kann sich nie anmelden
-- und taucht in keiner Auswahl auf. Meldungen von Gaesten ueber den Leitstand-Link gehoeren ihm; so
-- zeigen alle Stellen (Vorgang, Verlauf, Export, Copilot, MCP) "Gast" statt des Systemkontos.
INSERT INTO users (id, username, email, password_hash, first_name, last_name, role, active, is_bot)
VALUES ('00000000-0000-4000-8000-00000000d0d2', 'pdh-guest', 'pdh-guest@localhost', '!', 'Gast', '', 'worker', false, true)
ON CONFLICT DO NOTHING;
