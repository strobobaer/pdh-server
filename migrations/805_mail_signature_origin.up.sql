-- 805_mail_signature_origin.up.sql
--
-- Herkunft einer E-Mail-Signatur (internal/web/m365_signature_import.go). Leer: im PDH gestaltet, wie bisher.
-- 'exchange': aus einer Transportregel in Microsoft 365, 'html': aus einer Datei oder eingefügtem HTML (Outlook, anderes
-- Werkzeug). origin_name nennt Regel oder Datei, imported_at den Stand, origin_sum die Prüfsumme des übernommenen Inhalts:
-- Wurde er danach im PDH geändert, ersetzt eine neue Übernahme ihn nicht.
ALTER TABLE mail_signatures ADD COLUMN IF NOT EXISTS origin      text NOT NULL DEFAULT '';
ALTER TABLE mail_signatures ADD COLUMN IF NOT EXISTS origin_name text NOT NULL DEFAULT '';
ALTER TABLE mail_signatures ADD COLUMN IF NOT EXISTS origin_sum  text NOT NULL DEFAULT '';
ALTER TABLE mail_signatures ADD COLUMN IF NOT EXISTS imported_at timestamptz;
ALTER TABLE mail_signatures DROP CONSTRAINT IF EXISTS mail_signatures_origin_check;
ALTER TABLE mail_signatures ADD CONSTRAINT mail_signatures_origin_check
    CHECK (origin IN ('', 'exchange', 'html') AND (origin = '') = (imported_at IS NULL));
