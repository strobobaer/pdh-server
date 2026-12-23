-- 454_mailin_e2.up.sql
-- E-Mail-Eingang Paket E2 (0.82.384; Entwurf docs/superpowers/specs/2026-12-22-mail-eingang-design.md):
-- Antwort-Mails als Kommentar, Schlüsselwörter für die Art, Aufbewahrung. Nur Neues, nichts wirkt anders als bisher:
--   mailin_mailboxes.reply_comment    Antworten mit Bezugscode an den Vorgang hängen (Vorgabe an)
--   mailin_mailboxes.reply_closed     auch an abgeschlossene Vorgänge (Vorgabe aus: solche Antworten gehen in die Prüfliste)
--   mailin_mailboxes.fault_keywords   Wörter im Betreff, die eine Störung anlegen (Vorgabe wie bisher: „Störung“)
--   mailin_mailboxes.ticket_keywords  Wörter im Betreff, die ein Ticket anlegen (Vorgabe leer)
--   mailin_messages.reply_code        Bezugscode einer Antwort (der Betreff der Prüfliste ist ohne Code gespeichert)
-- Die Sperrliste (mailin_blocked) nimmt jetzt auch ganze Domains auf („@firma.de“); die Tabelle bleibt unverändert.
-- Die Fristen der Aufbewahrung stehen in app_settings (mailin.keep_review_days, mailin.keep_discarded_days,
-- mailin.keep_created_days); fehlen sie, gelten 30, 30 und 365 Tage. Rechte: mailin.review und mailin.admin genügen.

ALTER TABLE mailin_mailboxes ADD COLUMN IF NOT EXISTS reply_comment   boolean NOT NULL DEFAULT true;
ALTER TABLE mailin_mailboxes ADD COLUMN IF NOT EXISTS reply_closed    boolean NOT NULL DEFAULT false;
ALTER TABLE mailin_mailboxes ADD COLUMN IF NOT EXISTS fault_keywords  text    NOT NULL DEFAULT 'Störung, Storung';
ALTER TABLE mailin_mailboxes ADD COLUMN IF NOT EXISTS ticket_keywords text    NOT NULL DEFAULT '';

ALTER TABLE mailin_messages ADD COLUMN IF NOT EXISTS reply_code text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS mailin_messages_created ON mailin_messages (status, created_at);
