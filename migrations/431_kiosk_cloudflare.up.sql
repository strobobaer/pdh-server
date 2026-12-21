-- 431_kiosk_cloudflare.up.sql
--
-- Kiosk-Terminals (0.82.309): Kopplung wahlweise direkt (wie bisher, Fingerabdruck-Pinning) oder über Cloudflare
-- (Tunnel mit Access-Anwendung, https mit normaler Zertifikatsprüfung, Service-Token als Zusatz zum Terminal-Schlüssel).
--   link_mode             'direct' | 'cloudflare' (Vorgabe 'direct': bestehende Terminals ändern sich nicht)
--   cf_client_id_enc      Client-ID des Cloudflare-Access-Service-Tokens, verschlüsselt (wie api_key_enc)
--   cf_client_secret_enc  Client-Secret des Service-Tokens, verschlüsselt; wird nie angezeigt
-- Beim Weg über Cloudflare gibt es keinen Fingerabdruck (pubkey_sha256 = ''); die Pflicht zum 64-stelligen
-- Hex-Wert gilt nur noch für 'direct'.

ALTER TABLE kiosk_terminals ADD COLUMN IF NOT EXISTS link_mode TEXT NOT NULL DEFAULT 'direct';
ALTER TABLE kiosk_terminals ADD COLUMN IF NOT EXISTS cf_client_id_enc TEXT NOT NULL DEFAULT '';
ALTER TABLE kiosk_terminals ADD COLUMN IF NOT EXISTS cf_client_secret_enc TEXT NOT NULL DEFAULT '';

ALTER TABLE kiosk_terminals DROP CONSTRAINT IF EXISTS kiosk_terminals_link_mode_check;
ALTER TABLE kiosk_terminals ADD CONSTRAINT kiosk_terminals_link_mode_check CHECK (link_mode IN ('direct', 'cloudflare'));

-- Die Prüfung aus Migration 169 (immer 64 Hex-Zeichen) wird durch eine Prüfung je Kopplungsart ersetzt.
ALTER TABLE kiosk_terminals DROP CONSTRAINT IF EXISTS kiosk_terminals_pubkey_sha256_check;
ALTER TABLE kiosk_terminals DROP CONSTRAINT IF EXISTS kiosk_terminals_pin_by_mode_check;
ALTER TABLE kiosk_terminals ADD CONSTRAINT kiosk_terminals_pin_by_mode_check CHECK (
    (link_mode = 'direct' AND pubkey_sha256 ~ '^[0-9a-f]{64}$')
    OR (link_mode = 'cloudflare' AND pubkey_sha256 = '')
);
