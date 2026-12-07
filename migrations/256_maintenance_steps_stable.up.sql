-- 256_maintenance_steps_stable.up.sql – Prüfpunkte je Auftrag eindeutig
-- (Rundgang und Wartung unterbrechen, Teil 1, Entwurf 2026-12-05).
--
-- Bisher wurden die Prüfpunkte eines Wartungsauftrags beim Öffnen angelegt; öffneten
-- zwei Geräte gleichzeitig, entstanden doppelte Punkte. Diese Migration
--   1. legt version (Zähler gegen stilles Überschreiben) und updated_by an,
--   2. führt vorhandene Doppel zusammen, ohne Fotos zu verlieren:
--      es bleibt je Schlüssel der Punkt mit Wert bzw. Haken, sonst der mit Foto, sonst
--      der zuletzt erfasste (checked_at), sonst der älteste (created_at, dann id).
--      Fotos (attachments 'maint_check_result') und App-Merker (app_steps.result_id)
--      der entfernten Punkte hängen danach am verbleibenden; die Kennung jedes
--      entfernten Punkts zeigt über app_id_aliases ('maintenance_step') auf ihn; ein
--      dabei nicht übernommener, abweichender Wert oder Haken steht im Verlauf des Auftrags,
--   3. verhindert neue Doppel mit zwei eindeutigen Indizes:
--      Plan-Punkte je (Auftrag, Plan-Checkliste, Vorlagenpunkt) und
--      Zusatz-Checklisten je (Auftrag, Checkliste, Vorlagenpunkt).
-- Keine Doppel und unberührt: Punkte ohne Vorlagenpunkt (frei angelegt) und Punkte
-- mit Station ohne Plan-Checkliste – dieselbe Checkliste darf an mehreren Stationen
-- eines Rundgangs stehen; wird die Station aus dem Plan entfernt, wird
-- plan_checklist_id NULL (ON DELETE SET NULL), die Punkte bleiben verschieden.
-- Deshalb gelten Aufräumen und idx_mts_extra_item nur für Punkte ohne Station
-- (Zusatz-Checklisten): Messwerte verschiedener Stationen bleiben getrennt erhalten,
-- und das Entfernen einer Station oder Checkliste scheitert nie am Index.
-- Läuft in der Transaktion der Migration (kein CONCURRENTLY); ADD COLUMN sperrt die
-- Tabelle bis zum Ende, so kommt zwischen Aufräumen und Index kein neues Doppel dazu.

ALTER TABLE maintenance_task_steps
    ADD COLUMN IF NOT EXISTS version    integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS updated_by uuid REFERENCES users(id) ON DELETE SET NULL;

-- Kandidaten: nur Schlüssel, die mehr als einmal vorkommen (Schlüsselbereich genau
-- wie die beiden Indizes unten).
CREATE TEMP TABLE _mts_merge ON COMMIT DROP AS
WITH keyed AS (
    SELECT s.id, s.task_id, s.label, s.value, s.done, s.checked_at, s.checked_by, s.created_at,
           s.plan_checklist_id                                          AS k_pcl,
           CASE WHEN s.plan_checklist_id IS NULL THEN s.template_id END AS k_tpl,
           s.template_item_id                                           AS k_item,
           COUNT(*) OVER (PARTITION BY s.task_id, s.plan_checklist_id,
                          CASE WHEN s.plan_checklist_id IS NULL THEN s.template_id END,
                          s.template_item_id)                           AS n
    FROM maintenance_task_steps s
    WHERE s.template_item_id IS NOT NULL
      AND (s.plan_checklist_id IS NOT NULL
           OR (s.template_id IS NOT NULL AND s.station_infra_id IS NULL AND s.station_name = ''))
), dup AS (
    SELECT k.*,
           EXISTS (SELECT 1 FROM attachments a
                    WHERE a.ref_type = 'maint_check_result' AND a.ref_id = k.id) AS has_photo
    FROM keyed k
    WHERE k.n > 1
)
SELECT d.id, d.task_id, d.label, d.value, d.done, d.checked_at, d.checked_by,
       FIRST_VALUE(d.id) OVER w AS winner_id,
       ROW_NUMBER()      OVER w AS rn
FROM dup d
WINDOW w AS (PARTITION BY d.task_id, d.k_pcl, d.k_tpl, d.k_item
             ORDER BY (d.value <> '' OR d.done) DESC, d.has_photo DESC,
                      d.checked_at DESC NULLS LAST, d.created_at, d.id);

-- Fotos der entfernten Punkte an den verbleibenden.
UPDATE attachments a SET ref_id = m.winner_id
FROM _mts_merge m
WHERE m.rn > 1 AND a.ref_type = 'maint_check_result' AND a.ref_id = m.id;

-- App-Merker („Punkt nicht mehr gespeichert“) auf den verbleibenden Punkt.
UPDATE app_steps st SET result_id = m.winner_id
FROM _mts_merge m
WHERE m.rn > 1 AND st.result_id = m.id;

-- Kennung des entfernten Punkts → verbleibender Punkt. Kennungen liegen auch außerhalb
-- der Datenbank (Warteschlange der App bis 90 Tage offline, offene Assistenten); so
-- lassen sie sich später noch auflösen. Muster wie die App-Aliase der Störmeldungen
-- (target_type = Art, hier 'maintenance_step'); kein Aufräumen, kein Fremdschlüssel.
INSERT INTO app_id_aliases (id, target_type, target_id)
SELECT m.id, 'maintenance_step', m.winner_id
FROM _mts_merge m
WHERE m.rn > 1
ON CONFLICT (id) DO NOTHING;

-- Ein erfasster Wert, der abweicht und nicht bleibt, geht nicht still verloren. Der
-- Eintrag ist eine Handlung des Systems (created_by leer); wer den Wert erfasst hatte,
-- steht im Text. Der Text beginnt nie mit „ (appReplayHint liest solche Einträge).
-- Längen: field_name ist VARCHAR(100) → Beschriftung auf 100 Zeichen gekürzt (left zählt
-- Zeichen, wie VARCHAR); ref_type/action sind feste kurze Werte; old_value, new_value und
-- message sind TEXT – dort steht die Beschriftung vollständig.
-- Beide Seiten nennen Haken und Wert („☑ 12,4“ / „☐ 12,4“, abgehakt ohne Wert „☑“, leer „☐“), damit auch ein
-- abweichender Haken bei gleichem Wert erkennbar bleibt.
INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
SELECT 'maintenance_task', l.task_id, 'update', COALESCE(NULLIF(left(l.label, 100), ''), 'Prüfpunkt'), l.shown, w.shown,
       'Doppelter Prüfpunkt „' || COALESCE(NULLIF(l.label, ''), 'Prüfpunkt') || '“ zusammengeführt: Wert „' || l.shown || '“'
         || COALESCE(' (erfasst ' || NULLIF(concat_ws(' ',
                to_char(l.checked_at AT TIME ZONE 'Europe/Berlin', 'DD.MM.YYYY HH24:MI'),
                'von ' || NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), '')), '') || ')', '')
         || ' nicht übernommen, es gilt „' || w.shown || '“.',
       NULL
FROM (SELECT m.*, CASE WHEN m.done THEN '☑' ELSE '☐' END || CASE WHEN m.value <> '' THEN ' ' || m.value ELSE '' END AS shown
      FROM _mts_merge m) l
JOIN (SELECT m.*, CASE WHEN m.done THEN '☑' ELSE '☐' END || CASE WHEN m.value <> '' THEN ' ' || m.value ELSE '' END AS shown
      FROM _mts_merge m) w ON w.id = l.winner_id
LEFT JOIN users u ON u.id = l.checked_by
WHERE l.rn > 1 AND (l.value <> '' OR l.done)
  AND (l.value IS DISTINCT FROM w.value OR l.done IS DISTINCT FROM w.done);

DELETE FROM maintenance_task_steps s
USING _mts_merge m
WHERE m.rn > 1 AND s.id = m.id;

CREATE UNIQUE INDEX IF NOT EXISTS idx_mts_plan_item
    ON maintenance_task_steps (task_id, plan_checklist_id, template_item_id)
    WHERE plan_checklist_id IS NOT NULL AND template_item_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_mts_extra_item
    ON maintenance_task_steps (task_id, template_id, template_item_id)
    WHERE plan_checklist_id IS NULL AND template_id IS NOT NULL AND template_item_id IS NOT NULL
      AND station_infra_id IS NULL AND station_name = '';
