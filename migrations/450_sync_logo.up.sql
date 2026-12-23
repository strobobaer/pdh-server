-- 450_sync_logo.up.sql
-- Logo je Abgleich-Profil (0.82.367): Das Logo des Fremdsystems erscheint bei importierten Vorgängen
-- (Listen, Stamm, Widgets, Kommentare). Es wird beim Hochladen auf höchstens 256 Pixel als PNG verkleinert
-- und direkt am Profil gespeichert (internal/web/sync_logo.go).
--
--   logo        das verkleinerte PNG (NULL = kein Logo)
--   logo_type   Medientyp (immer image/png, sonst leer)
--   logo_sum    Prüfsumme (Anfang von SHA-256) – Versionsparameter der Adresse, damit ein
--               ersetztes Logo sofort neu geladen wird
--
-- Rechte: keine neuen. Hochladen und Entfernen darf, wer das Profil bearbeiten darf (sync.edit am Profil).

ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS logo bytea;
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS logo_type text NOT NULL DEFAULT '';
ALTER TABLE sync_profiles ADD COLUMN IF NOT EXISTS logo_sum text NOT NULL DEFAULT '';

-- Kommentare und Maßnahmen aus dem Abgleich dem Profil zuordnen (Logo als Absender-Zeichen).
CREATE INDEX IF NOT EXISTS idx_sync_comment_imports_comment ON sync_comment_imports (comment_id) WHERE comment_id IS NOT NULL;
