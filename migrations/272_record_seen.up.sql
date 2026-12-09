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
