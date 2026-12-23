-- 452_messenger_report.up.sql
-- Telegram M2 (0.82.369): per Chat melden (/melden), eigene offene Vorgänge abfragen (/status) und auf einen Hinweis
-- antworten (Antwort = Kommentar). Entwurf docs/superpowers/specs/2026-12-22-messenger-telegram-whatsapp-design.md.
--
--   tickets/faults.origin   neuer Wert „telegram“ (Meldung per Bot; im Vorgang als Schild „Telegram“ sichtbar)
--   Recht messenger.report  per Chat melden und kommentieren. Zusätzlich gilt am Vorgang das Recht, das die Person
--                           auch im PDH dafür braucht (Abteilung, Anlage im Bau). Bisher konnte niemand per Chat
--                           melden – daher kein Verlust für bestehende Rollen. Es geht an alle Rollen, die „Meine Kanäle“
--                           nutzen dürfen (messenger.use); Betrachter melden und kommentieren über den Bot nie (Programmregel).
-- Es gibt keine neuen Tabellen: der Dialog im Chat liegt nur im Arbeitsspeicher, Antworten finden ihren Vorgang über
-- messenger_outbox (ext_id der gesendeten Nachricht, ref_type/ref_id).

ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_origin_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_origin_check
    CHECK (origin IN ('', 'web', 'easy', 'terminal', 'app', 'sync', 'alarm', 'system', 'mail', 'telegram'));
ALTER TABLE faults DROP CONSTRAINT IF EXISTS faults_origin_check;
ALTER TABLE faults ADD CONSTRAINT faults_origin_check
    CHECK (origin IN ('', 'web', 'easy', 'terminal', 'app', 'sync', 'alarm', 'system', 'mail', 'telegram'));

-- Antworten werden über (Kopplung, Kennung der Bot-Nachricht) gesucht.
CREATE INDEX IF NOT EXISTS messenger_outbox_ext ON messenger_outbox (link_id, ext_id) WHERE ext_id <> '';

INSERT INTO permissions (key, label, category) VALUES
    ('messenger.report', 'Messenger: per Chat melden und Vorgänge kommentieren (Telegram)', 'Messenger')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, NULL::uuid
  FROM role_permissions rp
  JOIN permissions u ON u.id = rp.permission_id AND u.key = 'messenger.use'
  CROSS JOIN permissions p
 WHERE p.key = 'messenger.report'
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = rp.role_id AND x.permission_id = p.id)
ON CONFLICT DO NOTHING;
