-- 251_archive_closed_seen.up.sql
-- Archivfrist ab der Erledigung im PDH (0.82.104).
--
-- Der Nachtlauf zählte die Frist ab dem Abschlussdatum. Bei Vorgängen aus dem
-- Abgleich ist das ein Datum aus dem Fremdsystem, oft Monate alt – sie gingen in
-- der ersten Nacht ins Archiv. Ab jetzt zählt der spätere Zeitpunkt aus
-- Abschlussdatum, closed_seen_at (wann der Vorgang im PDH erledigt wurde) und
-- letztem Zurückholen (archive.Due).
--
--   1. Spalte closed_seen_at an den sechs Arten mit Archiv, geführt durch
--      Auslöser (auch ein noch laufendes älteres Programm hält sie so richtig):
--      gesetzt beim Übergang „nicht erledigt → erledigt“ und beim Anlegen als
--      erledigt (ein mitgegebener Wert gilt, z. B. beim Umwandeln), geleert beim
--      Wiederöffnen; ändert sich danach nur das Datum, bleibt sie.
--   2. Bestand: nur schon erledigte Vorgänge aus dem Abgleich bekommen einen Wert,
--      aus dem Verlauf (Herkunftseintrag bzw. letzter Eintrag, der sie erledigte
--      oder ihnen ein Ende gab). Bei allen anderen bleibt die Spalte leer – für sie
--      gilt die Frist wie bisher.
--   3. Historie bleibt Archiv: Was im Fremdsystem schon vor dem Stichtag des Profils
--      beendet war, wird weiter nach dem echten Enddatum archiviert. Die Regel steht
--      nur in pdh_import_history(); Nachtlauf (archive.Due) und diese Migration fragen
--      sie.
--   4. Einmalig: Vorgänge aus dem Abgleich, die nicht von einer Person archiviert
--      wurden, keine Historie sind und deren Frist danach noch läuft (oder 0 = nie),
--      kommen aus dem Archiv zurück und stehen wieder unter „Erledigt“. Geöffnet
--      wird dabei nichts.
--   5. Verknüpfungen, deren Art nicht zum Datensatz passt, werden anhand des
--      Herkunftseintrags richtiggestellt.
--
-- Alles still: pdh.sync_silent (keine Änderungshinweise) und pdh.sync_origin
-- (nichts auf die Warteliste ins Fremdsystem) gelten für diese Transaktion;
-- updated_at und unarchived_at bleiben unverändert.

SELECT set_config('pdh.sync_silent', '1', true), set_config('pdh.sync_origin', '1', true);

-- ── Spalte und Auslöser ───────────────────────────────────────────────

ALTER TABLE tickets           ADD COLUMN IF NOT EXISTS closed_seen_at timestamptz;
ALTER TABLE faults            ADD COLUMN IF NOT EXISTS closed_seen_at timestamptz;
ALTER TABLE tasks             ADD COLUMN IF NOT EXISTS closed_seen_at timestamptz;
ALTER TABLE maintenance_tasks ADD COLUMN IF NOT EXISTS closed_seen_at timestamptz;
ALTER TABLE setup_times       ADD COLUMN IF NOT EXISTS closed_seen_at timestamptz;
ALTER TABLE downtimes         ADD COLUMN IF NOT EXISTS closed_seen_at timestamptz;

-- Arten mit Status: die Argumente sind die erledigten Status (archive.Kinds, DoneCond).
CREATE OR REPLACE FUNCTION pdh_closed_seen_status() RETURNS trigger AS $$
BEGIN
    IF NEW.status::text <> ALL (TG_ARGV) THEN
        NEW.closed_seen_at := NULL;
    ELSIF TG_OP = 'INSERT' THEN
        NEW.closed_seen_at := COALESCE(NEW.closed_seen_at, now());
    ELSIF OLD.status::text <> ALL (TG_ARGV) THEN
        NEW.closed_seen_at := COALESCE(NEW.closed_seen_at, now());
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Rüstzeit, Ordnung & Sauberkeit und Stillstand: erledigt = Ende gesetzt.
CREATE OR REPLACE FUNCTION pdh_closed_seen_end() RETURNS trigger AS $$
BEGIN
    IF NEW.ended_at IS NULL THEN
        NEW.closed_seen_at := NULL;
    ELSIF TG_OP = 'INSERT' THEN
        NEW.closed_seen_at := COALESCE(NEW.closed_seen_at, now());
    ELSIF OLD.ended_at IS NULL THEN
        NEW.closed_seen_at := COALESCE(NEW.closed_seen_at, now());
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_pdh_closed_seen ON tickets;
CREATE TRIGGER trg_pdh_closed_seen BEFORE INSERT OR UPDATE ON tickets
    FOR EACH ROW EXECUTE FUNCTION pdh_closed_seen_status('resolved', 'closed');
DROP TRIGGER IF EXISTS trg_pdh_closed_seen ON faults;
CREATE TRIGGER trg_pdh_closed_seen BEFORE INSERT OR UPDATE ON faults
    FOR EACH ROW EXECUTE FUNCTION pdh_closed_seen_status('resolved', 'closed');
DROP TRIGGER IF EXISTS trg_pdh_closed_seen ON tasks;
CREATE TRIGGER trg_pdh_closed_seen BEFORE INSERT OR UPDATE ON tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_closed_seen_status('resolved', 'closed');
DROP TRIGGER IF EXISTS trg_pdh_closed_seen ON maintenance_tasks;
CREATE TRIGGER trg_pdh_closed_seen BEFORE INSERT OR UPDATE ON maintenance_tasks
    FOR EACH ROW EXECUTE FUNCTION pdh_closed_seen_status('done', 'skipped');
DROP TRIGGER IF EXISTS trg_pdh_closed_seen ON setup_times;
CREATE TRIGGER trg_pdh_closed_seen BEFORE INSERT OR UPDATE ON setup_times
    FOR EACH ROW EXECUTE FUNCTION pdh_closed_seen_end();
DROP TRIGGER IF EXISTS trg_pdh_closed_seen ON downtimes;
CREATE TRIGGER trg_pdh_closed_seen BEFORE INSERT OR UPDATE ON downtimes
    FOR EACH ROW EXECUTE FUNCTION pdh_closed_seen_end();

-- Die Spalte ist keine Angabe für Anwender: sonst stünde in jedem Hinweis zu einem
-- Abschluss zusätzlich „weitere Angaben geändert“ (Stand wie Migration 158).
CREATE OR REPLACE FUNCTION pdh_queue_record_update() RETURNS trigger AS $$
DECLARE
    cols TEXT[];
    o JSONB;
    n JSONB;
BEGIN
    IF current_setting('pdh.sync_silent', true) = '1' THEN
        RETURN NEW;
    END IF;
    SELECT array_agg(nv.key ORDER BY nv.key),
           jsonb_object_agg(nv.key, ov.value),
           jsonb_object_agg(nv.key, nv.value)
      INTO cols, o, n
      FROM jsonb_each(to_jsonb(NEW)) nv
      JOIN jsonb_each(to_jsonb(OLD)) ov ON ov.key = nv.key
     WHERE nv.value IS DISTINCT FROM ov.value
       AND nv.key NOT IN ('updated_at', 'search_vector', 'embedding', 'record_image_attachment_id', 'closed_seen_at')
       AND nv.key NOT LIKE 'ai\_%'
       AND nv.key NOT LIKE 'analysis%';
    IF cols IS NULL THEN
        RETURN NEW;
    END IF;
    INSERT INTO record_change_queue (module, record_id, kind, fields, old_values, new_values)
    VALUES (TG_ARGV[0], NEW.id, 'update', cols, o, n);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ── Historie aus dem Fremdsystem ─────────────────────────────────────────

-- Zeitpunkt aus einem gemerkten Fremdwert; leer oder unlesbar: NULL, nie ein Fehler.
CREATE OR REPLACE FUNCTION pdh_seen_time(p_value text) RETURNS timestamptz AS $$
BEGIN
    IF COALESCE(p_value, '') !~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$' THEN
        RETURN NULL;
    END IF;
    RETURN p_value::timestamptz;
EXCEPTION WHEN data_exception THEN
    RETURN NULL;
END;
$$ LANGUAGE plpgsql STABLE;

-- Ist der Vorgang (Art p_kind wie in archive.Kinds, Abschluss p_closed) Historie? Dann
-- zählt für das Archiv sein echtes Enddatum, nicht die Übernahme ins PDH. Zum Ändern der
-- Regel reicht eine neue Migration, die diese Funktion ersetzt.
--   Verknüpft: beendet vor dem Stichtag des Profils (notify_from; ohne Stichtag vor dem
--   Tag der Übernahme) und nach den zuletzt gesehenen Werten im Fremdsystem beendet.
--   Beendet heißt: „Beendet am“ ist zugeordnet und gesetzt – ganz gleich, was der Status
--   sagt („Beendet am“ gewinnt, und der Status kann falsch übersetzt sein). Nur ohne
--   gesetztes „Beendet am“ zählt ein abgeschlossener Status. Ein Stillstand, den der
--   Abgleich zu einer Störmeldung führt, folgt deren Verknüpfung (Stillstand Ende).
--   Mit dem Stichtag verglichen wird das Ende aus dem Fremdsystem – nicht eines, das jemand
--   im PDH berichtigt hat; p_closed nur, wenn das Fremdsystem keines (Lesbares) nennt.
--   Profil gelöscht: beendet vor dem Tag der Übernahme. Kein Import: nie.
CREATE OR REPLACE FUNCTION pdh_import_history(p_kind text, p_id uuid, p_closed timestamptz) RETURNS boolean AS $$
    SELECT COALESCE(
        (SELECT bool_and(COALESCE(pdh_seen_time(CASE WHEN p_kind = 'downtime' AND l.ref_type = 'fault'
                                                     THEN l.seen_values->>'downtime_end' ELSE l.seen_values->>'closed_at' END), p_closed)
                             < COALESCE(p.notify_from, date_trunc('day', l.created_at))
                         AND CASE WHEN p_kind = 'downtime' AND l.ref_type = 'fault'
                                  THEN COALESCE(l.seen_values->>'downtime_end', '') <> ''
                                  ELSE COALESCE(l.seen_values->>'closed_at', '') <> ''
                                       OR (p_kind IN ('ticket', 'fault')
                                           AND COALESCE(l.seen_values->>'status', '') IN ('resolved', 'closed')) END)
           FROM sync_links l JOIN sync_profiles p ON p.id = l.profile_id
          WHERE (l.ref_type = p_kind AND l.ref_id = p_id)
             OR (p_kind = 'setup' AND l.ref_type = 'clean' AND l.ref_id = p_id)
             OR (p_kind = 'downtime' AND l.ref_type = 'fault'
                 AND l.ref_id = (SELECT d.fault_id FROM downtimes d WHERE d.id = p_id))),
        (SELECT p_closed < date_trunc('day', max(h.created_at)) FROM record_history h
          WHERE h.ref_type = p_kind AND h.ref_id = p_id AND h.action = 'sync_origin'),
        (SELECT p_closed < date_trunc('day', d.created_at) FROM downtimes d
          WHERE p_kind = 'downtime' AND d.id = p_id AND d.origin = 'sync'),
        false)
$$ LANGUAGE sql STABLE;

-- ── Verknüpfungen mit falscher Art ───────────────────────────────────────

-- Eine nur vorgemerkte Verknüpfung behielt ihre Art, wenn die Regeln inzwischen eine
-- andere ergaben und der Datensatz als diese angelegt wurde – der Abgleich suchte ihn
-- danach im falschen Bestand („Datensatz im PDH nicht mehr vorhanden“). Was der Datensatz
-- ist, sagt sein Herkunftseintrag (Profil und Schlüssel am Anfang des Texts). Statt des
-- Endzustands steht danach „Übernahme unterbrochen“: so liest der nächste Lauf die Zeile
-- wieder, auch wenn sie sich im Fremdsystem nicht mehr ändert.
UPDATE sync_links l
   SET ref_type = n.kind, seen_mark = '', updated_at = now(),
       last_error = CASE WHEN l.last_error IN ('', 'Datensatz im PDH nicht mehr vorhanden') THEN 'Übernahme unterbrochen' ELSE l.last_error END
  FROM record_history h
 CROSS JOIN LATERAL (SELECT CASE h.ref_type
            WHEN 'ticket' THEN (SELECT 'ticket' FROM tickets x WHERE x.id = h.ref_id)
            WHEN 'fault' THEN (SELECT 'fault' FROM faults x WHERE x.id = h.ref_id)
            WHEN 'setup' THEN (SELECT x.kind FROM setup_times x WHERE x.id = h.ref_id)
            WHEN 'downtime' THEN (SELECT 'downtime' FROM downtimes x WHERE x.id = h.ref_id) END AS kind) n
 WHERE h.action = 'sync_origin' AND h.ref_id = l.ref_id
   AND left(h.message, length(l.profile_id::text || '|' || l.foreign_key || '|')) = l.profile_id::text || '|' || l.foreign_key || '|'
   AND n.kind IS NOT NULL AND n.kind <> l.ref_type;

-- ── Bestand: Vorgänge aus dem Abgleich ───────────────────────────────────

-- Je Vorgang mit Herkunftseintrag, ein Durchgang durch den Verlauf:
--   seen_at        im PDH erledigt: der spätere Zeitpunkt aus Herkunftseintrag
--                  (gleich erledigt angelegt) und letztem Eintrag, der ihn erledigte
--                  oder ihm ein Ende gab. Wer erst beim Umwandeln sein Ende bekam
--                  (Ticket → Rüstzeit), hat nur den Eintrag „umgestellt“. created_at
--                  der Vorgänge ist das Datum des Fremdsystems und zählt nicht.
--   hand_archived  zuletzt von einer Person archiviert („Datensatz archiviert“)
--   hand_closed    den letzten Abschluss schrieb eine Person
CREATE TEMP TABLE pdh_import_seen ON COMMIT DROP AS
WITH imp AS MATERIALIZED (
    SELECT DISTINCT ref_type, ref_id FROM record_history
     WHERE action = 'sync_origin' AND ref_type IN ('ticket', 'fault', 'setup', 'downtime')
), h AS (
    SELECT r.ref_type, r.ref_id, r.id, r.action, r.created_at,
           (r.created_by IS NOT NULL AND NOT COALESCE(u.is_bot, false)) AS person,
           (r.field_name = 'status' AND r.new_value IN ('resolved', 'closed', 'done', 'fault')) AS done_status,
           (r.field_name = 'ended_at' AND COALESCE(r.new_value, '') <> '')
               OR (r.field_name = 'closed_at' AND r.action = 'sync' AND COALESCE(r.new_value, '') <> ''
                   AND COALESCE(r.message, '') NOT LIKE 'Beendet am nicht übernommen: %') AS got_end
      FROM record_history r
      JOIN imp ON imp.ref_type = r.ref_type AND imp.ref_id = r.ref_id
      LEFT JOIN users u ON u.id = r.created_by
)
SELECT ref_type, ref_id,
       GREATEST(max(created_at) FILTER (WHERE action = 'sync_origin'),
                COALESCE(max(created_at) FILTER (WHERE done_status OR got_end),
                         max(created_at) FILTER (WHERE action = 'moved'))) AS seen_at,
       max(created_at) FILTER (WHERE action = 'archive' AND person) AS hand_archived,
       COALESCE((array_agg(person ORDER BY created_at DESC, id DESC) FILTER (WHERE done_status))[1], false) AS hand_closed
  FROM h
 GROUP BY ref_type, ref_id;

-- Stillstände, die der Abgleich zu einer Störmeldung führt, haben keinen eigenen
-- Herkunftseintrag; created_at ist bei ihnen der Zeitpunkt im PDH. Das Ende kann
-- später gekommen sein (Verlauf der Störmeldung). Hat ihn eine Person archiviert, steht
-- das in seinem eigenen Verlauf.
INSERT INTO pdh_import_seen (ref_type, ref_id, seen_at, hand_archived, hand_closed)
SELECT 'downtime', d.id,
       GREATEST(d.created_at, (SELECT max(r.created_at) FROM record_history r
                                WHERE r.ref_type = 'fault' AND r.ref_id = d.fault_id AND r.action = 'sync'
                                  AND r.field_name = 'downtime_end' AND COALESCE(r.new_value, '') <> '')),
       (SELECT max(r.created_at) FROM record_history r JOIN users u ON u.id = r.created_by
         WHERE r.ref_type = 'downtime' AND r.ref_id = d.id AND r.action = 'archive' AND NOT u.is_bot),
       false
  FROM downtimes d
 WHERE d.origin = 'sync' AND d.ended_at IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM pdh_import_seen s WHERE s.ref_type = 'downtime' AND s.ref_id = d.id);

ANALYZE pdh_import_seen;

UPDATE tickets t SET closed_seen_at = s.seen_at FROM pdh_import_seen s
 WHERE s.ref_type = 'ticket' AND s.ref_id = t.id AND t.status::text IN ('resolved', 'closed');
UPDATE faults t SET closed_seen_at = s.seen_at FROM pdh_import_seen s
 WHERE s.ref_type = 'fault' AND s.ref_id = t.id AND t.status::text IN ('resolved', 'closed');
UPDATE setup_times t SET closed_seen_at = s.seen_at FROM pdh_import_seen s
 WHERE s.ref_type = 'setup' AND s.ref_id = t.id AND t.ended_at IS NOT NULL;
UPDATE downtimes t SET closed_seen_at = s.seen_at FROM pdh_import_seen s
 WHERE s.ref_type = 'downtime' AND s.ref_id = t.id AND t.ended_at IS NOT NULL;

-- ── Zu früh Archiviertes zurück nach „Erledigt“ ───────────────────────

-- Tage bis zum Archivieren je Art wie im Programm (archiveDaysSetting): ohne Eintrag
-- oder unlesbar 10, begrenzt auf 0 bis 3650; 0 = nie.
CREATE TEMP TABLE pdh_archive_days ON COMMIT DROP AS
SELECT k.ref_type,
       COALESCE((SELECT CASE WHEN btrim(a.value) ~ '^[+-]?[0-9]{1,18}$'
                             THEN LEAST(GREATEST(btrim(a.value)::bigint, 0), 3650)::int ELSE 10 END
                   FROM app_settings a WHERE a.key = k.setting), 10) AS days
  FROM (VALUES ('ticket', 'archive_days_ticket'), ('fault', 'archive_days_fault'),
               ('setup', 'archive_days_setup'), ('downtime', 'archive_days_downtime')) AS k(ref_type, setting);

-- „Nicht von einer Person archiviert“: archived_by ist leer oder ein technischer
-- Benutzer, kein Eintrag „Datensatz archiviert“ einer Person zu diesem Archivieren,
-- nicht im Leitstand verworfen. Historie bleibt, auch bei 0 Tagen. Ohne archived_by
-- (ältere Versionen archivierten beim Abschluss) entscheidet, wer den Vorgang erledigt
-- hat. Bedingung der Frist wie archive.Due – was hier zurückkommt, archiviert der
-- nächste Nachtlauf nicht wieder.
WITH back AS (
    UPDATE tickets t SET archived_at = NULL, archived_by = NULL
      FROM pdh_import_seen s, pdh_archive_days d
     WHERE s.ref_type = 'ticket' AND s.ref_id = t.id AND d.ref_type = s.ref_type
       AND t.archived_at IS NOT NULL AND t.status::text IN ('resolved', 'closed')
       AND (CASE WHEN t.archived_by IS NULL THEN NOT s.hand_closed
                 ELSE EXISTS (SELECT 1 FROM users u WHERE u.id = t.archived_by AND u.is_bot) END)
       AND (s.hand_archived IS NULL OR s.hand_archived < t.archived_at - interval '1 minute')
       AND COALESCE(t.resolution, '') NOT LIKE 'Verworfen: %'
       AND NOT pdh_import_history('ticket', t.id, COALESCE(t.resolved_at, t.updated_at))
       AND (d.days = 0 OR GREATEST(COALESCE(t.resolved_at, t.updated_at), t.closed_seen_at, t.unarchived_at)
                          >= now() - make_interval(days => d.days))
    RETURNING 'ticket'::text AS ref_type, t.id)
INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
SELECT ref_type, id, 'unarchive', 'Zu früh archiviert, steht wieder unter „Erledigt“: Die Frist zählt jetzt ab der Übernahme ins PDH (Update 0.82.104)',
       (SELECT id FROM users WHERE id = '00000000-0000-4000-8000-00000000d0d1')
  FROM back;

WITH back AS (
    UPDATE faults t SET archived_at = NULL, archived_by = NULL
      FROM pdh_import_seen s, pdh_archive_days d
     WHERE s.ref_type = 'fault' AND s.ref_id = t.id AND d.ref_type = s.ref_type
       AND t.archived_at IS NOT NULL AND t.status::text IN ('resolved', 'closed')
       AND (CASE WHEN t.archived_by IS NULL THEN NOT s.hand_closed
                 ELSE EXISTS (SELECT 1 FROM users u WHERE u.id = t.archived_by AND u.is_bot) END)
       AND (s.hand_archived IS NULL OR s.hand_archived < t.archived_at - interval '1 minute')
       AND COALESCE(t.resolution, '') NOT LIKE 'Verworfen: %'
       AND NOT pdh_import_history('fault', t.id, COALESCE(t.resolved_at, t.updated_at))
       AND (d.days = 0 OR GREATEST(COALESCE(t.resolved_at, t.updated_at), t.closed_seen_at, t.unarchived_at)
                          >= now() - make_interval(days => d.days))
    RETURNING 'fault'::text AS ref_type, t.id)
INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
SELECT ref_type, id, 'unarchive', 'Zu früh archiviert, steht wieder unter „Erledigt“: Die Frist zählt jetzt ab der Übernahme ins PDH (Update 0.82.104)',
       (SELECT id FROM users WHERE id = '00000000-0000-4000-8000-00000000d0d1')
  FROM back;

WITH back AS (
    UPDATE setup_times t SET archived_at = NULL, archived_by = NULL
      FROM pdh_import_seen s, pdh_archive_days d
     WHERE s.ref_type = 'setup' AND s.ref_id = t.id AND d.ref_type = s.ref_type
       AND t.archived_at IS NOT NULL AND t.ended_at IS NOT NULL
       AND (CASE WHEN t.archived_by IS NULL THEN NOT s.hand_closed
                 ELSE EXISTS (SELECT 1 FROM users u WHERE u.id = t.archived_by AND u.is_bot) END)
       AND (s.hand_archived IS NULL OR s.hand_archived < t.archived_at - interval '1 minute')
       AND NOT pdh_import_history('setup', t.id, t.ended_at)
       AND (d.days = 0 OR GREATEST(t.ended_at, t.closed_seen_at, t.unarchived_at) >= now() - make_interval(days => d.days))
    RETURNING 'setup'::text AS ref_type, t.id)
INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
SELECT ref_type, id, 'unarchive', 'Zu früh archiviert, steht wieder unter „Erledigt“: Die Frist zählt jetzt ab der Übernahme ins PDH (Update 0.82.104)',
       (SELECT id FROM users WHERE id = '00000000-0000-4000-8000-00000000d0d1')
  FROM back;

WITH back AS (
    UPDATE downtimes t SET archived_at = NULL, archived_by = NULL
      FROM pdh_import_seen s, pdh_archive_days d
     WHERE s.ref_type = 'downtime' AND s.ref_id = t.id AND d.ref_type = s.ref_type
       AND t.archived_at IS NOT NULL AND t.ended_at IS NOT NULL
       AND (CASE WHEN t.archived_by IS NULL THEN NOT s.hand_closed
                 ELSE EXISTS (SELECT 1 FROM users u WHERE u.id = t.archived_by AND u.is_bot) END)
       AND (s.hand_archived IS NULL OR s.hand_archived < t.archived_at - interval '1 minute')
       AND NOT pdh_import_history('downtime', t.id, t.ended_at)
       AND (d.days = 0 OR GREATEST(t.ended_at, t.closed_seen_at, t.unarchived_at) >= now() - make_interval(days => d.days))
    RETURNING 'downtime'::text AS ref_type, t.id)
INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
SELECT ref_type, id, 'unarchive', 'Zu früh archiviert, steht wieder unter „Erledigt“: Die Frist zählt jetzt ab der Übernahme ins PDH (Update 0.82.104)',
       (SELECT id FROM users WHERE id = '00000000-0000-4000-8000-00000000d0d1')
  FROM back;
